import test from 'node:test'
import assert from 'node:assert/strict'
import { creationSpaceClient } from '../src/platform/creation-space.ts'

const projectID = '019c20dd-116b-7311-89fe-0ae933450001'
const other = '019c20dd-116b-7311-89fe-0ae933450002'
const ready = { state: 'ready', project_id: projectID }
const selection = { projectID, taskID: 'imgtask-1234567890abcdef', sha256: 'a'.repeat(64) }
const archive = {status:'archived', artifact_id:'vfa1_' + other, size:200, sha256:selection.sha256, media_type:'image/png'}
function tool(name: string, fields: string) {
  return { name, inputSchema: { properties: Object.fromEntries(fields.split(' ').map(f => [f, {}])) } }
}
const tools = [
  tool('image.archive_for_video', 'project_id task_id expected_sha256'),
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

test('same-space MOSS handoff returns the fixed Image version without Video import', async () => {
  const { client, calls } = fixture([ready, archive])
  assert.deepEqual(await client.importMossReference(selection), {
    projectID, artifactID: archive.artifact_id, sha256: selection.sha256
  })
  assert.deepEqual(calls, [
    ['project.creation_space', { action: 'lookup' }],
    ['image.archive_for_video', { project_id: projectID, task_id: selection.taskID, expected_sha256: selection.sha256 }, projectID]
  ])
})

test('reject missing handoff contract, wrong project, changed digest and unsafe receipts', async () => {
  const old = fixture([], [tool('image.archive_for_video', 'project_id')])
  await assert.rejects(old.client.importMossReference(selection), /契约不兼容/)
  assert.equal(old.calls.length, 0)
  const changed = fixture([{ ...ready, project_id: other }])
  await assert.rejects(changed.client.importMossReference(selection), /不在当前/)
  assert.equal(changed.calls.length, 1)
  for (const change of [{sha256:'b'.repeat(64)}, {artifact_id:'art_'+'a'.repeat(32)}, {artifact_id:'vfa1_bad'},
    {source_content_ref:{}}, {size:0}, {size:1.5}, {media_type:'video/mp4'}, {status:'pending'}, {download_path:'private'}]) {
    const { client, calls } = fixture([ready, {...archive, ...change}])
    await assert.rejects(client.importMossReference(selection), /不一致/)
    assert.equal(calls.length, 2)
  }
})
