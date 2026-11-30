import test from 'node:test'
import assert from 'node:assert/strict'
import { createDesktopConnectionsClient, DesktopConnectionError, validateConnectionDetail, validateConnectionPage } from '../src/platform/desktopConnections.ts'

const id = '019abd45-1234-7123-8123-123456789abc'
const second = '019abd45-1234-7123-8123-123456789abd'
const batchId = '019abd45-1234-7123-8123-123456789abe'
const origin = 'https://studio.example.invalid'
const clock = Date.parse('2026-11-23T12:00:00Z')
const signal = () => new AbortController().signal
const proof = () => ({ csrf_id: id, csrf_token: 'A'.repeat(43), expires_at: new Date(clock + 240_000).toISOString() })
function target(connection_id = id) {
  return { connection_id, station_id: id, organization_id: id, owner_user_id: id, device_id: 'fixture-device', host_product_id: 'workbuddy',
    scope_id: 'fixture-scope', environment_ref: 'dev', release_id: 'fixture-release', manifest_sha256: 'd'.repeat(64), config_sha256: null,
    revision: 1, authorization_epoch: 1, label: 'Fixture desktop', intent_id: id, created_at: new Date(clock).toISOString(), updated_at: new Date(clock).toISOString(), deleted_at: null,
    verification: null as null | Record<string, unknown>, checks: ['installed', 'loaded', 'connected', 'capabilities_ready'].map(kind => ({ kind, status: 'pending', observations: [] as Record<string, unknown>[] })) }
}
const detail = () => ({ schema_version: 1, ...target(), mcp_resource: origin + '/mcp/desktop/' + id })
const page = () => ({ schema_version: 1, items: [target(), target(second)], next_cursor: 'opaque_cursor' })
const json = (value: unknown, status = 200, etag = '"1"') => new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json', ETag: etag } })
const unavailable = (error: unknown) => error instanceof DesktopConnectionError && error.code === 'unavailable' && error.message === 'DESKTOP_CONNECTION_UNAVAILABLE'

test('connection reads use original Cookie and CSRF boundary and return frozen targets without inventing selection', async () => {
  const calls: Array<{ path: string; options: RequestInit }> = []
  const client = createDesktopConnectionsClient(origin, (async (path, options) => {
    calls.push({ path: String(path), options: options! })
    return json(calls.length === 1 ? page() : detail())
  }) as typeof fetch, () => clock)
  const p = await client.list(proof(), signal(), 'previous_cursor', 2)
  const d = await client.detail(second, proof(), signal()).catch(error => error)
  assert.ok(unavailable(d), 'a response for another connection must fail')
  const actual = await client.detail(id, proof(), signal())
  assert.equal(actual.mcp_resource, detail().mcp_resource)
  assert.equal(p.items.length, 2)
  assert.equal(p.items[0].connection_id, id)
  assert.equal(Object.hasOwn(p, 'selected'), false)
  assert.ok(Object.isFrozen(p) && Object.isFrozen(p.items) && Object.isFrozen(p.items[0]) && Object.isFrozen(actual.checks))
  assert.equal(calls[0].path, '/studio/desktop-connections/v1?limit=2&cursor=previous_cursor')
  assert.equal(calls[1].path, '/studio/desktop-connections/v1/' + second)
  for (const { options } of calls) {
    assert.equal(options.method, 'GET'); assert.equal(options.credentials, 'same-origin'); assert.equal(options.cache, 'no-store')
    assert.equal(options.redirect, 'error'); assert.equal(options.referrerPolicy, 'no-referrer'); assert.equal(options.body, undefined)
    assert.deepEqual([...new Headers(options.headers).keys()].sort(), ['x-csrf-id', 'x-csrf-token'])
    assert.equal(new Headers(options.headers).get('X-CSRF-Token'), proof().csrf_token)
  }
})

test('list rejects mixed identity or environment, duplicate/out-of-order IDs and unsafe pagination', () => {
  const p = page()
  assert.equal(validateConnectionPage(p).next_cursor, 'opaque_cursor')
  for (const key of ['station_id', 'organization_id', 'owner_user_id', 'environment_ref']) {
    const value = page(); Object.assign(value.items[1], { [key]: key === 'environment_ref' ? 'production' : second })
    assert.throws(() => validateConnectionPage(value), unavailable)
  }
  for (const value of [
    { ...page(), schema_version: 2 }, { ...page(), items: [target(), target()] },
    { ...page(), items: [target(second), target()] }, { ...page(), items: [] },
    { ...page(), next_cursor: 'x&owner=forged' }, { ...page(), next_cursor: 'a'.repeat(513) },
  ]) assert.throws(() => validateConnectionPage(value), unavailable)
  assert.throws(() => validateConnectionPage(p, 1), unavailable)
  assert.deepEqual(validateConnectionPage({ schema_version: 1, items: [], next_cursor: '' }).items, [])
})

test('detail requires controlled server URL and matching connection, revision and strong ETag', () => {
  assert.equal(validateConnectionDetail(detail(), id, origin, '"1"').mcp_resource, detail().mcp_resource)
  for (const resource of [undefined, 'https://evil.invalid/mcp/desktop/' + id, origin + '/mcp/desktop/' + second,
    origin + '/mcp/desktop/' + id + '?x=1', origin + '/mcp/desktop/' + id + '#fragment', origin + '/mcp/desktop/%' + id,
    'http://studio.example.invalid/mcp/desktop/' + id, origin + '/mcp/desktop/' + id + '/']) {
    assert.throws(() => validateConnectionDetail({ ...detail(), mcp_resource: resource }, id, origin, '"1"'), unavailable)
  }
  for (const etag of [null, '1', '"2"', 'W/"1"', '*', '"01"']) assert.throws(() => validateConnectionDetail(detail(), id, origin, etag), unavailable)
  for (const delta of [{ connection_id: second }, { revision: 2 }, { revision: Number.MAX_SAFE_INTEGER + 1 }, { deleted_at: new Date(clock).toISOString() },
    { schema_version: 2 }, { checks: undefined }, { verification: undefined }, { label: 'bad\nlabel' }, { label: '中'.repeat(43) }]) {
    assert.throws(() => validateConnectionDetail({ ...detail(), ...delta }, id, origin, '"1"'), unavailable)
  }
})

test('material summaries preserve unverified/invalidated facts and reject success claims or conflicting batches', () => {
  const d = detail()
  d.verification = { verification_id: batchId, connection_id: id, connection_revision: 1, authorization_epoch: 1, status: 'collecting' }
  d.checks[2] = { kind: 'connected', status: 'reported_unverified', observations: [{ observation_id: second, kind: 'connected', source: 'local_reported', evidence_ref: { do_not_fetch: 'https://never.invalid' } }] }
  const value = validateConnectionDetail(d, id, origin, '"1"')
  assert.equal(value.checks[2].status, 'reported_unverified')
  assert.equal(Object.hasOwn(value.checks[2], 'observations'), false)
  assert.equal(Object.hasOwn(value, 'config_sha256'), false)
  for (const status of ['pass', 'verified', 'ready', 'pending']) {
    assert.throws(() => validateConnectionDetail({ ...d, checks: d.checks.map(c => c.kind === 'connected' ? { ...c, status } : c) }, id, origin, '"1"'), unavailable)
  }
  for (const batch of [null, { ...d.verification, connection_id: second }, { ...d.verification, status: 'verified' },
    { ...d.verification, connection_revision: 2 }, { ...d.verification, authorization_epoch: 2 }]) {
    assert.throws(() => validateConnectionDetail({ ...d, verification: batch }, id, origin, '"1"'), unavailable)
  }
  for (const status of ['expired', 'invalidated']) {
    const v = { ...d, revision: 2, verification: { ...d.verification, status }, checks: d.checks.map(c => ({ ...c, status })) }
    assert.equal(validateConnectionDetail(v, id, origin, '"2"').checks[2].status, status)
  }
  for (const observations of [
    [{ observation_id: second, kind: 'connected', source: 'host_verified' }],
    [{ observation_id: second, kind: 'installed', source: 'local_reported' }],
    Array.from({ length: 65 }, (_, i) => ({ observation_id: id.slice(0, -3) + i.toString(16).padStart(3, '0'), kind: 'connected', source: 'local_reported' })),
    [{ observation_id: second, kind: 'connected', source: 'local_reported' }, { observation_id: second, kind: 'connected', source: 'local_reported' }],
  ]) assert.throws(() => validateConnectionDetail({ ...d, checks: d.checks.map(c => c.kind === 'connected' ? { ...c, observations } : c) }, id, origin, '"1"'), unavailable)
})

test('errors map only known status/code pairs and never expose service messages or body', async () => {
  for (const [status, code, expected] of [[401, 'BUSINESS_LOGIN_REQUIRED', 'login'], [403, 'REQUEST_DENIED', 'denied'],
    [404, 'CONNECTION_NOT_FOUND', 'missing'], [412, 'REVISION_MISMATCH', 'changed'], [503, 'DEPENDENCY_UNAVAILABLE', 'unavailable'],
    [401, 'OTHER', 'unavailable'], [500, 'REQUEST_DENIED', 'unavailable']] as const) {
    const client = createDesktopConnectionsClient(origin, (async () => json({ code, message: 'DO_NOT_EXPOSE_BODY', request_id: id, retryable: false }, status)) as typeof fetch, () => clock)
    await assert.rejects(client.detail(id, proof(), signal()), e => e instanceof DesktopConnectionError && e.code === expected && !String(e).includes('DO_NOT_EXPOSE'))
  }
  for (const error of [{ code: 'BUSINESS_LOGIN_REQUIRED', message: 'private' }, { error: 'private' },
    { code: 'BUSINESS_LOGIN_REQUIRED', message: 'private', request_id: id, retryable: false, extra: true }]) {
    const client = createDesktopConnectionsClient(origin, (async () => json(error, 401)) as typeof fetch, () => clock)
    await assert.rejects(client.detail(id, proof(), signal()), unavailable)
  }
})

test('transport rejects redirects, non-JSON, advertised/actual oversized bytes and invalid UTF-8', async () => {
  const responses = [
    new Response('{}', { headers: { 'Content-Type': 'text/html' } }),
    new Response('{}', { headers: { 'Content-Type': 'application/json', 'Content-Length': '262145' } }),
    new Response(' '.repeat(262145), { headers: { 'Content-Type': 'application/json' } }),
    new Response(new Uint8Array([0xff]), { headers: { 'Content-Type': 'application/json' } }),
    new Response('{bad', { headers: { 'Content-Type': 'application/json' } }),
    json(detail()),
  ]
  Object.defineProperty(responses[5], 'redirected', { value: true })
  for (const response of responses) {
    const client = createDesktopConnectionsClient(origin, (async () => response) as typeof fetch, () => clock)
    await assert.rejects(client.detail(id, proof(), signal()), unavailable)
  }
})

test('invalid selectors and expired proof are rejected before a request; URL origin is HTTPS only', async () => {
  let calls = 0
  const client = createDesktopConnectionsClient(origin, (async () => { calls++; return json(detail()) }) as typeof fetch, () => clock)
  for (const value of ['../other', id + '?owner=forged', id.toUpperCase(), '']) await assert.rejects(client.detail(value, proof(), signal()), unavailable)
  for (const limit of [0, 101, 1.5, NaN]) await assert.rejects(client.list(proof(), signal(), '', limit), unavailable)
  await assert.rejects(client.list(proof(), signal(), 'cursor&forged=1'), unavailable)
  await assert.rejects(client.detail(id, { ...proof(), expires_at: new Date(clock).toISOString() }, signal()), unavailable)
  assert.equal(calls, 0)
  for (const url of ['http://studio.example.invalid', origin + '/', origin + '?x=1', 'https://user@studio.example.invalid', 'not-a-url']) {
    assert.throws(() => createDesktopConnectionsClient(url), unavailable)
  }
})

test('cancellation rejects before fetch, discards late responses and cancels an unfinished response body', async () => {
  const stopped = new AbortController(); stopped.abort()
  let calls = 0
  let client = createDesktopConnectionsClient(origin, (async () => { calls++; return json(detail()) }) as typeof fetch, () => clock)
  await assert.rejects(client.detail(id, proof(), stopped.signal), unavailable)
  assert.equal(calls, 0)
  const late = new AbortController()
  let finish!: (response: Response) => void
  client = createDesktopConnectionsClient(origin, (() => new Promise<Response>(resolve => { finish = resolve })) as typeof fetch, () => clock)
  const pending = client.detail(id, proof(), late.signal)
  late.abort(); finish(json(detail()))
  await assert.rejects(pending, unavailable)
  let bodyCancelled = false
  const during = new AbortController()
  const response = new Response(new ReadableStream({ start(controller) { controller.enqueue(new TextEncoder().encode('{')) }, cancel() { bodyCancelled = true } }), { headers: { 'Content-Type': 'application/json' } })
  client = createDesktopConnectionsClient(origin, (async () => response) as typeof fetch, () => clock)
  const reading = client.detail(id, proof(), during.signal)
  await new Promise(resolve => setImmediate(resolve))
  during.abort()
  await assert.rejects(reading, unavailable)
  assert.equal(bodyCancelled, true)
})

test('six-second deadline aborts the request and refuses an otherwise valid late response', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  let finish!: (response: Response) => void
  let requestSignal!: AbortSignal
  const client = createDesktopConnectionsClient(origin, ((_path, options) => {
    requestSignal = options!.signal!
    return new Promise<Response>(resolve => { finish = resolve })
  }) as typeof fetch, () => clock)
  const pending = client.detail(id, proof(), signal())
  t.mock.timers.tick(6000)
  assert.equal(requestSignal.aborted, true)
  finish(json(detail()))
  await assert.rejects(pending, unavailable)
})

test('response-only private and future fields never flow into target objects', () => {
  const raw = { ...detail(), access_token: 'DO_NOT_EXPOSE', diagnostics: { unsafe: true }, future_field: true }
  const value = validateConnectionDetail(raw, id, origin, '"1"')
  assert.equal(Object.hasOwn(value, 'access_token'), false)
  assert.equal(Object.hasOwn(value, 'diagnostics'), false)
  assert.equal(Object.hasOwn(value, 'intent_id'), false)
  assert.equal(JSON.stringify(value).includes('DO_NOT_EXPOSE'), false)
})
