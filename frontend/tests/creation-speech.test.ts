import test from 'node:test'
import { digest } from '../src/platform/creation-reference.ts'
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
      if (name === 'speech.budget') return {
        tool: 'speech.create', status: 'free', estimated_at: '2026-12-29T00:00:00Z', items: [], reason: null, points: null,
        basis: { count: 1, engine, language: 'zh-CN', candidates: 1, voice_source: 'voice_profile', characters: 3, segments: 1 }
      }
      if (name === 'speech.create') throw new Error('connection lost')
      if (name === 'speech.status') return { task_id: task, project_id: project, status: 'pending' }
      throw new Error('unexpected tool')
    }
  } as Parameters<typeof runSpeechCreation>[1]
  return { host, calls, data, run: (i: unknown) => runSpeechCreation(i, host) }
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

function syntheticWav() {
  const bytes = new Uint8Array(44 + 3 * 32000)
  const view = new DataView(bytes.buffer)
  for (const [offset, value] of [[0, 'RIFF'], [8, 'WAVEfmt '], [36, 'data']] as const)
    bytes.set(new TextEncoder().encode(value), offset)
  for (const [offset, value] of [[4, bytes.length-8], [16,16], [20,65537], [24,16000], [28,32000],
    [32,2+16*65536], [40,bytes.length-44]]) view.setUint32(offset,value,true)
  return bytes
}

test('speech import stops when the selected WAV is released or replaced', async () => {
  for (const kind of ['voice', 'emotion']) for (const stage of ['reuse', 'lock', 'write']) {
    const { host, run } = fixture([])
    const file = new File([syntheticWav()], 'clip.wav')
    const sha256 = await digest(await file.arrayBuffer())
    const input = { action: 'import', engine, kind, label: 'test', handle: intent }
    host.pickedAudio = new Map([[intent, file]])
    host.space.beginWrite = async () => project
    const original = host.call
    let writes = 0, registrations = 0
    const release = () => run({ action: 'release', handle: intent })
    host.call = async (name, args, pid) => {
      if (name === 'speech.voices') {
        if (stage === 'reuse') await release()
        const match = { engine, voice_id: 'test', compatible: true, voice_source: 'project_candidate',
          path: 'speech/voices/test/profile.json', reference: { sha256 } }
        return { ...args, voices: stage === 'reuse' ? [match] : [] }
      }
      if (name === 'project.creation_space') registrations++
      return original(name, args, pid)
    }
    host.lock = async (_, op) => {
      if (stage === 'lock') host.pickedAudio!.set(intent, new File([file], file.name))
      return op()
    }
    host.writeReference = async meta => {
      writes++
      if (stage === 'write') await release()
      return { status: 'hit', artifact_id: profileID, mime: meta.mime, size: meta.size, sha256 }
    }
    await assert.rejects(run({ ...input, handle: [intent] }), /INVALID_SPEECH_ID/)
    await assert.rejects(run({ action: 'release', handle: [intent] }), /INVALID_SPEECH_ID/)
    await assert.rejects(run(input), /REFERENCE_EXPIRED/)
    assert.equal(writes, stage === 'write' ? 1 : 0)
    assert.equal(registrations, 0)
  }
})

test('speech reuses a matching WAV only with the current model and revision profile', async () => {
  const bytes = syntheticWav()
  const reference = { artifact_id: 'vfa1_' + intent, sha256: await digest(bytes.buffer) }
  for (const mode of ['match', 'model', 'profile', 'missing', 'audio']) {
    const { host, run, calls } = fixture(mode === 'missing' ? [] : [voiceFile])
    host.pick = async () => new File([bytes], 'clip.wav')
    host.space.beginWrite = async () => project
    host.lock = async () => assert.fail('unexpected write')
    const original = host.call
    host.call = async (name, args, pid) => {
      if (name !== 'speech.voices') return original(name, args, pid)
      return { ...args, voices: [{
        voice_source: 'project_candidate', compatible: true, engine, voice_id: 'test', path: voiceFile.path,
        voice_profile: mode === 'profile' ? 'vfa1_' + task : profileID,
        model_manifest_sha256: mode === 'model' ? '2'.repeat(64) : model_manifest_sha256,
        reference: mode === 'audio' ? { ...reference, artifact_id: 'legacy' } : reference
      }] }
    }
    const result = run({ action: 'import', kind: 'voice', label: 'test', engine })
    if (mode === 'match') assert.deepEqual(await result, { voiceId: 'test' })
    else await assert.rejects(result, /INVALID_SPEECH_(VOICE|FILE)/)
    assert.equal(calls.some(([name]) => name === 'project.creation_space'), false)
  }
})

test('speech WAV retries the original Artifact write and registers only the verified fixed ID', async () => {
  const { host, calls, run } = fixture([])
  const bytes = syntheticWav()
  host.pick = async () => new File([bytes], 'clip.wav')
  host.space.beginWrite = async () => project
  host.lock = async (_, op) => op()
  const ids = [intent, task]
  host.uuid = () => ids.shift()!
  const writes: string[] = []
  host.writeReference = async (request, body) => {
    writes.push(request.write_id)
    assert.equal(request.mode, 'prepare_media')
    assert.deepEqual(request.source, { kind: 'user_import', project_id: project })
    assert.equal(request.mime, 'audio/wav')
    assert.deepEqual(new Uint8Array(body), bytes)
    if (writes.length === 1) throw Error('receipt lost')
    return { status:'hit', artifact_id:profileID, mime:request.mime, size:request.size, sha256:request.sha256 }
  }
  const original = host.call
  host.call = async (name, args, pid) => {
    if (name === 'project.creation_space') {
      calls.push([name, args])
      return { state: 'ready', project_id: project }
    }
    return original(name, args, pid)
  }
  const input = { action:'import', kind:'emotion', engine }
  await assert.rejects(run(input), /receipt lost/)
  assert.ok(!calls.some(([name]) => name === 'project.creation_space'))
  assert.deepEqual(await run(input), { emotionId: task })
  assert.deepEqual(writes, [intent, intent])
  const audio = calls.at(-1)![1].audio as Record<string, unknown>
  assert.equal(audio.artifact_id, profileID)
  assert.deepEqual(Object.keys(audio).sort(), ['artifact_id','commit_id','expected_revision_id','kind','sha256'])
  assert.ok(!calls.some(([name]) => name === 'artifact.write'))
})

test('history audio pins the task slot and does not default to the personal project', async () => {
  const { host, run, calls } = fixture()
  const bytes = new Uint8Array(48)
  const sha256 = await digest(bytes.buffer)
  const input = { action:'historyAudio', taskId:task, version:'original', artifact_id:profileID, sha256, size:48 }
  let reads = 0
  host.space.lookup = async () => { throw Error('wrong project') }
  host.preview = async (pid, selected, fixed, sha, selector) => {
    reads++
    assert.deepEqual([pid, selected, fixed, sha, selector],
      ['', task, profileID, sha256, { name:'original.wav', history:true, size:48 }])
    return new Blob([bytes], {type:'audio/wav'})
  }
  assert.deepEqual(await run(input), { url:'data:audio/wav;base64,' + 'A'.repeat(64) })
  for (const change of [{ project_id:project }, { version:'report' }, { artifact_id:project },
    { size:43 }, { size:16777217 }, { sha256:'x' }, { url:'https://invalid.example' }])
    await assert.rejects(run({ ...input, ...change }))
  assert.equal(reads, 1)
  assert.equal(calls.length, 0)
  bytes[0] = 1
  await assert.rejects(run(input), /INVALID_SPEECH_AUDIO/)
})

test('speech preview binds revision or output name and rejects corrupted Artifact bytes', async () => {
  const { host, run } = fixture()
  const bytes = new Uint8Array(48)
  const reference = { artifact_id: profileID, sha256: await digest(bytes.buffer) }
  const voice = 'v-' + intent
  const original = host.call
  host.call = async (name, args, pid) => {
    if (name === 'speech.voices') return { ...args, voices: [{
      voice_source: 'project_candidate', compatible: true, voice_id: voice,
      path: 'speech/voices/' + voice + '/profile.json', reference
    }] }
    if (name === 'speech.result') return { ...args, status:'succeeded',
      outputs:[{ ...reference, name:'editing.wav', mime:'audio/wav', size:bytes.length }] }
    return original(name, args, pid)
  }
  host.preview = async (pid, selected, fixed, sha, selector) => {
    assert.deepEqual([pid, fixed, sha], [project, profileID, reference.sha256])
    assert.deepEqual([selected, selector], selected ? [task, { name:'editing.wav' }] :
      ['', { revision_id:task, voice_id:voice }])
    return new Blob([bytes], {type:'audio/wav'})
  }
  const result = { action:'result', taskId:task, version:'editing' }
  const expected = { url:'data:audio/wav;base64,' + 'A'.repeat(64) }
  assert.deepEqual(await run({ action:'preview', voiceId:voice }), expected)
  assert.deepEqual(await run(result), expected)
  bytes[0]++
  await assert.rejects(run(result), /INVALID_SPEECH_AUDIO/)
  await assert.rejects(run({ ...result, version:'original' }), /INVALID_SPEECH_AUDIO/)
})

test('speech quote checks fixed inputs without a write and detects revision changes', async () => {
  const { calls, data, run } = fixture()
  assert.deepEqual(await run({ ...request, action: 'quote' }), { lines: ['本次免费'], uncertain: false, revision: task })
  assert.deepEqual(calls.at(-1), ['speech.budget', { tool: 'speech.create', arguments: {
    project_id: project, revision_id: task, voice_profile: profileID, engine, language: 'zh-CN',
    text: request.text, utterance_id: 'studio-preview'
  } }])
  await assert.rejects(run({ ...request, action: 'quote', text: '不同文本' }), /INVALID_CREATION_QUOTE/)
  await assert.rejects(run({ ...request, expectedRevision: project }), /SPEECH_REVISION_CHANGED/)
  assert.equal(data.size, 0)
  assert.equal(calls.some(([name]) => name === 'speech.create'), false)
})
