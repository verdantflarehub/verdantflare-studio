import { creationBudget } from './creation-budget.ts'
import { fixedID } from './creation-receipt.ts'
import { digest, uploadReference, type ReferenceWriter } from './creation-reference.ts'
import { fields, record, selected, type Row } from './creation-request.ts'
import type { creationSpaceClient } from './creation-space'
import type { AppContext } from '../app-dashboard/types'

export type SpeechPreview = { revision_id: string; voice_id: string } | { name: string } |
  { name: string; history: true; size: number }
type Host = {
  space: ReturnType<typeof creationSpaceClient>
  context: AppContext
  storage: Storage
  uuid: () => string
  call: (name: string, args: Row, project?: string) => Promise<unknown>
  pick: () => Promise<File>
  pickedAudio?: Map<string, File>
  writeReference?: ReferenceWriter
  lock: <T>(name: string, operation: () => Promise<T>) => Promise<T>
  preview: (project: string, task: string, fixed: string, sha: string, speech: SpeechPreview) => Promise<Blob>
}
function engineId(value: unknown) {
  if (typeof value !== 'string' || !/^[a-z0-9][a-z0-9._-]{0,63}$/i.test(value)) throw Error('INVALID_SPEECH_MODEL')
  return value
}
const sha = /^[a-f0-9]{64}$/
const id = (v: unknown) => {
  if (typeof v !== 'string' || !/^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(v))
    throw new Error('INVALID_SPEECH_ID')
  return v
}
function ref(v: unknown) {
  const r = record(v)
  return { store_id: id(r.store_id), artifact_id: id(r.artifact_id), version_id: id(r.version_id) }
}
function revisionArtifact(files: Row[], path: unknown) {
  const matches = files.filter(file => file.path === path)
  if (matches.length !== 1) throw Error('INVALID_SPEECH_FILE')
  const file = matches[0]
  const version = file.content_ref === undefined ? undefined : 'vfa1_' + ref(file.content_ref).version_id
  const fixed = file.artifact_id === undefined ? version : file.artifact_id
  if (typeof fixed !== 'string' || !fixedID.test(fixed) || (version && version !== fixed))
    throw Error('INVALID_SPEECH_FILE')
  return fixed
}
function rows(v: unknown): Row[] {
  if (!Array.isArray(v)) throw new Error('INVALID_SPEECH_RESPONSE')
  return v.map(record)
}

async function audio(host: Host, project: string, task: string, entry: Row, speech: SpeechPreview) {
  const fixed = entry.artifact_id
  if (typeof fixed !== 'string' || !fixedID.test(fixed) || typeof entry.sha256 !== 'string' ||
      !sha.test(entry.sha256) || ('name' in speech && (entry.mime !== 'audio/wav' || !Number.isSafeInteger(entry.size))))
    throw new Error('INVALID_SPEECH_AUDIO')
  const blob = await host.preview(project, task, fixed, entry.sha256, speech)
  if (blob.type !== 'audio/wav' || blob.size < 44 || blob.size > (task ? 32 : 2) * 1024 * 1024 ||
      (entry.size !== undefined && blob.size !== entry.size)) throw new Error('INVALID_SPEECH_AUDIO')
  const data = await blob.arrayBuffer()
  if (await digest(data) !== entry.sha256) throw new Error('INVALID_SPEECH_AUDIO')
  let raw = ''
  const bytes = new Uint8Array(data)
  for (let i = 0; i < bytes.length; i += 8192) raw += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return { url: 'data:audio/wav;base64,' + btoa(raw) }
}

async function models(host: Host) {
  const caps = record(await host.call('speech.capabilities', {}))
  return rows(caps.engines).filter(e => typeof e.engine === 'string' && /^[a-z0-9][a-z0-9._-]{0,63}$/i.test(e.engine) &&
    e.enabled !== false && e.configured !== false && e.can_submit !== false && e.execution_state !== 'catalog_only' &&
    typeof e.model_manifest_sha256 === 'string' && sha.test(e.model_manifest_sha256) && !/^0+$/.test(e.model_manifest_sha256))
    .map(e => ({
      engine: String(e.engine), ready: e.ready === true, model: e.model_manifest_sha256,
      languages: Array.isArray(e.languages) ? e.languages.filter(l => typeof l === 'string') : [],
      limit: typeof e.max_text_chars === 'number' ? Math.min(500, e.max_text_chars) : 300,
      emotion: Array.isArray(e.emotion_inputs) && e.emotion_inputs.includes('emotion_reference')
    }))
}

async function openSpace(host: Host, project_id: string, write: boolean) {
  const opened = record(await host.call('project.open', { project_id, ...(write ? { require_write: true } : {}) }, project_id))
  if (opened.project_id !== project_id || (write && !opened.can_write)) throw new Error('INVALID_SPEECH_SPACE')
  const scope = { project_id, revision_id: id(opened.revision_id) }
  const list = record(await host.call('speech.voices', scope, project_id))
  if (list.project_id !== project_id || list.revision_id !== scope.revision_id) throw new Error('INVALID_SPEECH_SPACE')
  const voices = rows(list.voices).filter(v => v.voice_source === 'project_candidate' && v.compatible === true &&
    typeof v.voice_id === 'string' && v.path === 'speech/voices/' + v.voice_id + '/profile.json')
  return { scope, voices, files: rows(record(opened.manifest).files) }
}

async function checkWav(file?: File) {
  if (!file || !/\.wav$/i.test(file.name) || file.size < 44 || file.size > 2 * 1024 * 1024) throw Error('INVALID_WAV')
  const data = await file.arrayBuffer()
  const view = new DataView(data)
  if (view.getUint32(0) !== 0x52494646 || view.getUint32(8) !== 0x57415645) throw Error('INVALID_WAV')
  let rate = 0, size = 0
  for (let pos = 12; pos + 8 <= data.byteLength;) {
    const type = view.getUint32(pos), length = view.getUint32(pos + 4, true)
    pos += 8
    if (length > data.byteLength - pos) throw Error('INVALID_WAV')
    if (type === 0x666d7420 && length >= 16) {
      if (view.getUint16(pos, true) !== 1 || view.getUint16(pos + 2, true) !== 1) throw Error('INVALID_WAV')
      rate = view.getUint32(pos + 8, true)
    }
    if (type === 0x64617461) size = length
    pos += length + (length % 2)
  }
  if (!rate || size / rate < 3 || size / rate > 15) throw Error('INVALID_WAV')
  return data
}

async function importAudio(input: Row, host: Host) {
  fields(input, ['action', 'kind', 'engine', 'label', 'handle'])
  const kind = selected(input.kind, ['emotion', 'voice'])
  const engine = engineId(input.engine)
  const label = typeof input.label === 'string' ? input.label.trim() : ''
  if (kind === 'voice' && (!label || label.length > 64)) throw new Error('INVALID_VOICE_NAME')
  const handle = input.handle === undefined ? undefined : id(input.handle)
  const file = handle === undefined ? await host.pick() : host.pickedAudio?.get(handle)
  function verifySelection() {
    if (handle !== undefined && (!file || host.pickedAudio?.get(handle) !== file)) throw Error('REFERENCE_EXPIRED')
  }
  verifySelection()
  const data = await checkWav(file)
  const sha256 = await digest(data)
  verifySelection()
  const model = (await models(host)).find(m => m.engine === engine)
  if (!model || (kind === 'emotion' && !model.emotion)) throw new Error('INVALID_SPEECH_MODEL')
  verifySelection()
  const project_id = await host.space.beginWrite()
  verifySelection()
  const { scope, voices, files } = await openSpace(host, project_id, true)
  verifySelection()
  if (kind === 'voice') {
    const existing = voices.find(v => v.engine === engine && record(v.reference).sha256 === sha256)
    if (existing) {
      const audio = record(existing.reference).artifact_id
      if (existing.model_manifest_sha256 !== model.model || typeof audio !== 'string' || !fixedID.test(audio) ||
          existing.voice_profile !== revisionArtifact(files, existing.path)) throw Error('INVALID_SPEECH_VOICE')
      return { voiceId: existing.voice_id }
    }
    if (voices.length >= 64) throw new Error('SPEECH_VOICE_LIMIT')
  }
  const { artifactID } = await uploadReference(host, project_id, { bytes: data, mime: 'audio/wav', sha256 }, verifySelection)
  verifySelection()
  if (kind === 'emotion') {
    const existing = files.find(f => typeof f.path === 'string' &&
      /^speech\/emotions\/[a-f0-9-]+\.wav$/.test(f.path) && revisionArtifact(files, f.path) === artifactID)
    if (existing) return { emotionId: id(String(existing.path).slice('speech/emotions/'.length, -4)) }
  }
  const commit_id = host.uuid()
  const registered = record(await host.call('project.creation_space', {
    action: 'register_audio',
    audio: { kind, artifact_id: artifactID, expected_revision_id: scope.revision_id, commit_id, sha256,
      ...(kind === 'voice' ? { label, engine, model_manifest_sha256: model.model } : {}) }
  }))
  if (registered.state !== 'ready' || registered.project_id !== project_id) throw new Error('INVALID_SPEECH_SPACE')
  return kind === 'voice' ? { voiceId: 'v-' + commit_id } : { emotionId: commit_id }
}

function summary(row: Row, project: string) {
  if (row.project_id !== project) throw new Error('INVALID_SPEECH_SPACE')
  return { taskId: id(row.task_id), status: row.status, phase: row.phase, createdAt: row.created_at,
    title: typeof row.title === 'string' ? row.title : '' }
}

export async function runSpeechCreation(value: unknown, host: Host) {
  const input = record(value)
  const { action } = input
  if (action === 'pick' && host.pickedAudio) {
    fields(input, ['action'])
    const file = await host.pick()
    const bytes = new Uint8Array(await checkWav(file))
    let raw = ''
    for (let i = 0; i < bytes.length; i += 8192) raw += String.fromCharCode(...bytes.subarray(i, i + 8192))
    if (host.pickedAudio.size >= 2) throw Error('REFERENCE_LIMIT')
    const handle = host.uuid()
    host.pickedAudio.set(handle, file)
    return { handle, url: 'data:audio/wav;base64,' + btoa(raw) }
  }
  if (action === 'release' && host.pickedAudio) {
    fields(input, ['action', 'handle'])
    return host.pickedAudio.delete(id(input.handle))
  }
  if (action === 'import') return importAudio(input, host)
  if (action === 'historyAudio') {
    fields(input, ['action', 'taskId', 'version', 'artifact_id', 'sha256', 'size'])
    const name = selected(input.version, ['original', 'editing']) + '.wav'
    const size = input.size
    if (typeof size !== 'number' || !Number.isSafeInteger(size) || size < 44 || size > 16 * 1024 * 1024)
      throw Error('INVALID_SPEECH_AUDIO')
    return audio(host, '', id(input.taskId), { ...input, mime: 'audio/wav' }, { name, history: true, size })
  }
  const space = await host.space.lookup()
  if (action === 'catalog') {
    fields(input, ['action'])
    const options = await models(host)
    const voices = space.state === 'ready' ? (await openSpace(host, space.projectID, false)).voices : []
    return { engines: options.map(({ engine, ready, languages, limit, emotion }) => ({ engine, ready, languages, limit, emotion })),
      voices: voices.map(v => ({ id: v.voice_id, label: v.label, engine: v.engine })) }
  }
  if (space.state !== 'ready') {
    if (action === 'history') return { tasks: [], total: 0 }
    throw new Error('SPEECH_VOICE_REQUIRED')
  }
  const project_id = space.projectID
  const call = async (name: string, args: Row) => record(await host.call('speech.' + name, { project_id, ...args }, project_id))
  if (action === 'history') {
    fields(input, ['action'])
    const page = await call('list', { limit: 20, offset: 0 })
    return { tasks: rows(page.tasks).map(t => summary(t, project_id)), total: page.total }
  }
  if (action === 'preview') {
    fields(input, ['action', 'voiceId'])
    const { scope, voices } = await openSpace(host, project_id, false)
    const voice = voices.find(v => v.voice_id === input.voiceId)
    if (!voice || typeof voice.voice_id !== 'string') throw new Error('SPEECH_VOICE_REQUIRED')
    return audio(host, project_id, '', record(voice.reference), { revision_id: scope.revision_id, voice_id: voice.voice_id })
  }
  if (action === 'result') {
    fields(input, ['action', 'taskId', 'version'])
    const task_id = id(input.taskId)
    const output = await call('result', { task_id })
    const name = selected(input.version, ['original', 'editing']) + '.wav'
    const entry = rows(output.outputs).find(o => o.name === name)
    if (summary(output, project_id).taskId !== task_id || output.status !== 'succeeded' || !entry)
      throw new Error('INVALID_SPEECH_AUDIO')
    return audio(host, project_id, task_id, entry, { name })
  }

if (action === 'status' && input.taskId) {
    fields(input, ['action', 'taskId'])
    const task_id = id(input.taskId)
    const result = summary(await call('status', { task_id }), project_id)
    if (task_id !== result.taskId) throw new Error('INVALID_SPEECH_ID')
    return result
  }
  const c = host.context
  const key = ['vf.speech', c.stationId, c.organizationId, c.userId, c.installationId, project_id].join(':')
  if (action === 'status') {
    fields(input, ['action'])
    const intent = host.storage.getItem(key)
    if (!intent) return null
    let result
    try {
      result = summary(await call('status', { idempotency_key: 'speech:' + id(intent) }), project_id)
    } catch (error) {
      // A confirmed miss allows a new explicit submission; never retry a write.
      if (!(error instanceof Error && /\btask_not_found\b/i.test(error.message))) throw error
      result = null
    }
    if (host.storage.getItem(key) === intent) host.storage.removeItem(key)
    return result
  }
  if (action !== 'submit' && action !== 'quote') throw new Error('INVALID_CREATION_ACTION')
  fields(input, ['action', 'voiceId', 'engine', 'language', 'text', 'emotionText', 'emotionId', 'alpha', ...(action === 'submit' ? ['expectedRevision'] : [])])
  const engine = engineId(input.engine)
  const model = (await models(host)).find(m => m.engine === engine)
  if (!model) throw new Error('INVALID_SPEECH_MODEL')
  const language = selected(input.language, model.languages)
  const text = typeof input.text === 'string' ? input.text.trim() : ''
  const note = typeof input.emotionText === 'string' ? input.emotionText.trim() : ''
  if (!text || Array.from(text).length > model.limit || Array.from(note).length > 200 || (note && input.emotionId))
    throw new Error('INVALID_SPEECH_SCRIPT')
  const { scope, voices, files } = await openSpace(host, project_id, true)
  const voice = voices.find(v => v.voice_id === input.voiceId && v.engine === engine && v.model_manifest_sha256 === model.model)
  if (!voice) throw new Error('SPEECH_VOICE_REQUIRED')
  const voice_profile = revisionArtifact(files, voice.path)
  if (voice.voice_profile !== voice_profile) throw Error('INVALID_SPEECH_VOICE')
  const args: Row = { revision_id: scope.revision_id, voice_profile, engine, text, language }
  if (note) args.emotion_text = note
  if (input.emotionId) {
    const path = 'speech/emotions/' + id(input.emotionId) + '.wav'
    const alpha = input.alpha
    if (!model.emotion || typeof alpha !== 'number' || !(alpha > 0 && alpha <= 1))
      throw new Error('INVALID_SPEECH_EMOTION')
    args.emotion_reference = { artifact_id: revisionArtifact(files, path), alpha }
  }
  if (host.storage.getItem(key)) throw new Error('CHECK_PREVIOUS_SUBMISSION')
  if (action === 'quote') {
    const reply = await host.call('speech.budget', {
      tool: 'speech.create',
      arguments: { project_id, ...args, utterance_id: 'studio-preview' }
    }, project_id)
    const normalized = text.split(/\r\n?|\n/u).map(line => line.trim().replace(/\s+/gu, ' ')).filter(Boolean)
    const quote = creationBudget(reply, 'speech.create', {
      count: 1, engine, language, candidates: 1, voice_source: 'voice_profile',
      characters: Array.from(normalized.join('\n')).length, segments: normalized.length
    }, [engine])
    return { ...quote, revision: scope.revision_id }
  }
  if (input.expectedRevision !== undefined && input.expectedRevision !== scope.revision_id)
    throw Error('SPEECH_REVISION_CHANGED')
  const intent = host.uuid()
  host.storage.setItem(key, intent)
  try {
    const receipt = summary(await call('create', {
      ...args, idempotency_key: 'speech:' + intent, utterance_id: 'studio-' + intent
    }), project_id)
    if (host.storage.getItem(key) === intent) host.storage.removeItem(key)
    return receipt
  } catch (error) {
    const status = (error as { status?: number })?.status
    if (status && [400, 403, 422].includes(status) && host.storage.getItem(key) === intent) host.storage.removeItem(key)
    throw error
  }
}
