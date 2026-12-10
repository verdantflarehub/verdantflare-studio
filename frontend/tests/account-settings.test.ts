import test from 'node:test'
import assert from 'node:assert/strict'
import {
  AccountSettingsError,
  createAccountSettingsClient,
  normalizeServerDisplayName,
  validatePasswordChangeInput,
} from '../src/platform/accountSettings.ts'

const json = (value: unknown, status = 200) =>
  new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } })
const signal = () => new AbortController().signal

const sampleSettings = () => ({
  station_id: '019abd45-1234-7123-8123-123456789abc',
  display_name: '青焰 5090 主站',
  effective_name: '青焰 5090 主站',
  core_version: '0.3.94',
  studio_version: '0.5.271',
  revision: 1,
  updated_at: '2026-12-10T07:00:00Z',
})

test('validatePasswordChangeInput enforces 12 chars minimum, 72 UTF-8 bytes maximum, and non-identical password without trimming', () => {
  assert.equal(validatePasswordChangeInput('old-pass-123', 'a'.repeat(12)), null)
  assert.equal(validatePasswordChangeInput('old-pass-123', 'a'.repeat(72)), null)
  assert.equal(validatePasswordChangeInput('old-pass-123', '  ' + 'a'.repeat(10)), null)
  assert.notEqual(validatePasswordChangeInput('old-pass-123', 'a'.repeat(11)), null)
  assert.notEqual(validatePasswordChangeInput('old-pass-123', 'a'.repeat(73)), null)
  // 25 CJK chars = 75 UTF-8 bytes (>72) -> rejected
  assert.notEqual(validatePasswordChangeInput('old-pass-123', '中'.repeat(25)), null)
  // 12 CJK chars = 12 chars, 36 UTF-8 bytes -> accepted
  assert.equal(validatePasswordChangeInput('old-pass-123', '中'.repeat(12)), null)
  // 8 CJK chars = 24 UTF-8 bytes, <12 chars -> rejected
  assert.notEqual(validatePasswordChangeInput('old-pass-123', '中'.repeat(8)), null)
  assert.notEqual(validatePasswordChangeInput('same-password-123', 'same-password-123'), null)
})

test('normalizeServerDisplayName trims outer spaces and rejects >64 runes or control characters', () => {
  assert.deepEqual(normalizeServerDisplayName('  青焰主站  '), {
    valid: true,
    normalized: '青焰主站',
  })
  assert.deepEqual(normalizeServerDisplayName('   '), { valid: true, normalized: '' })
  assert.equal(normalizeServerDisplayName('站'.repeat(64)).valid, true)
  assert.equal(normalizeServerDisplayName('站'.repeat(65)).valid, false)
  assert.equal(normalizeServerDisplayName('bad\nname').valid, false)
  assert.equal(normalizeServerDisplayName('bad\x00name').valid, false)
  assert.equal(normalizeServerDisplayName('bad\x7fname').valid, false)
})

test('account password client classifies 400/401/403/423/503 and preserves untrimmed passwords', async () => {
  let receivedBody = ''
  const okClient = createAccountSettingsClient((async (path, options) => {
    assert.equal(path, '/studio/account/password/v1')
    assert.equal(options?.method, 'POST')
    assert.equal(options?.credentials, 'same-origin')
    receivedBody = String(options?.body)
    return json({ changed: true }, 200)
  }) as typeof fetch)

  const res = await okClient.changePassword(' old-secret ', ' new-secret-123 ', signal())
  assert.deepEqual(res, { changed: true })
  assert.deepEqual(JSON.parse(receivedBody), {
    current_password: ' old-secret ',
    new_password: ' new-secret-123 ',
  })

  for (const [status, code] of [
    [400, 'invalid'],
    [401, 'login'],
    [403, 'denied'],
    [423, 'locked'],
    [503, 'unavailable'],
  ] as const) {
    const errClient = createAccountSettingsClient((async () => json({}, status)) as typeof fetch)
    await assert.rejects(
      errClient.changePassword('old-password-1', 'new-password-123', signal()),
      e => e instanceof AccountSettingsError && e.code === code,
    )
  }
})

test('server settings client sends If-Match on PUT, maps 412 to conflict, and fails closed on extra fields', async () => {
  const calls: Array<{ path: string; options: RequestInit }> = []
  const client = createAccountSettingsClient((async (path, options) => {
    calls.push({ path: String(path), options: options! })
    if (options?.method === 'GET') return json(sampleSettings())
    return json({ ...sampleSettings(), display_name: '新服务器名', effective_name: '新服务器名', revision: 2 })
  }) as typeof fetch)

  const current = await client.getServerSettings(signal())
  assert.equal(current.revision, 1)
  assert.equal(current.studio_version, '0.5.271')

  const updated = await client.updateServerSettings('  新服务器名  ', current.revision, signal())
  assert.equal(updated.revision, 2)
  assert.equal(updated.display_name, '新服务器名')
  assert.equal(calls[1].options.method, 'PUT')
  assert.equal(new Headers(calls[1].options.headers).get('If-Match'), '"1"')

  const stale = createAccountSettingsClient((async () => json({}, 412)) as typeof fetch)
  await assert.rejects(
    stale.updateServerSettings('新服务器名', 1, signal()),
    e => e instanceof AccountSettingsError && e.code === 'conflict',
  )

  const leaked = createAccountSettingsClient((async () =>
    json({ ...sampleSettings(), extra_field: true })) as typeof fetch)
  await assert.rejects(leaked.getServerSettings(signal()), AccountSettingsError)
})
