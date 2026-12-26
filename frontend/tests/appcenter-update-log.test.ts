import test from 'node:test'
import assert from 'node:assert/strict'
import { readUpdateLog, updateReason } from '../src/app-center/update-log.ts'

const scope = { stationId: 'station', organizationId: 'org', userId: 'user' }
const entry = { sourceVersion: '0.1.22', targetVersion: '0.1.24', finishedAt: '2026-12-26T22:06:51+08:00', result: 'failed', reasonCode: 'INSTALLATION_BUSY', inFlight: 6 }
const signal = new AbortController().signal
const read = (changes: object) => readUpdateLog('apimart', scope, signal, async (url, options) => {
  assert.equal(url, '/studio/appcenter/v2/logs/apimart')
  assert.equal(options?.cache, 'no-store')
  assert.equal(options?.signal, signal)
  return Response.json({ appId: 'apimart', ...scope, items: [], ...changes })
})

test('log retains earlier failure after successful upgrade and explains recorded occupancy', async () => {
  const success = { ...entry, result: 'succeeded', reasonCode: '', finishedAt: '2026-12-26T22:30:21+08:00' }
  const rows = await read({ items: [success, entry] })
  assert.equal(updateReason(rows[0]), '')
  assert.match(updateReason(rows[1]), /6 条调用/)
  assert.deepEqual(await read({}), [])
})

test('log rejects wrong scope, wrong app, malformed or unavailable history', async () => {
  for (const key of ['userId','appId','stationId','organizationId']) await assert.rejects(read({ [key]: 'other' }))
  for (const items of [[null], [{ ...entry, result: 'running' }], Array(21).fill(entry)]) await assert.rejects(read({ items }))
  await assert.rejects(readUpdateLog('apimart', scope, signal, async () => new Response(null, { status: 503 })))
  await assert.rejects(readUpdateLog('../app', scope, signal, async () => { throw new Error('unexpected request') }), /Invalid application/)
})
