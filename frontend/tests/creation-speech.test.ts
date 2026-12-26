import test from 'node:test'
import assert from 'node:assert/strict'
import { runSpeechCreation } from '../src/platform/creation-speech.ts'

const project = '01980000-0000-7000-8000-000000000011'
const task = '01980000-0000-7000-8000-000000000012'
const intent = '01980000-0000-7000-8000-000000000013'
const model_manifest_sha256 = '1'.repeat(64)
const engine = 'indextts2'
const request = { action: 'submit', engine, voiceId: 'test', text: '早上好', language: 'zh-CN' }
const profile = { store_id: intent, artifact_id: task, version_id: project }

const profileID = 'vfa1_' + profile.version_id
const voiceFile = { path: 'speech/voices/test/profile.json', content_ref: profile }

function fixture(files: unknown[] = [voiceFile], voiceProfile: unknown = profileID) {
  const calls: [string, Record<string, unknown>][] = []
  const data = new Map<string, string>()
  const host = {
    storage: { getItem: k => data.get(k), setItem: (k, v) => data.set(k, v), removeItem: k => data.delete(k) },
    context: { stationId: 's', organizationId: 'o', userId: 'u', installationId: 'i' },
    uuid: () => intent,
    space: { lookup: async () => ({ state: 'ready', projectID: project }) },
    async call(name, args) {
      calls.push([name, args])
      if (name === 'speech.capabilities') return { engines: [{ engine, languages: ['zh-CN'], emotion_inputs: ['emotion_reference'], model_manifest_sha256 }] }
      if (name === 'project.open') return { project_id: project, revision_id: task, can_write: true, manifest: { files } }
      if (name === 'speech.voices') return { ...args, voices: [{
        voice_id: 'test', voice_profile: voiceProfile, engine, compatible: true, model_manifest_sha256,
        voice_source: 'project_candidate', path: 'speech/voices/test/profile.json'
      }] }
      if (name === 'speech.create') throw new Error('connection lost')
      if (name === 'speech.status') return { task_id: task, project_id: project, status: 'pending' }
      throw new Error('unexpected tool')
    }
  } as Parameters<typeof runSpeechCreation>[1]
  return { calls, data, run: (i: unknown) => runSpeechCreation(i, host) }
}

test('speech binds the current voice and revision and only reads after a lost response', async () => {
  const { calls, data, run } = fixture()
  await assert.rejects(run(request), /connection lost/)
  assert.deepEqual(Array.from(data.values()), [intent])
  assert.deepEqual(calls.at(-1), ['speech.create', {
    project_id: project, revision_id: task, voice_profile: profileID, engine, language: 'zh-CN',
    text: request.text, idempotency_key: 'speech:' + intent, utterance_id: 'studio-' + intent
  }])
  await assert.rejects(run(request), /CHECK_PREVIOUS_SUBMISSION/)
  assert.equal((await run({ action: 'status' })).taskId, task)
  assert.equal(data.size, 0)
  assert.deepEqual(calls.at(-1), ['speech.status', { project_id: project, idempotency_key: 'speech:' + intent }])
  assert.equal(calls.filter(([name]) => name === 'speech.create').length, 1)
})

test('speech accepts neither caller-selected projects or artifacts nor external engines', async () => {
  const { run, calls } = fixture()
  for (const input of [{ project_id: project }, { content_ref: profile }, { engine: 'remote' },
    { voiceId: 'missing' }, { emotionText: 'hello', emotionId: task }]) {
    await assert.rejects(run({ ...request, ...input }))
  }
  assert.ok(!calls.some(([name]) => name === 'speech.create'))
})

test('speech only submits fixed IDs for files bound to the open revision', async () => {
  const emotion = { path: 'speech/emotions/' + task + '.wav', content_ref: { ...profile, version_id: intent } }
  const input = { ...request, emotionId: task, alpha: 0.5 }
  const { run, calls } = fixture([voiceFile, emotion])
  await assert.rejects(run(input), /connection lost/)
  const args = calls.at(-1)![1]
  assert.equal(args.voice_profile, profileID)
  assert.deepEqual(args.emotion_reference, { artifact_id: 'vfa1_' + intent, alpha: 0.5 })
  assert.doesNotMatch(JSON.stringify(args), /content_ref|version_id|store_id/)
  for (const f of [fixture([voiceFile]), fixture([emotion]), fixture([voiceFile, emotion, emotion]),
    fixture([voiceFile, emotion], profile), fixture([voiceFile, emotion], 'vfa1_' + task),
    fixture([voiceFile, { ...emotion, artifact_id: profileID }])]) {
    await assert.rejects(f.run(input), /INVALID_SPEECH_(VOICE|FILE)/)
    assert.equal(f.data.size, 0)
    assert.ok(!f.calls.some(([name]) => name === 'speech.create'))
  }
})
