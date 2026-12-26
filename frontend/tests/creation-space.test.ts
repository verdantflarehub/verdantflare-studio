import test from 'node:test'
import assert from 'node:assert/strict'
import { creationSpaceClient } from '../src/platform/creation-space.ts'

const projectID = '019c20dd-116b-7311-89fe-0ae933450001'
const other = '019c20dd-116b-7311-89fe-0ae933450002'
const ready = { state: 'ready', project_id: projectID }
const selection = { projectID, taskID: 'imgtask-1234567890abcdef', sha256: 'a'.repeat(64), importKey: 'intent-1' }
const ref = { store_id: projectID, artifact_id: other, version_id: '019c20dd-116b-7311-89fe-0ae933450003' }
const archive = {
  status: 'archived', project_id: projectID, image_task_id: selection.taskID, filename: 'moss.png',
  size: 200, sha256: selection.sha256, source_content_ref: ref, image_artifact_id: 'art_' + 'a'.repeat(32)
}
const imported = {
  ...archive, status: 'committed', import_id: 'imp_' + 'c'.repeat(32),
  artifact: { project_id: projectID, operation: 'video.import', artifact_id: 'art_' + 'b'.repeat(32),
    filename: archive.filename, sha256: selection.sha256, size: archive.size },
  purpose: 'reference', source_verification: 'station_artifact'
}
function tool(name: string, fields: string) {
  return { name, inputSchema: { properties: Object.fromEntries(fields.split(' ').map(f => [f, {}])) } }
}
const tools = [
  tool('image.archive_for_video', 'project_id task_id expected_sha256'),
  tool('video.import_prepare', 'project_id idempotency_key filename size sha256 purpose image_task_id source_content_ref')
]

function fixture(replies: unknown[], catalog = tools) {
  const calls: unknown[][] = []
  const client = creationSpaceClient(async (...args) => {
    calls.push(args)
    const reply = replies.shift()
    if (reply instanceof Error) throw reply
    return reply
  }, async () => catalog)
  return { calls, client }
}

test('reading an empty or incomplete space does not create it; ensure never supplies project or owner', async () => {
  const { client, calls } = fixture([{ state: 'absent' }, { state: 'preparing' }, ready])
  assert.deepEqual(await client.history('image'), { state: 'absent' })
  assert.deepEqual(await client.history('video'), { state: 'preparing' })
  assert.equal(await client.beginWrite(), projectID)
  assert.deepEqual(calls, ['lookup', 'lookup', 'ensure'].map(action => ['project.creation_space', { action }]))
})

test('history is project-filtered and rechecks the account; no global fallback or stale mixed results', async () => {
  const result = { tasks: [{ project_id: projectID }], total: 1 }
  const { client, calls } = fixture([ready, result, { ...ready, project_id: other }, result])
  assert.deepEqual(await client.history('video'), { state: 'ready', projectID, ...result })
  assert.deepEqual(calls[1], ['video.list', { project_id: projectID, limit: 20, offset: 0 }, projectID])
  await assert.rejects(client.history('image'), /无法核对/)
  assert.deepEqual(calls[3], ['image.list', { project_id: other, limit: 20, offset: 0 }, other])
})

test('an uncertain write never retries or uses a default project', async () => {
  for (const reply of [new Error('timeout'), { state: 'absent' }, { ...ready, isError: true },
    { ...ready, project_id: 'prj_studio_default' }, {}]) {
    const { client, calls } = fixture([reply])
    await assert.rejects(client.beginWrite())
    assert.equal(calls.length, 1)
  }
})

test('same-space handoff consumes one pinned Director archive, no bytes or generation', async () => {
  const { client, calls } = fixture([ready, archive, imported])
  assert.deepEqual(await client.importMossReference(selection), {
    projectID, importID: imported.import_id, artifactID: imported.artifact.artifact_id, sha256: selection.sha256
  })
  assert.deepEqual(calls, [
    ['project.creation_space', { action: 'lookup' }],
    ['image.archive_for_video', { project_id: projectID, task_id: selection.taskID, expected_sha256: selection.sha256 }, projectID],
    ['video.import_prepare', {
      project_id: projectID, filename: archive.filename, size: archive.size, sha256: selection.sha256,
      idempotency_key: selection.importKey, purpose: 'reference', source_content_ref: ref, image_task_id: selection.taskID
    }, projectID]
  ])
})

test('the verified import must point to a matching Video artifact, never the original Image ID', async () => {
  for (const change of [{ artifact_id: archive.image_artifact_id }, { sha256: 'd'.repeat(64) }, { project_id: other }]) {
    const { client } = fixture([ready, archive, { ...imported, artifact: { ...imported.artifact, ...change } }])
    await assert.rejects(client.importMossReference(selection), /文件不匹配/)
  }
})

test('missing tools, changed ownership, altered checksum, unverified source and changed version fail closed', async () => {
  const old = fixture([], [tools[0], tool('video.import_prepare', 'project_id')])
  await assert.rejects(old.client.importMossReference(selection), /契约不兼容/)
  assert.equal(old.calls.length, 0)
  for (const replies of [
    [{ ...ready, project_id: other }], [ready, { ...archive, sha256: 'b'.repeat(64) }],
    [ready, archive, { ...imported, source_verification: 'caller_supplied' }],
    [ready, archive, { ...imported, source_content_ref: { ...ref, version_id: other } }]
  ]) {
    const { calls, client } = fixture([...replies])
    await assert.rejects(client.importMossReference(selection), /不在当前|不一致|核验/)
    assert.equal(calls.length, replies.length)
  }
})
