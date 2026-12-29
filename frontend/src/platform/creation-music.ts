import { creationBudget } from './creation-budget.ts'
import type { creationSpaceClient } from './creation-space'
import { fields, record, type Row } from './creation-request.ts'

type Host = {
  space: ReturnType<typeof creationSpaceClient>
  list: () => Promise<unknown[]>
  call: (tool: string, args: Row, project?: string) => Promise<unknown>
  storage: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>
  scope: string
  beforeRelease?: (request: string, busy: boolean) => void
  uuid: () => string
  lock: <T>(name: string, op: () => Promise<T>) => Promise<T>
}

async function catalog(host: Host) {
  const tools = (await host.list()).map(record)
  function properties(name: string) {
    const matches = tools.filter(t => t.name === name)
    if (matches.length !== 1) throw Error('SONG_UNAVAILABLE')
    return record(record(matches[0].inputSchema).properties)
  }
  const generate = properties('music.generate')
  const status = properties('music.status')
  if (!generate.request_id || !status.creation_spec || !status.request_id || !status.project_id ||
      !properties('music.result').task_id || !properties('music.list').project_id) throw Error('SONG_UNAVAILABLE')
  const spec = record(await host.call('music.status', { creation_spec: true }))
  if (spec.engine !== 'music3' || spec.operation !== 'music.generate' || spec.channel !== 'local' ||
      spec.recovery !== 'request_id') throw Error('SONG_UNAVAILABLE')
  function bounds(field: string, lo: number, hi: number) {
    const runtime = record(record(spec.bounds)[field])
    const schema = record(generate[field])
    const min = Math.max(lo, Number(runtime.minimum), Number(schema.minimum ?? lo))
    const max = Math.min(hi, Number(runtime.maximum), Number(schema.maximum ?? hi))
    if (!Number.isSafeInteger(min) || !Number.isSafeInteger(max) || min > max) throw Error('SONG_UNAVAILABLE')
    return { min, max }
  }
  function limit(field: string) {
    const length = Math.min(Number(record(spec.text_limits)[field]), Number(record(generate[field]).maxLength ?? 16000))
    if (!Number.isSafeInteger(length) || length < 1) throw Error('SONG_UNAVAILABLE')
    return length
  }
  return { accepting: spec.accepting === true, lyrics: limit('lyrics'), style: limit('instructions'),
    candidate: bounds('candidate_number', 1, 99), seconds: bounds('max_duration_seconds', 15, 200),
    seed: bounds('seed', 0, 2147483647) }
}

const taskPattern = /^task_[0-9a-f]{12}$/
function task(row: Row, project: string) {
  if (row.project_id !== project || row.operation !== 'music.generate' || typeof row.task_id !== 'string' ||
      !taskPattern.test(row.task_id) || row.status !== 'completed') throw Error('SONG_MISMATCH')
  return { taskId: row.task_id, title: typeof row.title === 'string' ? row.title.slice(0,80) : '未命名歌曲',
    duration: Number(row.duration_seconds) || 0 }
}

export async function runMusicCreation(value: unknown, host: Host) {
  const input = record(value)
  const { action } = input
  if (action === 'catalog') {
    fields(input, ['action'])
    return catalog(host)
  }
  if (action === 'history' || action === 'result') {
    fields(input, action === 'history' ? ['action'] : ['action', 'taskId'])
    const space = await host.space.lookup()
    if (space.state !== 'ready') {
      if (action === 'history') return { tasks: [] }
      throw Error('SONG_MISMATCH')
    }
    const id = space.projectID
    if (action === 'history') {
      const list = record(await host.call('music.list', { project_id: id, operation: 'music.generate', limit: 12, offset: 0 }, id))
      if (!Array.isArray(list.tasks) || list.tasks.length > 12) throw Error('SONG_MISMATCH')
      return { tasks: list.tasks.map(record).filter(row => row.status !== 'archiving' &&
        row.delivery_status !== 'unavailable').map(row => task(row, id)) }
    }
    if (typeof input.taskId !== 'string' || !taskPattern.test(input.taskId)) throw Error('SONG_MISMATCH')
    const result = record(await host.call('music.result', { task_id: input.taskId }, id))
    const original = task(result, id)
    const file = record(Array.isArray(result.artifacts) && result.artifacts.length === 1 && result.artifacts[0])
    if (original.taskId !== input.taskId || typeof file.artifact_id !== 'string' ||
        !/^vfa1_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(file.artifact_id) || !Number.isSafeInteger(file.size) || Number(file.size) < 44 ||
        Number(file.size) > 128 * 1024 * 1024 || file.media_type !== 'audio/wav' ||
        typeof file.sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(file.sha256)) throw Error('SONG_MISMATCH')
    return { ...original, projectId: id, artifact: file.artifact_id, size: file.size, sha256: file.sha256 }
  }
  if (action === 'prepareSpace') {
    fields(input, ['action'])
    return host.lock(host.scope, async () => {
      await host.space.beginWrite()
      return { status: 'ready' }
    })
  }
  const quote = action === 'quote'
  if (!quote && action !== 'submit' && action !== 'status') throw Error('INVALID_CREATION_ACTION')
  const write = action === 'submit'
  fields(input, write || quote ? ['action','lyrics','style','seconds','candidate','seed', ...(write ? ['projectId'] : [])] : ['action'])
  return host.lock(host.scope, async () => {
    let args: Row = {}
    if (write || quote) {
      const spec = await catalog(host)
      const within = (n: unknown, b: { min: number; max: number }) =>
        typeof n === 'number' && Number.isSafeInteger(n) && n >= b.min && n <= b.max
      if (!spec.accepting || typeof input.lyrics !== 'string' || !input.lyrics.trim() || Array.from(input.lyrics).length > Math.min(5000, spec.lyrics) ||
          typeof input.style !== 'string' || !input.style.trim() || input.style.length > spec.style ||
          !within(input.seconds, spec.seconds) || !within(input.candidate, spec.candidate) ||
          (input.seed !== undefined && !within(input.seed, spec.seed))) throw Error('INVALID_SONG')
      args = { lyrics: input.lyrics, instructions: input.style, candidate_number: input.candidate,
        max_duration_seconds: input.seconds, ...(input.seed === undefined ? {} : { seed: input.seed }) }
    }
    if (quote) {
      const space = await host.space.lookup()
      if (space.state === 'absent') return { status: 'needsSpace' }
      if (space.state !== 'ready') throw Error('SONG_UNAVAILABLE')
      const projectId = space.projectID
      if (host.storage.getItem(host.scope + ':' + projectId)) throw Error('SONG_PENDING')
      const response = await host.call('music.budget', {
        tool: 'music.generate', arguments: { ...args, project_id: projectId }
      }, projectId)
      return { status: 'quoted', projectId, ...creationBudget(response, 'music.generate',
        { count: 1, version_count: 1, max_duration_seconds: input.seconds }, ['music3']) }
    }
    // Older dashboards submit without a project. A reviewed draft must still belong to its original space.
    const space = write && !('projectId' in input)
      ? { state: 'ready', projectID: await host.space.beginWrite() } : await host.space.lookup()
    if (write && 'projectId' in input && (!('projectID' in space) || input.projectId !== space.projectID)) {
      throw Error('SONG_MISMATCH')
    }
    if (!('projectID' in space)) return { status: 'idle' }
    const id = space.projectID
    const key = host.scope + ':' + id
    const previous = host.storage.getItem(key)
    if (write && previous) throw Error('SONG_PENDING')
    if (!write && !previous) return { status: 'idle' }
    const request = previous || host.uuid()
    if (!/^[a-f0-9]{8}-[a-f0-9]{4}-[47][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/.test(request)) throw Error('SONG_MISMATCH')
    if (write) {
      host.storage.setItem(key, request)
      if (host.storage.getItem(key) !== request) throw Error('RECOVERY_STORAGE_UNAVAILABLE')
    }
    const res = record(await host.call(write ? 'music.generate' : 'music.status',
      { ...args, project_id: id, request_id: request }, id))
    if (res.project_id !== id || res.request_id !== request || res.operation !== 'music.generate' ||
        !['running', 'archiving', 'completed', 'failed', 'unknown', 'busy'].includes(String(res.status))) throw Error('SONG_UNCONFIRMED')
    const taskId = res.status === 'completed' ? task(res, id).taskId : undefined
    if ((taskId || res.status === 'failed' || res.status === 'busy') && host.storage.getItem(key) === request) {
      host.beforeRelease?.(request, res.status === 'busy')
      host.storage.removeItem(key)
    }
    return { status: res.status === 'archiving' ? 'running' : res.status, taskId }
  })
}
