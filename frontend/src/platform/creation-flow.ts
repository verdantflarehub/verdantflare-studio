import type { CreationCandidate } from './creation-catalog'
import type { creationSpaceClient } from './creation-space'
import { digest, readReference, uploadReference } from './creation-reference.ts'
import { creationInput, fields, record, supported, verifiedOutput, type Medium, type Row } from './creation-request.ts'
import { receipt, resultSummary, validTask } from './creation-receipt.ts'

type Context = { stationId: string; organizationId: string; userId: string; installationId: string; appId: string }
interface Dependencies {
  context: Context
  storage: Pick<Storage, 'getItem' | 'setItem'>
  lock: <T>(name: string, operation: () => Promise<T>) => Promise<T>
  catalog: (medium: Medium) => Promise<CreationCandidate[]>
  space: ReturnType<typeof creationSpaceClient>
  call: (name: string, args: Row, project: string) => Promise<unknown>
  pick: () => Promise<File>
  uuid: () => string
}

type Locator = { intentId: string; key: string; taskId?: string }
const uuid = /^[a-f0-9]{8}-[a-f0-9]{4}-[47][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/

// A locator is not permission. Every operation resolves the live project, then
// checks that the authenticated ledger still maps its key to the same task.
function journal(deps: Dependencies, medium: Medium, scope: string, project: string) {
  const name = scope + ':' + project
  function read(): Locator[] {
    const rows = JSON.parse(deps.storage.getItem(name) ?? '[]')
    if (!Array.isArray(rows) || rows.some(r => !r || typeof r.intentId !== 'string' || !uuid.test(r.intentId) ||
      typeof r.key !== 'string' || !uuid.test(r.key.slice(0, 36)) || !/^:[0-9a-f]{64}$/.test(r.key.slice(36)) ||
      (r.taskId !== undefined && !validTask(medium, r.taskId))) ||
      new Set(rows.map(r => r.intentId)).size !== rows.length ||
      new Set(rows.map(r => r.key)).size !== rows.length) throw new Error('INVALID_CREATION_JOURNAL')
    return rows
  }

  function save(entry: Locator) {
    const rows = read()
    const previous = rows.find(r => r.intentId === entry.intentId)
    if (previous && (previous.key !== entry.key || (previous.taskId && previous.taskId !== entry.taskId))) {
      throw new Error('CREATION_RECEIPT_CHANGED')
    }
    const body = JSON.stringify([entry, ...rows.filter(r => r.intentId !== entry.intentId)])
    deps.storage.setItem(name, body)
    if (deps.storage.getItem(name) !== body) throw new Error('RECOVERY_STORAGE_UNAVAILABLE')
  }
  return { read, save }
}

export async function runCreation(medium: Medium, value: unknown, deps: Dependencies) {
  const { context, space, call } = deps
  const parts = [context.stationId, context.organizationId, context.userId, context.appId, context.installationId]
  if (context.appId !== medium + '-mcp' || parts.some(part => !part)) throw new Error('CAPABILITY_DENIED')
  const scope = 'vf.creation.v1:' + JSON.stringify(parts)
  const input = record(value)
  const action = input.action
  if (action === 'catalog') {
    fields(input, ['action'])
    return (await deps.catalog(medium)).map(c => supported(medium, c) ? c :
      { ...c, acceptsUpload: false, personalBlockers: [
        c.readiness === 'catalog_only' ? '仅目录 · 暂不可提交' : c.personalBlockers.includes('渠道未确认启用')
          ? '渠道尚未确认启用' : '个人空间尚未开放此渠道'
      ] })
  }
  if (action === 'references' && medium === 'video') {
    fields(input, ['action'])
    const spaceNow = await space.lookup()
    if (spaceNow.state !== 'ready') return []
    const project = spaceNow.projectID
    const records = record(await call('image.list', {
      project_id: project, engine: 'moss-image', status: 'completed', offset: 0, limit: 6
    }, project))
    if (records.isError || records.error || !Array.isArray(records.tasks) || records.tasks.length > 6) {
      throw new Error('INVALID_REFERENCE_LIST')
    }
    const choices = []
    for (const item of records.tasks) {
      const task = record(item)
      if (task.project_id !== project || task.engine !== 'moss-image' || task.status !== 'completed' ||
          !validTask('image', task.task_id)) throw new Error('REFERENCE_MISMATCH')
      const source = record(await call('image.result', { task_id: task.task_id }, project))
      const { outputs } = resultSummary('image', source, project, task.task_id)
      if (outputs.length === 1) choices.push({ taskId: task.task_id, sha256: outputs[0].sha256 })
    }
    return choices
  }
  if (action === 'history') {
    fields(input, ['action', 'offset', 'limit'])
    const page = await space.history(medium, input.offset as number | undefined, input.limit as number | undefined)
    if (page.state !== 'ready') return { state: page.state, tasks: [], total: 0, intents: [] }
    const intents = journal(deps, medium, scope, page.projectID).read()
      .map(({ intentId, taskId }) => ({ intentId, taskId: taskId ?? null }))
    return {
      state: 'ready', total: page.total, intents,
      tasks: page.tasks.map(row => receipt(medium, row, page.projectID))
    }
  }
  if (!['submit', 'recover', 'status', 'result', 'cancel'].includes(String(action)) ||
      typeof action !== 'string') throw new Error('INVALID_CREATION_ACTION')
  const intentId = input.intentId
  if (typeof intentId !== 'string' || !uuid.test(intentId)) throw new Error('INVALID_CREATION_INTENT')
  if (action !== 'submit') fields(input, ['action', 'intentId'])
  // Open the trusted picker synchronously while the click is still active.
  const file = action === 'submit' && input.reference && record(input.reference).source === 'upload'
    ? await readReference(await deps.pick()) : undefined
  return deps.lock(scope, async () => {
    const initial = await space.lookup()
    const known = initial.state === 'ready'
      ? journal(deps, medium, scope, initial.projectID).read().find(r => r.intentId === intentId) : undefined
    if (known && initial.state === 'ready') {
      if (action === 'submit') throw new Error('INTENT_ALREADY_SUBMITTED')
      const project = initial.projectID
      const row = record(await call(medium + '.status', { project_id: project, idempotency_key: known.key }, project))
      if (row.project_id !== project || row.idempotency_key !== known.key ||
          (medium === 'video' && row.video_task_id !== row.task_id)) throw new Error('RECOVERY_MISMATCH')
      const current = receipt(medium, row, project, known.taskId)
      const taskId = current.taskId
      if (!known.taskId) journal(deps, medium, scope, project).save({ intentId, key: known.key, taskId })
      if (action === 'recover') return current
      const detail = record(await call(medium + '.' + action, { task_id: taskId }, project))
      if (action === 'result') return resultSummary(medium, detail, project, taskId)
      return receipt(medium, detail, project, taskId)
    }
    if (action !== 'submit') throw new Error('NO_CREATION_RECEIPT')
    const request = creationInput(medium, input, await deps.catalog(medium))
    const project = await space.beginWrite()
    if (initial.state === 'ready' && project !== initial.projectID) throw new Error('CREATION_SPACE_CHANGED')
    const ledger = journal(deps, medium, scope, project)
    if (ledger.read().some(r => r.intentId === intentId)) throw new Error('INTENT_ALREADY_SUBMITTED')
    let reference
    if (request.upload && file) {
      reference = await uploadReference(medium, call, project, file)
    } else if (request.moss) {
      reference = await space.importMossReference({
        ...request.moss, projectID: project, importKey: 'vf-moss-' + request.moss.taskID + '-' + request.moss.sha256
      })
    }
    const args: Row = { ...request.args, project_id: project }
    let output
    if (medium === 'video') {
      if (!reference) throw new Error('REFERENCE_REQUIRED')
      args.references = { images: [{ artifact_id: reference.artifactID, purpose: '画面参考' }] }
      output = verifiedOutput(await call('video.preflight', args, project), args, reference.artifactID)
    } else if (reference) {
      args.reference_artifact_ids = [reference.artifactID]
    }
    const payload = new TextEncoder().encode(JSON.stringify([args, reference?.sha256])).buffer
    const key = deps.uuid() + ':' + await digest(payload)
    const confirmed = await space.lookup()
    if (confirmed.state !== 'ready' || confirmed.projectID !== project) throw new Error('CREATION_SPACE_CHANGED')
    // Persist before dispatch. There is deliberately no retry on timeout or a malformed receipt.
    ledger.save({ intentId, key })
    try {
      const row = record(await call(medium + '.create', { ...args, idempotency_key: key }, project))
      if ((row.request_id !== undefined && row.request_id !== key) ||
          (row.idempotency_key !== undefined && row.idempotency_key !== key)) throw new Error('CREATION_RECEIPT_CHANGED')
      const task = receipt(medium, row, project)
      ledger.save({ intentId, key, taskId: task.taskId })
      return { ...task, intentId, ...(output ? { preflight: output } : {}) }
    } catch {
      throw new Error('CREATION_RECEIPT_UNKNOWN')
    }
  })
}
