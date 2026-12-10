import test from 'node:test'
import assert from 'node:assert/strict'
import {
  createMCPCredentialsClient,
  credentialStatus,
  formatCredentialMask,
  MCPCredentialError,
} from '../src/platform/mcpCredentials.ts'

const id = '019abd45-1234-7123-8123-123456789abc'
const key = '019abd45-1234-7123-8123-123456789abd'
const item = () => ({
  credential_id: id,
  label: 'WorkBuddy',
  client_id: 'workbuddy' as const,
  token_prefix: '',
  created_at: '2026-12-02T01:00:00Z',
  expires_at: '2027-01-01T01:00:00Z',
  last_used_at: null as string | null,
  revoked_at: null as string | null,
  deleted_at: null as string | null,
  revision: 1,
})
const genericItem = () => ({
  credential_id: id,
  label: 'Office-MCP-Key',
  client_id: 'mcp' as const,
  token_prefix: 'vfs_••••9a4c',
  created_at: '2026-12-10T01:00:00Z',
  expires_at: '2027-03-10T01:00:00Z',
  last_used_at: '2026-12-10T05:30:00Z',
  revoked_at: null as string | null,
  deleted_at: null as string | null,
  revision: 1,
  can_copy: true,
})
const json = (value: unknown, status = 200) =>
  new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } })
const signal = () => new AbortController().signal

test('credential API uses same-origin session, one-time secret, no credential in URLs or list', async () => {
  const calls: Array<{ path: string; options: RequestInit }> = []
  const api = createMCPCredentialsClient((async (path, options) => {
    calls.push({ path: String(path), options: options! })
    return calls.length === 1
      ? json({ items: [item()] })
      : json({ credential: item(), created: true, secret: 'X'.repeat(43) }, 201)
  }) as typeof fetch)
  const page = await api.list(signal())
  assert.equal(page.items.length, 1)
  assert.equal(Object.hasOwn(page.items[0], 'secret'), false)
  const result = await api.create('workbuddy', 'WorkBuddy', 30, key, signal())
  assert.equal(result.secret, 'X'.repeat(43))
  assert.equal(calls[1].path, '/studio/mcp-credentials/v1')
  assert.equal(new Headers(calls[1].options.headers).get('Idempotency-Key'), key)
  for (const call of calls) {
    assert.equal(call.options.credentials, 'same-origin')
    assert.equal(call.options.cache, 'no-store')
    assert.equal(call.options.redirect, 'error')
    assert.equal(call.options.referrerPolicy, 'no-referrer')
    assert.equal(new Headers(call.options.headers).has('Authorization'), false)
    assert.equal(call.path.includes('XXXXX'), false)
  }
})

test('generic MCP key omits client_id on wire and supports 30/90/180/365 TTLs, probe and bodyless DELETE', async () => {
  const calls: Array<{ path: string; options: RequestInit }> = []
  const api = createMCPCredentialsClient((async (path, options) => {
    calls.push({ path: String(path), options: options! })
    if (calls.length === 1) {
      return json({ credential: genericItem(), created: true, secret: 'A'.repeat(43) }, 201)
    }
    if (calls.length === 2) {
      return json({
        ok: true,
        status: 'active',
        credential_id: id,
        expires_at: '2027-03-10T01:00:00Z',
        tools_count: 14,
      })
    }
    return json({ deleted: true, credential_id: id }, 200)
  }) as typeof fetch)

  const created = await api.createGeneric('Office-MCP-Key', 90, key, signal())
  assert.equal(created.credential.client_id, 'mcp')
  assert.equal(created.credential.token_prefix, 'vfs_••••9a4c')
  assert.equal(formatCredentialMask(created.credential), 'vfs_••••9a4c')
  assert.equal(formatCredentialMask(item()), 'id:019abd45')
  assert.deepEqual(JSON.parse(String(calls[0].options.body)), {
    label: 'Office-MCP-Key',
    ttl_days: 90,
  })

  const probed = await api.probe(created.credential, signal())
  assert.equal(probed.tools_count, 14)
  assert.equal(calls[1].path, `/studio/mcp-credentials/v1/${id}/probe`)
  assert.equal(calls[1].options.method, 'POST')
  assert.equal(new Headers(calls[1].options.headers).has('If-Match'), false)
  assert.equal(new Headers(calls[1].options.headers).has('Idempotency-Key'), false)

  const removed = await api.remove(created.credential, signal())
  assert.equal( removed.deleted, true)
  assert.equal(calls[2].path, `/studio/mcp-credentials/v1/${id}`)
  assert.equal(calls[2].options.method, 'DELETE')
  assert.equal(calls[2].options.body, undefined)
  assert.equal(new Headers(calls[2].options.headers).has('Content-Type'), false)
  assert.equal(new Headers(calls[2].options.headers).get('If-Match'), '"1"')
})

test('revealSecret fetches on-demand 43-char plaintext via POST /secret with {} and active-only list enforces can_copy boolean', async () => {
  const calls: Array<{ path: string; options: RequestInit }> = []
  const secretValue = 'Z'.repeat(43)
  const api = createMCPCredentialsClient((async (path, options) => {
    calls.push({ path: String(path), options: options! })
    if (calls.length === 1) {
      return json({ items: [genericItem()] })
    }
    return json({ credential_id: id, secret: secretValue })
  }) as typeof fetch)

  const listed = await api.list(signal())
  assert.equal(listed.items.length, 1)
  assert.equal(listed.items[0].can_copy, true)

  const revealed = await api.revealSecret(listed.items[0], signal())
  assert.equal(revealed.credential_id, id)
  assert.equal(revealed.secret, secretValue)
  assert.equal(calls[1].path, `/studio/mcp-credentials/v1/${id}/secret`)
  assert.equal(calls[1].options.method, 'POST')
  assert.equal(calls[1].options.body, '{}')
  assert.equal(new Headers(calls[1].options.headers).has('If-Match'), false)
  assert.equal(new Headers(calls[1].options.headers).has('Idempotency-Key'), false)

  // Legacy 10-key skew response defaults can_copy to false; non-boolean can_copy or revoked item in list fails closed.
  const skewList = await createMCPCredentialsClient((async () => json({ items: [item()] })) as typeof fetch).list(signal())
  assert.equal(skewList.items[0].can_copy, false)

  for (const badPayload of [
    { items: [{ ...genericItem(), can_copy: 'yes' }] },
    { items: [{ ...genericItem(), revoked_at: '2026-12-10T06:00:00Z' }] },
  ]) {
    await assert.rejects(
      createMCPCredentialsClient((async () => json(badPayload)) as typeof fetch).list(signal()),
      MCPCredentialError,
    )
  }

  for (const badSecret of [
    { credential_id: key, secret: secretValue },
    { credential_id: id, secret: 'short' },
    { credential_id: id, secret: secretValue, extra: 1 },
  ]) {
    await assert.rejects(
      createMCPCredentialsClient((async () => json(badSecret)) as typeof fetch).revealSecret(genericItem(), signal()),
      MCPCredentialError,
    )
  }
})

test('replayed creation including tombstoned record has metadata only and rejects secret leak', async () => {
  const tombstoned = { ...genericItem(), deleted_at: '2026-12-10T06:00:00Z', revoked_at: '2026-12-10T06:00:00Z' }
  const api = createMCPCredentialsClient((async () => json({ credential: tombstoned, created: false })) as typeof fetch)
  const value = await api.createGeneric('Office-MCP-Key', 90, key, signal())
  assert.equal(value.created, false)
  assert.equal(value.secret, undefined)
  assert.equal(value.credential.deleted_at, '2026-12-10T06:00:00Z')

  const listLeakingTombstone = createMCPCredentialsClient((async () => json({ items: [tombstoned] })) as typeof fetch)
  await assert.rejects(listLeakingTombstone.list(signal()), MCPCredentialError)

  const bad = createMCPCredentialsClient((async () =>
    json({ credential: item(), created: false, secret: 'X'.repeat(43) })) as typeof fetch)
  await assert.rejects(bad.create('workbuddy', 'WorkBuddy', 30, key, signal()), MCPCredentialError)
})

test('owner metadata, creation and revoke replies fail closed on unexpected claims', async () => {
  for (const value of [
    { items: [{ ...item(), secret: 'leak' }] },
    { items: [item(), item()] },
    { items: [item()], next: key },
    { items: [{ ...item(), revision: 0 }] },
    { items: [{ ...item(), client_id: 'unknown' }] },
  ]) {
    await assert.rejects(createMCPCredentialsClient((async () => json(value)) as typeof fetch).list(signal()), MCPCredentialError)
  }
  const bad = createMCPCredentialsClient((async () =>
    json({ credential: { ...item(), client_id: 'codex' }, created: true, secret: 'X'.repeat(43) })) as typeof fetch)
  await assert.rejects(bad.create('workbuddy', 'WorkBuddy', 30, key, signal()), MCPCredentialError)
  const wrongRevoke = createMCPCredentialsClient((async () =>
    json({ ...item(), credential_id: key, revoked_at: '2026-12-02T02:00:00Z', revision: 2 })) as typeof fetch)
  await assert.rejects(wrongRevoke.revoke(item(), signal()), MCPCredentialError)
})

test('revocation uses exact expected revision and status helper classifies active/expired/revoked', async () => {
  const api = createMCPCredentialsClient((async (path, options) => {
    assert.equal(path, '/studio/mcp-credentials/v1/' + id + '/revoke')
    assert.equal(new Headers(options?.headers).get('If-Match'), '"1"')
    return json({ ...item(), revoked_at: '2026-12-02T02:00:00Z', revision: 2 })
  }) as typeof fetch)
  const out = await api.revoke(item(), signal())
  assert.equal(out.credential_id, id)
  assert.equal(out.revision, 2)
  assert.equal(credentialStatus(out, Date.parse('2026-12-10T00:00:00Z')), 'revoked')
  assert.equal(credentialStatus(genericItem(), Date.parse('2026-12-15T00:00:00Z')), 'active')
  assert.equal(credentialStatus(genericItem(), Date.parse('2027-04-01T00:00:00Z')), 'expired')
})

test('status failures are classified and aborted calls never dispatch', async () => {
  for (const [status, code] of [
    [401, 'login'],
    [403, 'denied'],
    [409, 'conflict'],
    [412, 'conflict'],
    [423, 'locked'],
    [429, 'limit'],
    [503, 'unavailable'],
  ] as const) {
    const api = createMCPCredentialsClient((async () => json({}, status)) as typeof fetch)
    await assert.rejects(api.list(signal()), e => e instanceof MCPCredentialError && e.code === code)
  }
  let count = 0
  const api = createMCPCredentialsClient((async () => {
    count++
    return json({ items: [] })
  }) as typeof fetch)
  const abort = new AbortController()
  abort.abort()
  await assert.rejects(api.list(abort.signal))
  assert.equal(count, 0)
})
