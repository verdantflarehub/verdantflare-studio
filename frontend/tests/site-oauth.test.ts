import test from 'node:test'
import assert from 'node:assert/strict'
import { siteRequest, listSiteGrants, disconnectSiteGrant, confirmSite } from '../src/platform/siteOAuth.ts'

const id = '019abd45-1234-7123-8123-123456789abc'
const op = '019abd45-1234-7123-8123-123456789abd'
const date = new Date(Date.now() + 120000).toISOString()
const row = {
  grant_id: id,
  display_name: 'test',
  authorized_at: date,
  expires_at: date,
  revision: 2,
  resource_kind: 'standard',
  status: 'pending',
} as const

test('site consent requires exactly one opaque request and a same-site resource', async (t) => {
  assert.equal(siteRequest({ mcp_oauth_request: id }), id)
  assert.equal(siteRequest({ mcp_oauth_request: id, redirect: '/' }), '')
  assert.equal(siteRequest({ mcp_oauth_request: [id, id] }), '')
  const origin = 'https://studio.example.com'
  Object.defineProperty(globalThis, 'location', { value: { origin }, configurable: true })
  t.after(() => Reflect.deleteProperty(globalThis, 'location'))
  let resource = origin + '/mcp'
  t.mock.method(globalThis, 'fetch', async () =>
    Response.json({
      request_id: id,
      user: 'member',
      organization: 'studio',
      client_name: 'test',
      resource,
      persistent: true,
      full: false,
      csrf_proof: 'a'.repeat(43),
      expires_at: date,
    }),
  )
  const signal = new AbortController().signal
  assert.equal((await confirmSite(id, signal)).resource, resource)
  resource = 'https://other.example.com/mcp'
  await assert.rejects(confirmSite(id, signal))
})
test('grant listing rejects duplicate pages and disconnect binds receipt, operation and revision', async (t) => {
  let reply: unknown = { items: [row] }
  t.mock.method(globalThis, 'fetch', async (path: string, options: RequestInit) => {
    assert.equal(options.credentials, 'same-origin')
    assert.equal(options.cache, 'no-store')
    assert.equal(options.redirect, 'error')
    if (path.endsWith('/revoke')) {
      assert.equal(options.method, 'POST')
      assert.deepEqual(options.headers, { 'If-Match': '"2"', 'Idempotency-Key': op })
    }
    return Response.json(reply)
  })
  const signal = new AbortController().signal
  assert.deepEqual(await listSiteGrants(signal), [row])
  reply = { items: [row], next: id }
  await assert.rejects(listSiteGrants(signal))
  reply = { grant_id: id, operation_id: id, revision: 3 }
  await assert.rejects(disconnectSiteGrant(row, op, signal))
  reply = { grant_id: id, operation_id: op, revision: 3 }
  await disconnectSiteGrant(row, op, signal)
})
