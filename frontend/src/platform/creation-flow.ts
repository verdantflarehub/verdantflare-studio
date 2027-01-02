import { creationBudget } from './creation-budget.ts'
import type { CreationCandidate } from './creation-catalog'
import type { creationSpaceClient } from './creation-space'
import { type ReferenceWriter, digest, readReference, uploadReference, referencePreview } from './creation-reference.ts'
import { creationInput, fields, record, verifiedChannel, verifiedOutput, type ImageReference, type Medium, type Row } from './creation-request.ts'
import { fixedID, mossOutput, projectResult, receipt, resultSummary, validTask } from './creation-receipt.ts'

type Context = { stationId: string; organizationId: string; userId: string; installationId: string; appId: string }
interface Dependencies {
  project?: { id:string; object:string; referenceVersion?:string; rangeImages?:string[]; guideVersion?:string; maskVersion?:string }
  writeReference?: ReferenceWriter
  context: Context
  storage: Pick<Storage, 'getItem' | 'setItem'>
  lock: <T>(name: string, operation: () => Promise<T>) => Promise<T>
  catalog: (medium: Medium) => Promise<CreationCandidate[]>
  space: ReturnType<typeof creationSpaceClient>
  call: (name: string, args: Row, project: string) => Promise<unknown>
  pick: () => Promise<File>
  pickedImages?: Map<string, File>
  pickImages?: () => Promise<readonly File[]>
  verifyPicker?: () => Promise<void>
  imageThumbnail?: (id: string, project: string, sha: string, task: string) => Promise<string>
  videoFile?: (id: string, project: string, task: string, sha: string, index: number) => Promise<File>
  imageOriginal?: (project: string, task: string, id: string, sha: string, index: number) => Promise<Blob>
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
  function rejected(intentId: string, key: string) {
    const retained = read().filter(r => r.intentId !== intentId || r.key !== key || r.taskId)
    deps.storage.setItem(name, JSON.stringify(retained))
  }
  return { read, save, rejected }
}

// Keep provider errors out of the dashboard. Only this pre-admission
// response proves that the image service did not create a task.
export class ChannelNotAdmitted extends Error {}
export function stoppedChannel(value: unknown) {
  if (!value || typeof value !== 'object') return false
  const row = value as Row
  return row.status === 'failed' && !row.task_id && row.error_code === 'APP_STOPPED' && row.code === 'channel_unavailable'
}

async function readImage(call: Dependencies['call'], project: string, id: unknown) {
  if (!validTask('image', id)) throw Error('INVALID_TASK')
  const row = record(await call('image.result', { task_id:id }, project))
  return resultSummary('image', row, project, id)
}

// Files obtained from a task are preview-only. They must never go through user_import.
const historyFiles = new WeakMap<File, { project: string; task: string; index: number; artifactId: string; sha256: string }>()

async function videoImages(call: Dependencies['call'], project: string, id: unknown) {
  if (!validTask('video', id)) throw Error('INVALID_TASK')
  const task = record(await call('video.status', {task_id:id}, project))
  if (task.task_id !== id || task.video_task_id !== id || task.project_id !== project || task.isError || task.error) {
    throw Error('REFERENCE_MISMATCH')
  }
  if (task.reference_mapping === undefined) return []
  if (!Array.isArray(task.reference_mapping) || task.reference_mapping.length > 9) throw Error('REFERENCE_MISMATCH')
  return task.reference_mapping.map(entry => {
    const r = record(entry)
    if (r.role !== 'images' || typeof r.artifact_id !== 'string' || !fixedID.test(r.artifact_id) ||
        typeof r.sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(r.sha256)) throw Error('REFERENCE_MISMATCH')
    return { artifactId:r.artifact_id, sha256:r.sha256 }
  })
}

// Never make a quote the cause of an upload. Reuse only the same File in the
// same authenticated project. Dropping the selection releases its cached pin.
type ReferencePin = Awaited<ReturnType<typeof uploadReference>>
const preparedFiles = new WeakMap<Map<string, File>, WeakMap<File, { scope: string; pin: ReferencePin }>>()
const preparedMoss = new WeakMap<Map<string, File>, { key: string; pin: ReferencePin }>()
class PreparationRequired extends Error {
  constructor() { super('REFERENCE_PREPARATION_REQUIRED') }
}

async function filePin(deps: Dependencies, scope: string, project: string, file: File,
    readOnly: boolean, verify: () => void) {
  verify()
  const store = deps.pickedImages
  if (!store) throw Error('REFERENCE_EXPIRED')
  const pins = preparedFiles.get(store) ?? new WeakMap<File, { scope: string; pin: ReferencePin }>()
  const cached = pins.get(file)
  if (readOnly && cached?.scope === scope) return cached.pin
  if (readOnly) throw new PreparationRequired()
  const pin = await uploadReference(deps, project, await readReference(file), verify)
  verify()
  pins.set(file, { scope, pin })
  preparedFiles.set(store, pins)
  return pin
}

async function mediaQuote(medium: Medium, tool: string, args: Row, deps: Dependencies, project: string) {
  const image = medium === 'image'
  const route = String(image ? args.engine : args.route)
  if (image && route === 'codex') {
    return { lines: ['ChatGPT 出图免询价'], uncertain: false }
  }
  const expected: Row = image
    ? { engine: route, action: tool === 'image.create' ? 'generate' : tool.slice(6),
        reference_count: Array.isArray(args.reference_artifact_ids) ? args.reference_artifact_ids.length : 0 }
    : { route, duration_seconds: args.duration_seconds, mode: args.mode,
        reference_count: Array.isArray(record(args.references).images) ? (record(args.references).images as unknown[]).length : 0 }
  for (const k of ['model', 'aspect_ratio', 'resolution', 'quality_profile', 'speed']) {
    if (args[k] !== undefined) expected[k] = args[k]
  }
  const source = route === 'gemini' ? 'google' : route === 'moss-image' ? 'image-moss' : route
  expected.count = 1
  const response = await deps.call(medium + '.budget', { tool, arguments: args }, project)
  return creationBudget(response, tool, expected,
    route.startsWith('h3-') ? [source, 'video-engine-cluster'] : [source])
}

// Authorize history before writing any local file. Preserve selection order even
// when an edit base and its references come from different sources.
async function prepareImages(deps: Dependencies, project: string, sources: ImageReference[], scope: string, readOnly: boolean) {
  const ids: string[] = []
  const selected = new Map<string, File>()
  const local: { index: number; file: File }[] = []
  const history: (() => Promise<void>)[] = []
  const hashes = new Set<string>()
  function unique(sha: string) {
    if (hashes.has(sha)) throw Error('REFERENCE_MISMATCH')
    hashes.add(sha)
  }
  function verifySelection() {
    for (const [handle, file] of selected) {
      if (deps.pickedImages?.get(handle) !== file) throw Error('REFERENCE_EXPIRED')
    }
  }
  for (const [index, source] of sources.entries()) {
    if (source.source === 'picked') {
      const file = deps.pickedImages?.get(source.handle)
      if (!file) throw Error('REFERENCE_EXPIRED')
      selected.set(source.handle, file)
      const prior = historyFiles.get(file)
      if (!prior) {
        local.push({index, file})
        continue
      }
      if (prior.project !== project) throw Error('CREATION_SPACE_CHANGED')
      ids[index] = prior.artifactId
      unique(prior.sha256)
      history.push(async () => {
        const current = (await videoImages(deps.call, project, prior.task))[prior.index]
        if (current?.artifactId !== prior.artifactId || current.sha256 !== prior.sha256) throw Error('REFERENCE_MISMATCH')
      })
    } else {
      unique(source.sha256)
      history.push(async () => {
        const group = await readImage(deps.call, project, source.taskId)
        const current = group.outputs.find(o => 'index' in o && o.index === source.index && o.sha256 === source.sha256)
        if (!current || !fixedID.test(current.artifactId) || (ids[index] && ids[index] !== current.artifactId)) {
          throw Error('REFERENCE_MISMATCH')
        }
        ids[index] = current.artifactId
      })
    }
  }
  for (const check of history) await check()
  for (const {index, file} of local) {
    const pin = await filePin(deps, scope, project, file, readOnly, verifySelection)
    unique(pin.sha256)
    ids[index] = pin.artifactID
  }
  if (local.length) {
    for (const check of history) await check()
  }
  return {ids, verifySelection}
}

function checkCapacity(store: Map<string, File>, files: readonly File[]) {
  const bytes = [...store.values(), ...files].reduce((total, file) => total + file.size, 0)
  if (store.size + files.length > 12 || bytes > 160 * 1024 * 1024) throw Error('REFERENCE_LIMIT')
}

export async function runCreation(medium: Medium, value: unknown, deps: Dependencies) {
  const { context, space, call } = deps
  const parts = [context.stationId, context.organizationId, context.userId, context.appId, context.installationId]
  if ((deps.project ? context.appId!=='project'||!uuid.test(deps.project.id) : context.appId !== medium + '-mcp') || parts.some(part => !part)) throw new Error('CAPABILITY_DENIED')
  if(deps.project) parts.push(medium,deps.project.object)
  const scope = 'vf.creation.v1:' + JSON.stringify(parts)
  const input = record(value)
  const action = input.action
  if (action === 'catalog') {
    fields(input, ['action'])
    return deps.catalog(medium)
  }
  if (medium === 'image' && (action === 'imageOriginal' || action === 'imageTaskOriginal')) {
    fields(input, ['action','taskId','artifactId','index','sha256'])
    const {taskId, artifactId, sha256, index} = input
    if (deps.project || !deps.imageOriginal || !validTask('image',taskId) ||
        typeof artifactId !== 'string' || !fixedID.test(artifactId) ||
        typeof sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(sha256) ||
        typeof index !== 'number' || !Number.isSafeInteger(index) || index < 0) throw Error('INVALID_REFERENCE')
    // The detail route derives the original project from the authorized task on the server.
    let project = ''
    if (action === 'imageOriginal') {
      const state = await space.lookup()
      if (state.state !== 'ready') throw Error('REFERENCE_UNAVAILABLE')
      project = state.projectID
    }
    const file = await deps.imageOriginal(project, taskId, artifactId, sha256, index)
    if (!['image/png','image/jpeg','image/webp'].includes(file.type) || !file.size || file.size > 20*1024*1024 ||
        await digest(await file.arrayBuffer()) !== sha256) throw Error('REFERENCE_MISMATCH')
    return file
  }
  if (medium === 'image' && action === 'imageResult') {
    fields(input, ['action','taskId'])
    const state = await space.lookup()
    if (state.state !== 'ready') throw Error('REFERENCE_UNAVAILABLE')
    return readImage(call, state.projectID, input.taskId)
  }
  if (medium === 'image' && action === 'videoReferences') {
    fields(input, ['action','offset'])
    const page = await space.history('video', input.offset as number, 6)
    if (page.state !== 'ready') return {items:[], total:0}
    const rows = await Promise.allSettled(page.tasks.map(async t => {
      const ids = await videoImages(call, page.projectID, t.task_id)
      return ids.map((_,index) => ({taskId:t.task_id, index}))
    }))
    return {items:rows.flatMap(r => r.status === 'fulfilled' ? r.value : []), total:page.total,
      unavailable:rows.some(r => r.status === 'rejected')}
  }
  if (action === 'release' && deps.pickedImages) {
    fields(input, ['action','handle'])
    if (typeof input.handle !== 'string') throw Error('INVALID_HANDLE')
    return deps.pickedImages.delete(input.handle)
  }
  if (action === 'pick' && deps.pickedImages) {
    const store = deps.pickedImages
    let files: readonly File[]
    if (input.taskId === undefined) {
      fields(input, ['action', 'multiple'])
      if (input.multiple !== undefined && typeof input.multiple !== 'boolean') throw Error('INVALID_CREATION_FIELD')
      if (input.multiple) {
        if (!deps.pickImages) throw Error('INVALID_REFERENCE')
        files = await deps.pickImages()
      } else {
        files = [await deps.pick()]
      }
    } else {
      if (medium !== 'image') throw Error('INVALID_REFERENCE')
      fields(input,['action','taskId','index'])
      const state = await space.lookup()
      if (state.state !== 'ready' || !deps.videoFile || !Number.isSafeInteger(input.index) ||
          !validTask('video', input.taskId)) throw Error('INVALID_REFERENCE')
      const project = state.projectID, task = input.taskId, index = Number(input.index)
      const ref = (await videoImages(call, project, task))[index]
      if (!ref) throw Error('REFERENCE_MISMATCH')
      const file = await deps.videoFile(ref.artifactId, project, task, ref.sha256, index)
      historyFiles.set(file, {project, task, index, ...ref})
      files = [file]
    }
    if (!files.length) throw Error('REQUEST_CANCELLED')
    checkCapacity(store, files)
    // Decode sequentially, then publish the entire selection in one turn.
    const previews = []
    for (const file of files) {
      const preview = await referencePreview(file)
      const prior = historyFiles.get(file)
      if (prior && prior.sha256 !== preview.sha256) throw Error('REFERENCE_MISMATCH')
      previews.push(preview)
    }
    await deps.verifyPicker?.()
    checkCapacity(store, files)
    const results = previews.map(preview => ({ handle: deps.uuid(), ...preview }))
    const ids = new Set(results.map(result => result.handle))
    if (ids.size !== files.length || results.some(result => store.has(result.handle))) throw Error('INVALID_HANDLE')
    results.forEach(({ handle }, i) => store.set(handle, files[i]))
    if (input.multiple) return results
    const {handle, thumbnail} = results[0]
    return {handle, thumbnail}
  }
  if (action === 'references' && medium === 'video') {
    fields(input, ['action', 'previewTaskId'])
    if (input.previewTaskId !== undefined && !validTask('image', input.previewTaskId)) throw Error('INVALID_REFERENCE')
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
      if (input.previewTaskId !== undefined && input.previewTaskId !== task.task_id) continue
      const source = record(await call('image.result', { task_id: task.task_id }, project))
      const { artifactId, sha256 } = mossOutput(source, project, task.task_id)
      const choice = { taskId: task.task_id, sha256 }
      if (task.task_id === input.previewTaskId && deps.imageThumbnail) {
        choices.push({ ...choice, thumbnail: await deps.imageThumbnail(artifactId, project, sha256, task.task_id) })
      } else choices.push(choice)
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
  const quote = action === 'quote'
  const prepare = action === 'prepareReferences'
  const draftAction = quote || prepare || action === 'submit'
  if (!['quote', 'prepareReferences', 'submit', 'recover', 'status', 'result', 'cancel'].includes(String(action)) ||
      typeof action !== 'string') throw new Error('INVALID_CREATION_ACTION')
  const intentId = input.intentId
  if (typeof intentId !== 'string' || !uuid.test(intentId)) throw new Error('INVALID_CREATION_INTENT')
  if (!draftAction) fields(input, ['action', 'intentId'])
  // Open the trusted picker synchronously while the click is still active.
  const file = action === 'submit' && input.reference && record(input.reference).source === 'upload'
    ? await readReference(await deps.pick()) : undefined
  return deps.lock(scope, async () => {
    const initial = await space.lookup()
    const known = initial.state === 'ready'
      ? journal(deps, medium, scope, initial.projectID).read().find(r => r.intentId === intentId) : undefined
    if (known && initial.state === 'ready') {
      if (draftAction) throw new Error('INTENT_ALREADY_SUBMITTED')
      const project = initial.projectID
      const row = record(await call(medium + '.status', { project_id: project, idempotency_key: known.key }, project))
      if (row.project_id !== project || row.idempotency_key !== known.key ||
          (medium === 'video' && row.video_task_id !== row.task_id)) throw new Error('RECOVERY_MISMATCH')
      const current = receipt(medium, row, project, known.taskId)
      const taskId = current.taskId
      if (!known.taskId) journal(deps, medium, scope, project).save({ intentId, key: known.key, taskId })
      if (action === 'recover') return current
      const detail = record(await call(medium + '.' + action, { task_id: taskId }, project))
      if (action === 'result') return deps.project
        ? projectResult(medium, detail, project, taskId)
        : resultSummary(medium, detail, project, taskId)
      return receipt(medium, detail, project, taskId)
    }
    // A confirmed refusal has no task to query. Only use the last local
    // refusal when the normal journal has no pending or accepted request.
    const refused = scope + ':' + deps.project?.id + ':not-sent'
    const notSent = { intentId, status: 'not_sent' }
    if (deps.project && action === 'status' && deps.storage.getItem(refused) === intentId) return notSent
    if (!draftAction) throw new Error('NO_CREATION_RECEIPT')
    const { expectedProject, ...draft } = input
    if (expectedProject !== undefined && (initial.state !== 'ready' || initial.projectID !== expectedProject))
      throw Error('CREATION_SPACE_CHANGED')
    const request = creationInput(medium, draft, await deps.catalog(medium), deps.project?.referenceVersion, deps.project?.guideVersion, deps.project?.maskVersion)
    if (quote && initial.state !== 'ready') return { status: 'needsSpace' }
    if (action !== 'submit' && request.upload) throw Error('PICK_REFERENCE_FIRST')
    if ((prepare || quote || expectedProject !== undefined) && initial.state === 'ready' &&
        journal(deps, medium, scope, initial.projectID).read().some(row => !row.taskId))
      throw Error('CHECK_PREVIOUS_SUBMISSION')
    let picked: File | undefined
    let verifyPicked: (() => void) | undefined
    if (request.picked) {
      const handle = request.picked
      const staged = deps.pickedImages?.get(handle)
      if (!staged) throw Error('INVALID_HANDLE')
      verifyPicked = () => {
        if (deps.pickedImages?.get(handle) !== staged) throw Error('REFERENCE_EXPIRED')
      }
      picked = staged
      verifyPicked()
    }
    const project = quote && initial.state === 'ready'
      ? initial.projectID : await space.beginWrite()
    const pinScope = JSON.stringify([scope, project])
    const pinnedOnly = quote || (action === 'submit' && expectedProject !== undefined)
    if (initial.state === 'ready' && project !== initial.projectID) throw new Error('CREATION_SPACE_CHANGED')
    const ledger = journal(deps, medium, scope, project)
    if (ledger.read().some(r => r.intentId === intentId)) throw new Error('INTENT_ALREADY_SUBMITTED')
    let reference
    if (deps.project?.referenceVersion) {
      if(project!==deps.project.id || !fixedID.test('vfa1_'+deps.project.referenceVersion)) throw Error('REFERENCE_MISMATCH')
      reference={artifactID:'vfa1_'+deps.project.referenceVersion,sha256:undefined}
    } else if (picked) {
      reference = await filePin(deps, pinScope, project, picked, pinnedOnly, verifyPicked!)
    } else if (request.upload && file) {
      reference = await uploadReference(deps, project, file)
    } else if (request.moss) {
      const store = deps.pickedImages
      const key = JSON.stringify([pinScope, request.moss.taskID, request.moss.sha256])
      const cached = store && preparedMoss.get(store)
      if (pinnedOnly && cached?.key === key) reference = cached.pin
      else {
        if (pinnedOnly) throw new PreparationRequired()
        reference = await space.importMossReference({ ...request.moss, projectID: project })
        if (store) preparedMoss.set(store, { key, pin: reference })
      }
    }
    const args: Row = { ...request.args, project_id: project }
    let output
    if (medium === 'video') {
      verifyPicked?.()
      if (!reference && args.mode !== 'text_to_video') throw new Error('REFERENCE_REQUIRED')
      const purpose = args.mode === 'image_to_video' ? 'first_frame' : '画面参考'
      const range = deps.project?.rangeImages
      if (range && (args.mode !== 'reference_to_video' || !request.channel || !range.length ||
          range[0] !== deps.project?.referenceVersion || range.some(v=>!fixedID.test('vfa1_'+v)))) throw Error('REFERENCE_MISMATCH')
      const ids = range?.map(v=>'vfa1_'+v) ?? (reference ? [reference.artifactID] : [])
      args.references = ids.length ? { images: ids.map(artifact_id=>({artifact_id,purpose})) } : {}
    } else if (reference) {
      if (deps.project?.maskVersion) {
        const mask = 'vfa1_' + deps.project.maskVersion
        if (!fixedID.test(mask)) throw Error('REFERENCE_MISMATCH')
        args.mask_artifact_id = mask
      }
      const ids = [reference.artifactID]
      if (deps.project?.guideVersion) {
        const guide = 'vfa1_' + deps.project.guideVersion
        if (!fixedID.test(guide)) throw Error('REFERENCE_MISMATCH')
        ids.push(guide)
      }
      if (request.editing) args.source_artifact_id = ids.shift()
      if (ids.length) args.reference_artifact_ids = ids
    }
    const images = request.images && await prepareImages(deps, project, request.images, pinScope, pinnedOnly)
    if (images) {
      const ids = images.ids
      if (request.editing) args.source_artifact_id = ids.shift()
      if (ids.length) args.reference_artifact_ids = ids
    }
    const tool = deps.project?.maskVersion ? 'image.inpaint' : request.editing ? 'image.edit' : medium + '.create'
    if (quote || prepare) {
      images?.verifySelection()
      verifyPicked?.()
      if (prepare) return { status: 'prepared', project }
      const result = await mediaQuote(medium, tool, args, deps, project)
      images?.verifySelection()
      verifyPicked?.()
      const current = await space.lookup()
      if (current.state !== 'ready' || current.projectID !== project) throw Error('CREATION_SPACE_CHANGED')
      return { status: 'quoted', project, ...result }
    }
    if (medium === 'video') {
      try {
        const check = await call('video.preflight', args, project)
        output = request.channel ? verifiedChannel(check, args) : verifiedOutput(check, args, reference!.artifactID)
      } catch (error) {
        // video.create has not been called at this point.
        if (deps.project) deps.storage.setItem(refused, intentId)
        throw error
      }
    }
    const payload = new TextEncoder().encode(JSON.stringify([args, reference?.sha256])).buffer
    const key = deps.uuid() + ':' + await digest(payload)
    const confirmed = await space.lookup()
    if (confirmed.state !== 'ready' || confirmed.projectID !== project) throw new Error('CREATION_SPACE_CHANGED')
    images?.verifySelection()
    verifyPicked?.()
    // Persist before dispatch. There is deliberately no retry on timeout or a malformed receipt.
    ledger.save({ intentId, key })
    try {
      const row = record(await call(tool, { ...args, idempotency_key: key }, project))
      if (medium === 'image' && stoppedChannel(row)) throw new ChannelNotAdmitted()
      if ((row.request_id !== undefined && row.request_id !== key) ||
          (row.idempotency_key !== undefined && row.idempotency_key !== key)) throw new Error('CREATION_RECEIPT_CHANGED')
      const task = receipt(medium, row, project)
      ledger.save({ intentId, key, taskId: task.taskId })
      return { ...task, intentId, ...(output ? { preflight: output } : {}) }
    } catch (error) {
      if (medium === 'image' && error instanceof ChannelNotAdmitted) {
        ledger.rejected(intentId, key)
        if (deps.project) {
          deps.storage.setItem(refused, intentId)
          return notSent
        }
        throw Error('CHANNEL_UNAVAILABLE')
      }
      throw new Error('CREATION_RECEIPT_UNKNOWN')
    }
  }).catch(error => {
    if (error instanceof PreparationRequired && quote) return { status: 'needsReferences' }
    throw error
  })
}
