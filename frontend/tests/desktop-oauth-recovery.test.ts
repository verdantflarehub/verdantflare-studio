import test from 'node:test'
import assert from 'node:assert/strict'
import { createDesktopOAuthClient, DesktopOAuthConsent, OAuthFlowError, validateResume } from '../src/platform/desktopOAuth.ts'
import type { BrowserResumeItem, DesktopOAuthRecoveryClient, ConsentState } from '../src/platform/desktopOAuth.ts'
import { DesktopOAuthRecovery } from '../src/platform/desktopOAuthRecovery.ts'
import type { RecoveryState } from '../src/platform/desktopOAuthRecovery.ts'
const id = '019abd45-1234-7123-8123-123456789abc', other = '019abd45-1234-7123-8123-123456789abd'
const request = '019abd45-1234-7123-8123-123456789abe', now = Date.parse('2026-11-22T12:00:00Z')
const proof = () => ({ csrf_id: request, csrf_token: 'A'.repeat(43), expires_at: new Date(now + 240000).toISOString() })
const item = (delta: Partial<BrowserResumeItem> = {}): BrowserResumeItem => ({ intent_id: id, oauth_request: request,
  created_at: new Date(now - 10000).toISOString(), expires_at: new Date(now + 240000).toISOString(), phase: 'confirm', retry_after_seconds: 0, ...delta })
function fixture(rows: BrowserResumeItem[] = [item()], overrides: Partial<DesktopOAuthRecoveryClient> = {}, clock = () => now) {
  const calls: string[] = [], states: Readonly<RecoveryState>[] = [], resumed: Array<{ request: string; allowLogin: boolean }> = []
  let items = rows
  const client: DesktopOAuthRecoveryClient = {
    async csrf() { calls.push('csrf'); return proof() },
    async resume() { calls.push('resume'); return items },
    async cleanup(action, id) { calls.push(action + ':' + id); items = items.filter(item => item.intent_id !== id) },
    async delivery(id) { calls.push('delivery:' + id) },
    async confirmation() { throw new Error('not recovery authority') },
    async prepare() { throw new Error('must not create intent') }, async start() { throw new Error('must not exchange again') },
    ...overrides,
  }
  const recovery = new DesktopOAuthRecovery(client, { changed: state => states.push(state), resume: (request, allowLogin) => resumed.push({ request, allowLogin }), now: clock })
  return { recovery, client, calls, states, resumed, rows: (next: BrowserResumeItem[]) => { items = next } }
}
test('resume projection is closed, bounded, stable, nonsecret and conservatively timed', () => {
  assert.equal(validateResume({ items: [item({ retry_after_seconds: 65 })] }, now)[0].retry_after_seconds, 65)
  for (const body of [null, { items: null }, { items: [], user: id }, { items: Array(5).fill(item()) }, { items: [item(), item()] },
    { items: [item({ intent_id: other }), item()] }, { items: [{ ...item(), secret: 'x' }] }, { items: [item({ phase: 'wait', retry_after_seconds: 0 })] },
    { items: [item({ phase: 'recover', retry_after_seconds: 1 })] }, { items: [item({ oauth_request: '' })] }, { items: [item({ retry_after_seconds: 66 })] },
    { items: [item({ phase: 'confirm', expires_at: new Date(now - 1).toISOString() })] }]) assert.throws(() => validateResume(body, now), OAuthFlowError)
})
test('HTTP recovery uses exact proof-bound endpoints and validates cleanup acknowledgement', async () => {
  const calls: Array<{ path: string; options: RequestInit }> = []
  const values: unknown[] = [{ items: [item()] }, { status: 'restart_required' }, { status: 'completed' }]
  const client = createDesktopOAuthClient((async (path, options) => { calls.push({ path: String(path), options: options! }); return new Response(JSON.stringify(values.shift()), { status: 200, headers: { 'Content-Type': 'application/json' } }) }) as typeof fetch, () => now)
  const signal = new AbortController().signal
  await client.resume(proof(), signal); await client.cleanup('recover', id, proof(), signal)
  await assert.rejects(client.cleanup('cancel', id, proof(), signal), OAuthFlowError)
  assert.deepEqual(calls.map(c => c.path), ['/identity/business-browser/resume', '/identity/business-browser/recover', '/identity/business-browser/cancel'])
  assert.deepEqual(JSON.parse(calls[0].options.body as string), {})
  assert.deepEqual(JSON.parse(calls[1].options.body as string), { intent_id: id })
  for (const call of calls) { assert.equal(call.options.credentials, 'same-origin'); assert.equal(call.options.redirect, 'error'); assert.equal(call.options.cache, 'no-store'); assert.equal(new Headers(call.options.headers).get('X-CSRF-Token'), proof().csrf_token) }
})
test('projection waits for explicit check and never selects or confirms a request automatically', async () => {
  const f = fixture([item(), item({ intent_id: other, phase: 'cancel' })])
  f.recovery.reset(); assert.deepEqual(f.calls, []); await f.recovery.check()
  assert.equal(f.states.at(-1)!.kind, 'choices'); assert.equal(f.states.at(-1)!.selected, undefined)
  await f.recovery.confirm(request); assert.deepEqual(f.calls, ['csrf', 'resume'])
  await f.recovery.confirm(id); assert.deepEqual(f.resumed, [{ request, allowLogin: false }]); f.recovery.dispose()
})
test('blocked Cookie retains guard; timer unlocks only explicit recheck, not early recovery', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const f = fixture([item({ retry_after_seconds: 65 })], { async delivery() { throw new OAuthFlowError('denied') } })
  await f.recovery.check(); await f.recovery.confirm(id)
  assert.equal(f.states.at(-1)!.kind, 'cookieblocked'); assert.equal(f.states.at(-1)!.retryAfterSeconds, 65)
  await f.recovery.cleanup(id); assert.equal(f.states.at(-1)!.kind, 'wait'); assert.equal(f.calls.some(c => c.startsWith('recover:')), false)
  const count = f.calls.length; t.mock.timers.tick(65000)
  assert.equal(f.calls.length, count); assert.equal(f.states.at(-1)!.retryAfterSeconds, 0)
  await f.recovery.cleanup(id); assert.equal(f.calls.length, count)
  f.rows([item({ phase: 'recover' })]); await f.recovery.check(); await f.recovery.cleanup(id)
  assert.equal(f.states.at(-1)!.kind, 'cleared'); assert.deepEqual(f.resumed, [])
  f.recovery.continueOriginal(); assert.deepEqual(f.resumed, [{ request, allowLogin: true }]); f.recovery.dispose()
})
test('successful cleanup response needs independent Cookie-clear roundtrip and retains the exact selected item', async () => {
  const f = fixture([item({ phase: 'cancel' }), item({ intent_id: other, phase: 'recover', oauth_request: '' })], { async cleanup(action, id) { f.calls.push(action + ':' + id) } })
  await f.recovery.check(); await f.recovery.cleanup(other)
  assert.equal(f.states.at(-1)!.kind, 'unavailable'); f.recovery.continueOriginal(); assert.deepEqual(f.resumed, [])
  f.rows([item({ phase: 'cancel' })]); await f.recovery.check()
  assert.equal(f.states.at(-1)!.kind, 'cleared'); assert.equal(f.states.at(-1)!.selected!.intent_id, other)
  f.recovery.continueOriginal(); assert.deepEqual(f.resumed, []); f.recovery.dispose()
})
test('cleanup of one item never consumes another; concurrent click cannot submit twice', async () => {
  let release!: () => void
  const f = fixture([item({ phase: 'cancel' }), item({ intent_id: other, phase: 'recover' })], {
    async cleanup(action, id) { f.calls.push(action + ':' + id); await new Promise<void>(resolve => { release = resolve }); f.rows([item({ phase: 'cancel' })]) },
  })
  await f.recovery.check(); const pending = f.recovery.cleanup(other)
  await Promise.resolve(); await Promise.resolve(); await f.recovery.cleanup(id); release(); await pending
  assert.equal(f.calls.filter(c => c.startsWith('recover:')).length, 1); assert.equal(f.calls.includes('cancel:' + id), false)
  assert.equal(f.states.at(-1)!.selected!.intent_id, other); assert.deepEqual(f.resumed, []); f.recovery.dispose()
})
test('closing or context reset discards a delayed projection and cannot reopen a dialog', async () => {
  for (const reset of ['close', 'reset'] as const) {
    let release!: (rows: BrowserResumeItem[]) => void
    const f = fixture([], { resume: () => new Promise(resolve => { release = resolve }) })
    const pending = f.recovery.check(); await Promise.resolve(); await Promise.resolve(); f.recovery[reset]()
    const count = f.states.length; release([item()]); await pending; assert.equal(f.states.length, count); assert.deepEqual(f.resumed, []); f.recovery.dispose()
  }
})
test('lost confirm response can explicitly recheck only a known original request and cannot automatically log in', async () => {
  const f = fixture([]); f.recovery.reset(request); await f.recovery.check()
  assert.equal(f.states.at(-1)!.canCheckKnown, true); f.recovery.checkKnown(); assert.deepEqual(f.resumed, [{ request, allowLogin: false }])
  const states: ConsentState[] = []
  const consent = new DesktopOAuthConsent({ ...f.client, async confirmation() { throw new OAuthFlowError('login') } }, { changed: s => states.push(s), navigate() { throw new Error('must not login') }, submit() { throw new Error('must not grant') }, now: () => now })
  await consent.load({ kind: 'request', requestId: request }, { allowLogin: false, force: true }); assert.equal(states.at(-1)!.kind, 'unconfirmed')
  await consent.login(); assert.equal(states.at(-1)!.kind, 'unconfirmed'); consent.dispose(); f.recovery.dispose()
})
test('initial confirm delivery failure becomes recoverable unconfirmed without reading a consent model', async () => {
  const f = fixture([], { async delivery() { throw new OAuthFlowError('denied') } }), states: ConsentState[] = []
  const consent = new DesktopOAuthConsent(f.client, { changed: s => states.push(s), navigate() {}, submit() {}, now: () => now })
  await consent.load({ kind: 'request', requestId: request, intentId: id }); assert.equal(states.at(-1)!.kind, 'unconfirmed'); assert.equal(f.calls.some(c => c === 'confirmation'), false); consent.dispose()
})
test('repeated explicit checks, failed delivery and cleanup share one proof without exhausting the Cookie cap', async () => {
  let issued = 0
  const seen: string[] = []
  const f = fixture([item()], {
    async csrf() { assert(++issued <= 4, 'CSRF Cookie cap exceeded'); return proof() },
    async resume(value) { seen.push(value.csrf_token); return f.states.at(-1)?.kind === 'processing' ? [] : [item()] },
    async delivery(_id, value) { seen.push(value.csrf_token); throw new OAuthFlowError('denied') },
    async cleanup(action, target, value) { assert.equal(action, 'recover'); assert.equal(target, id); seen.push(value.csrf_token) },
  })
  for (let n = 0; n < 12; n++) { await f.recovery.check(); await f.recovery.confirm(id) }
  await f.recovery.cleanup(id)
  assert.equal(f.states.at(-1)!.kind, 'cleared'); assert.equal(issued, 1)
  assert.equal(seen.length, 26); assert(seen.every(value => value === proof().csrf_token)); assert.deepEqual(f.resumed, [])
  f.recovery.dispose()
})
test('expired recovery proof is replaced once and never sent to resume', async () => {
  let clock = now, issued = 0
  const seen: string[] = []
  const f = fixture([], {
    async csrf() { issued++; return { ...proof(), csrf_token: (issued === 1 ? 'A' : 'E').repeat(43), expires_at: new Date(clock + 1000).toISOString() } },
    async resume(value) { assert(Date.parse(value.expires_at) > clock); seen.push(value.csrf_token); return [] },
  }, () => clock)
  await f.recovery.check(); clock += 1000; await f.recovery.check(); await f.recovery.check()
  assert.equal(issued, 2); assert.deepEqual(seen, ['A'.repeat(43), 'E'.repeat(43), 'E'.repeat(43)]); f.recovery.dispose()
})
test('close and request-context reset discard a cached proof before another explicit check', async () => {
  for (const action of ['close', 'reset'] as const) {
    let issued = 0
    const f = fixture([], { async csrf() { issued++; return proof() } })
    await f.recovery.check(); f.recovery[action](); await f.recovery.check()
    assert.equal(issued, 2); f.recovery.dispose()
    await f.recovery.check(); assert.equal(issued, 2)
  }
})
test('late CSRF response cannot repopulate a closed recovery context', async () => {
  let release!: (value: ReturnType<typeof proof>) => void, issued = 0
  const f = fixture([], { csrf() { issued++; return issued === 1 ? new Promise(resolve => { release = resolve }) : Promise.resolve(proof()) } })
  const pending = f.recovery.check(); f.recovery.close(); release(proof()); await pending
  assert.equal(f.calls.includes('resume'), false); await f.recovery.check()
  assert.equal(issued, 2); assert.deepEqual(f.calls, ['resume']); f.recovery.dispose()
})
test('invalid or failed CSRF issuance is not cached and does not trigger automatic retry', async () => {
  let issued = 0
  const f = fixture([], { async csrf() {
    issued++
    if (issued === 1) throw new OAuthFlowError('unavailable')
    if (issued === 2) return { ...proof(), expires_at: new Date(now).toISOString() }
    return proof()
  } })
  await f.recovery.check(); assert.equal(issued, 1); assert.equal(f.states.at(-1)!.kind, 'unavailable')
  await f.recovery.check(); assert.equal(issued, 2); assert.equal(f.calls.includes('resume'), false)
  await f.recovery.check(); assert.equal(issued, 3); assert.equal(f.states.at(-1)!.kind, 'empty'); f.recovery.dispose()
})
