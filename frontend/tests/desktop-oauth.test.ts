import test from 'node:test'
import assert from 'node:assert/strict'
import { createDesktopOAuthClient, DesktopOAuthConsent, OAuthFlowError, parseOAuthEntry, validateConsent, validateProof } from '../src/platform/desktopOAuth.ts'
import type { ConsentState, DesktopOAuthClient } from '../src/platform/desktopOAuth.ts'

const id = '019abd45-1234-7123-8123-123456789abc'
const intent = '019abd45-1234-7123-8123-123456789abd'
const secret = 'A'.repeat(43)
const clock = Date.parse('2026-11-22T12:00:00Z')
const end = new Date(clock + 240_000).toISOString()
const proof = () => ({ csrf_id: id, csrf_token: secret, expires_at: end })
const model = () => ({ authorization_request_id: intent, expires_at: end, csrf_proof: secret,
  verified_subject_label: '<成员>', verified_organization_label: '组织', verified_target_label: '目标',
  unverified_client_name: 'WorkBuddy', scope: 'vf:mcp' as const, decision_path: `/connections/${id}/oauth/confirm` })
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } })
function fixture(overrides: Partial<DesktopOAuthClient> = {}) {
  const calls: string[] = [], states: ConsentState[] = [], submissions: Array<{ path: string; fields: Record<string, string> }> = [], navigations: string[] = [], delivered: string[] = []
  let now = clock
  const client: DesktopOAuthClient = {
    async csrf() { calls.push('csrf'); return proof() },
    async confirmation() { calls.push('confirmation'); return model() },
    async delivery() { calls.push('delivery') },
    async prepare() { calls.push('prepare'); return { intent_id: intent, state: secret, expires_at: end } },
    async start() { calls.push('start'); return 'https://login.example.invalid/continue' },
    ...overrides,
  }
  const flow = new DesktopOAuthConsent(client, {
    changed: state => states.push(state), submit: (path, fields) => submissions.push({ path, fields }),
    navigate: location => navigations.push(location), delivered: request => delivered.push(request), now: () => now,
  })
  return { flow, calls, states, submissions, navigations, delivered, advance: () => { now += 250_000 } }
}

test('entry is closed, scalar, canonical and does not confuse ordinary settings with OAuth', () => {
  assert.deepEqual(parseOAuthEntry({ tab: 'normal' }), { kind: 'none' })
  assert.deepEqual(parseOAuthEntry({ oauth_request: id, browser_intent: intent }), { kind: 'request', requestId: id, intentId: intent })
  assert.deepEqual(parseOAuthEntry({ oauth_result: 'unconfirmed' }), { kind: 'unconfirmed' })
  for (const q of [{ oauth_request: [id, id] }, { oauth_request: id.toUpperCase() }, { browser_intent: intent },
    { oauth_request: id, organization: id }, { oauth_result: 'unknown' }, { oauth_request: id, oauth_result: 'unconfirmed' },
    { oauth_request: id, browser_intent: null }, { oauth_result: ['unconfirmed'] }]) {
    assert.deepEqual(parseOAuthEntry(q), { kind: 'invalid' })
  }
})

test('proof and consent reject extra fields, invalid scope/path/secrets/labels/expiry', () => {
  assert.deepEqual(validateConsent(model(), clock), model())
  assert.deepEqual(validateProof(proof(), clock), proof())
  for (const delta of [{ scope: 'admin' }, { decision_path: 'https://evil.invalid/' }, { decision_path: `/connections/${id}/oauth/confirm?x=1` },
    { verified_subject_label: 'bad\nlabel' }, { verified_target_label: '' }, { csrf_proof: 'B'.repeat(43) },
    { extra: true }, { expires_at: new Date(clock + 600_000).toISOString() }, { authorization_request_id: '123' }]) {
    assert.throws(() => validateConsent({ ...model(), ...delta }, clock), OAuthFlowError)
  }
  assert.throws(() => validateProof({ ...proof(), expires_at: new Date(clock).toISOString() }, clock), (e: unknown) => e instanceof OAuthFlowError && e.code === 'expired')
  assert.throws(() => validateProof({ ...proof(), csrf_token: 'not-a-proof' }, clock), OAuthFlowError)
})

test('HTTP client uses exact same-origin endpoints, credentials, no-store, redirect:error and separate CSRF', async () => {
  const calls: Array<{ path: string; options: RequestInit }> = []
  const responses = [proof(), { status: 'completed' }, model(), { intent_id: intent, state: secret, expires_at: end }, { status: 'navigate', location: 'https://login.example.invalid/continue' }]
  const client = createDesktopOAuthClient((async (path, options) => {
    calls.push({ path: String(path), options: options! }); return json(responses.shift(), calls.length === 4 ? 201 : 200)
  }) as typeof fetch, () => clock)
  const signal = new AbortController().signal
  const p = await client.csrf(signal)
  await client.delivery(intent, p, signal)
  await client.confirmation(id, p, signal)
  const prepared = await client.prepare(id, p, signal)
  assert.equal(await client.start(prepared, p, signal), 'https://login.example.invalid/continue')
  assert.deepEqual(calls.map(c => c.path), ['/identity/business-browser/csrf', '/identity/business-browser/confirm-delivery',
    '/identity/desktop/oauth/confirmation', '/identity/business-browser/prepare', '/identity/business-browser/start'])
  for (const { options } of calls) {
    assert.equal(options.credentials, 'same-origin'); assert.equal(options.cache, 'no-store'); assert.equal(options.redirect, 'error')
    assert.equal(new Headers(options.headers).has('Authorization'), false)
  }
  assert.equal(new Headers(calls[0].options.headers).get('X-VF-Browser-Request'), 'csrf')
  for (const call of calls.slice(1)) { assert.equal(new Headers(call.options.headers).get('X-CSRF-ID'), id); assert.equal(new Headers(call.options.headers).get('X-CSRF-Token'), secret) }
  assert.deepEqual(JSON.parse(calls[3].options.body as string), { target_ref: 'oauth:' + id })
})

test('only exact confirmation 401 permits business login; errors never expose response text', async () => {
  for (const [status, body, expected] of [[401, { error: 'business_login_required' }, 'login'], [403, { error: secret }, 'denied'],
    [401, { error: 'other' }, 'unavailable'], [401, { error: 'business_login_required', extra: true }, 'unavailable'],
    [200, { error: secret }, 'unavailable']] as const) {
    const client = createDesktopOAuthClient((async () => json(body, status)) as typeof fetch, () => clock)
    await assert.rejects(client.confirmation(id, proof(), new AbortController().signal), (e: unknown) => e instanceof OAuthFlowError && e.code === expected && !e.message.includes(secret))
  }
})

test('HTTP client bounds actual streamed bytes and rejects bad JSON, UTF8, content type, content length and redirects', async () => {
  const bad = [
    new Response(' '.repeat(16_385), { headers: { 'Content-Type': 'application/json' } }),
    new Response('{}', { headers: { 'Content-Type': 'application/json', 'Content-Length': '999999' } }),
    new Response(new Uint8Array([0xff]), { headers: { 'Content-Type': 'application/json' } }),
    new Response('{broken', { headers: { 'Content-Type': 'application/json' } }),
    new Response(JSON.stringify(proof()), { headers: { 'Content-Type': 'text/html' } }),
    json(proof(), 201), json({ ...proof(), unexpected: true }),
  ]
  const redirected = json(proof()); Object.defineProperty(redirected, 'redirected', { value: true }); bad.push(redirected)
  for (const response of bad) {
    const client = createDesktopOAuthClient((async () => response) as typeof fetch, () => clock)
    await assert.rejects(client.csrf(new AbortController().signal), OAuthFlowError)
  }
})

test('abort cancels request and prevents accepting even a late successful response', async () => {
  const abort = new AbortController(); let observed: AbortSignal | undefined
  const client = createDesktopOAuthClient((async (_url, init) => { observed = init!.signal!; abort.abort(); return json(proof()) }) as typeof fetch, () => clock)
  await assert.rejects(client.csrf(abort.signal), OAuthFlowError)
  assert.equal(observed!.aborted, true)
})

test('login navigation must be canonical HTTPS without userinfo or fragment', async () => {
  for (const location of ['http://login.example.invalid/', 'https://user:pass@login.example.invalid/', 'https://login.example.invalid/#state', '//login.example.invalid/', 'https://login.example.invalid']) {
    const client = createDesktopOAuthClient((async () => json({ status: 'navigate', location })) as typeof fetch, () => clock)
    await assert.rejects(client.start({ intent_id: intent, state: secret, expires_at: end }, proof(), new AbortController().signal))
  }
})

test('ordinary, invalid and unconfirmed entries make zero business requests', async () => {
  const f = fixture()
  for (const kind of ['none', 'invalid', 'unconfirmed'] as const) await f.flow.load({ kind })
  await f.flow.login(); f.flow.decide('allow')
  assert.deepEqual(f.calls, []); assert.deepEqual(f.submissions, []); f.flow.dispose()
})

test('delivery precedes confirmation and removing intent does not duplicate either request', async () => {
  const f = fixture()
  await f.flow.load({ kind: 'request', requestId: id, intentId: intent })
  await f.flow.load({ kind: 'request', requestId: id })
  assert.deepEqual(f.calls, ['csrf', 'delivery', 'confirmation']); assert.deepEqual(f.delivered, [id])
  assert.equal(f.states.at(-1)!.kind, 'ready')
  assert.equal(JSON.stringify(f.states).includes(secret), false)
  f.flow.dispose()
})

test('allow/deny race submits one native six-field payload, never callback or identity fields', async () => {
  for (const decision of ['allow', 'deny'] as const) {
    const f = fixture(); await f.flow.load({ kind: 'request', requestId: id })
    f.flow.decide(decision); f.flow.decide(decision === 'allow' ? 'deny' : 'allow')
    assert.deepEqual(f.submissions, [{ path: model().decision_path, fields: { request_id: id, authorization_request_id: intent,
      decision, csrf_proof: secret, csrf_id: id, browser_csrf_proof: secret } }])
    assert.equal(f.states.at(-1)!.kind, 'pending')
    f.flow.close(); f.flow.decide(decision); assert.equal(f.submissions.length, 1); f.flow.dispose()
  }
})

test('expired model cannot submit and is not automatically renewed', async () => {
  const f = fixture(); await f.flow.load({ kind: 'request', requestId: id }); f.advance(); f.flow.decide('allow')
  assert.equal(f.states.at(-1)!.kind, 'expired'); assert.equal(f.submissions.length, 0)
  assert.deepEqual(f.calls, ['csrf', 'confirmation']); f.flow.dispose()
})

test('business login is explicit, uses new CSRF and starts exactly once', async () => {
  const f = fixture({ async confirmation() { throw new OAuthFlowError('login') } })
  await f.flow.load({ kind: 'request', requestId: id }); assert.equal(f.states.at(-1)!.kind, 'login')
  assert.deepEqual(f.calls, ['csrf']); await Promise.all([f.flow.login(), f.flow.login()])
  assert.deepEqual(f.calls, ['csrf', 'csrf', 'prepare', 'start']); assert.equal(f.navigations.length, 1); f.flow.dispose()
})

test('uncertain start stays unconfirmed without automatic or manual duplicate start', async () => {
  let starts = 0
  const f = fixture({ async confirmation() { throw new OAuthFlowError('login') }, async start() { starts++; throw new Error(secret) } })
  await f.flow.load({ kind: 'request', requestId: id }); await f.flow.login(); await f.flow.login()
  assert.equal(starts, 1); assert.equal(f.states.at(-1)!.kind, 'unconfirmed'); assert.equal(f.navigations.length, 0); f.flow.dispose()
})

test('closed, disposed and changed contexts ignore late models and retain no actionable proof', async () => {
  for (const action of ['close', 'dispose', 'invalidate', 'route'] as const) {
    let release!: (value: ReturnType<typeof model>) => void
    const f = fixture({ confirmation: () => new Promise(resolve => { release = resolve }) })
    const loading = f.flow.load({ kind: 'request', requestId: id }); await Promise.resolve(); await Promise.resolve()
    if (action === 'route') await f.flow.load({ kind: 'unconfirmed' }); else f.flow[action]()
    const count = f.states.length; release(model()); await loading
    assert.equal(f.states.length, count); f.flow.decide('allow'); assert.equal(f.submissions.length, 0); f.flow.dispose()
  }
})

test('late login result cannot navigate after invalidation', async () => {
  let release!: (value: string) => void
  const f = fixture({ async confirmation() { throw new OAuthFlowError('login') }, start: () => new Promise(resolve => { release = resolve }) })
  await f.flow.load({ kind: 'request', requestId: id })
  const pending = f.flow.login(); await Promise.resolve(); await Promise.resolve(); await Promise.resolve()
  f.flow.invalidate(); release('https://login.example.invalid/'); await pending
  assert.deepEqual(f.navigations, []); assert.equal(f.states.at(-1)!.kind, 'unconfirmed'); f.flow.dispose()
})

test('Hub fragment navigation preserves original state and rejects open or ambiguous fields', async () => {
  const prepared = { intent_id: intent, state: secret, expires_at: end }
  const location = 'https://hub.example.invalid/agent-handoff#request_ref=fixture-request&state=' + secret
  const client = createDesktopOAuthClient((async () => json({ status: 'navigate', location })) as typeof fetch, () => clock)
  assert.equal(await client.start(prepared, proof(), new AbortController().signal), location)
  for (const location of [
    'https://hub.example.invalid/agent-handoff#request_ref=fixture&state=' + 'B'.repeat(42) + 'A',
    'https://hub.example.invalid/agent-handoff#request_ref=fixture&state=' + secret + '&state=' + secret,
    'https://hub.example.invalid/agent-handoff#request_ref=fixture&extra=' + secret,
    'https://hub.example.invalid/other#request_ref=fixture&state=' + secret,
    'https://hub.example.invalid/agent-handoff?next=other#request_ref=fixture&state=' + secret,
    'https://hub.example.invalid/agent-handoff?#request_ref=fixture&state=' + secret,
    ...['bad%2Fref', 'bad%5Cref', 'bad%3Fref', 'bad%23ref', '%ZZ', '%FF', '', 'a'.repeat(257)].map(ref => 'https://hub.example.invalid/agent-handoff#request_ref=' + ref + '&state=' + secret),
  ]) {
    const invalid = createDesktopOAuthClient((async () => json({ status: 'navigate', location })) as typeof fetch, () => clock)
    await assert.rejects(invalid.start(prepared, proof(), new AbortController().signal))
  }
})
