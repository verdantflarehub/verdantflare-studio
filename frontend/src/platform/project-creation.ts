import type { AppContext, Json } from '../app-dashboard/types'
import { fields, record, type Row } from './creation-request.ts'
import { readCreationCatalog } from './creation-catalog.ts'
import { receipt, projectResult, validTask } from './creation-receipt.ts'
import { creationBudget } from './creation-budget.ts'
import { runCreation } from './creation-flow.ts'
import { runMusicCreation } from './creation-music.ts'

// Same order and labels as Project's workbench preview. Rebuild from the
// authorized revision so an embedded page cannot substitute a different brief.
const sections: Record<string, Record<string, string>> = {
  ai_short_drama: {
    scene: '剧本与场次',
    cast: '人物与造型',
    board: '分镜与动作',
    camera: '机位与运镜',
    lighting: '灯光',
    sound: '对白与声音',
    retake: '补拍要求',
  },
  creative_video: {
    brief: '创意要求',
    cast: '出镜人物',
    board: '关键分镜',
    camera: '机位与运镜',
    lighting: '灯光',
    sound: '音乐与节奏',
    retake: '补拍要求',
  },
  image: { subject: '主体与人物', composition: '构图与光线', style: '美术风格', region: '局部修改范围' },
  music: { structure: '段落与节奏', voice: '人声与演唱', mix: '混音要求' },
}
function currentPrompt(category: string, row: Row) {
  const prompt = record(row.prompt).value
  if (typeof prompt !== 'string' || !prompt.trim()) return denied()
  const parts = [prompt]
  for (const [key, label] of Object.entries(sections[category === 'video' ? 'creative_video' : category])) {
    if (!Object.hasOwn(row, key)) continue
    const text = record(row[key]).value
    if (typeof text !== 'string') return denied()
    if (text.trim()) parts.push(label + ' · ' + text)
  }
  return parts.join('\n')
}

interface Host {
  confirmShot?(message:string): boolean
  authorize(): Promise<void>
  list(): Promise<unknown[]>
  call(tool: string, args: Row, project?: string): Promise<unknown>
  uuid(): string
  storage: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>
  lock<T>(key: string, run: () => Promise<T>): Promise<T>
}
const id = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const denied = (): never => {
  throw Error('PROJECT_CREATION_DENIED')
}

// Project resolves the ordered images and all saved per-shot instructions.
// The Dashboard cannot supply its own list or drop a reference to fit a route.
function readRange(data:unknown, m:Row, object:string) {
  const { shot_keys:keys, images, prompt, seconds, versions, object:key }=record(data)
  const [,ep,scene,first,last]=object.split('/')
  const work=record(record(m.extensions)['studio.workbench'])
  const row=record(work[object])
  if (m.category!=='ai_short_drama' || key!==object || !Array.isArray(keys) || keys.length<2 ||
      keys[0]!==first || keys.at(-1)!==last || new Set(keys).size!==keys.length ||
      record(row.order).human!==true || record(row.order).value!==JSON.stringify(keys) ||
      record(row.requirement).human!==true || typeof prompt!=='string' || !prompt.trim() ||
      typeof seconds!=='number' || !Number.isSafeInteger(seconds) || seconds<=0 ||
      typeof versions!=='string' || !/^[a-f0-9]{64}$/.test(versions) ||
      !Array.isArray(images) || !images.length || new Set(images).size!==images.length ||
      !Array.isArray(m.files)) return denied()
  const files=m.files.map(record)
  for (const version of images) {
    if (typeof version!=='string' || !id.test(version) || !files.some(f=>record(f.content_ref).version_id===version &&
        typeof f.path==='string' && !f.path.startsWith('workbench/mask/') && /[.](png|webp|jpe?g)$/i.test(f.path))) return denied()
  }
  for (const shot of keys) {
    if (typeof shot!=='string' || !/^[a-zA-Z0-9_-]{1,128}$/.test(shot)) return denied()
    const pin=record(record(work[['frame',ep,scene,shot].join('/')]).adopted)
    if (pin.human!==true || !images.includes(pin.file_version) ||
        !files.some(f=>f.file_id===pin.value && record(f.content_ref).version_id===pin.file_version)) return denied()
  }
  return {prompt,seconds,versions,images:images as string[]}
}

// The app selects an object and an action. Only the host chooses MCP tools,
// project scope, preflight checks and the task's idempotency key.
export async function projectCreation(value: Json, context: AppContext, host: Host): Promise<Json> {
  const { action, intentId } = record(value)
  let sent = false
  try {
    return await execute(value, context, host, () => {
      sent = true
    })
  } catch (error) {
    // Only the host knows whether the request crossed the dispatch boundary.
    // Never infer non-delivery from a timeout, a provider message or a missing receipt.
    if (
      action === 'submit' &&
      !sent &&
      context.appId === 'project' &&
      typeof intentId === 'string' &&
      id.test(intentId) &&
      error instanceof Error &&
      !['INTENT_ALREADY_SUBMITTED', 'SONG_PENDING'].includes(error.message)
    )
      return { intentId, status: 'not_sent' }
    throw error
  }
}

async function execute(value: Json, context: AppContext, host: Host, dispatch: () => void): Promise<Json> {
  const { projectId, revisionId, medium, object, ...input } = record(value)
  const sharedLook = medium === 'image' && typeof object === 'string' && /^look(\/[A-Za-z0-9_-]{1,128}){2}$/.test(object)
  const look = sharedLook || medium === 'image' && typeof object === 'string' && /^look(\/[A-Za-z0-9_-]{1,128}){4}$/.test(object)
  const filmFrame = medium === 'image' && typeof object === 'string' && /^frame\/[A-Za-z0-9_-]{1,128}$/.test(object)
  const frame = filmFrame || look || medium === 'image' && typeof object === 'string' && /^frame(\/[A-Za-z0-9_-]{1,64}){3}$/.test(object)
  if (
    context.appId !== 'project' ||
    typeof projectId !== 'string' ||
    !id.test(projectId) ||
    typeof revisionId !== 'string' ||
    !id.test(revisionId) ||
    typeof object !== 'string' ||
    !/^[A-Za-z0-9_-]{1,128}(\/[A-Za-z0-9_-]{1,128}){0,4}$/.test(object) ||
    (medium !== 'image' && medium !== 'video' && medium !== 'music') ||
    !['shoot_info', 'shoot_approve', 'shoot', 'shoot_status', 'plan', 'catalog', 'quote', 'submit', 'status', 'result', 'recover'].includes(String(input.action)) ||
    'reference' in input ||
    'references' in input ||
    ('inpaint' in input && (!frame || !['quote','submit'].includes(String(input.action)) || input.inpaint !== true || 'edit' in input)) ||
    ('edit' in input && (!frame || !['quote','submit'].includes(String(input.action)) || input.edit !== true))
  )
    return denied()
  const project = projectId
  const draft = input.action === 'submit' || input.action === 'quote'
  const shot = medium === 'video' && /^(shot|board)\//.test(object) && (draft || input.action === 'catalog') ? object : ''
  const range = medium==='video' && /^range(\/[A-Za-z0-9_-]{1,128}){4}$/.test(object) &&
    (draft || input.action==='catalog') ? object : ''
  let spec: ReturnType<typeof readRange> | undefined
  let shotVersion: string | undefined
  async function check() {
    await host.authorize()
    const current = record(await host.call('project.open', { project_id: project, ...(shot || range ? { shot_object: shot || range } : {}) }, project))
    const m = record(current.manifest)
    if (
      current.project_id !== project ||
      current.revision_id !== current.head_revision_id ||
      current.can_write !== true ||
      ((draft || input.action === 'plan' || String(input.action).startsWith('shoot')) && current.revision_id !== revisionId) ||
      !Array.isArray(m.domain_documents) ||
      (frame
        ? (draft && !!current.production_phase) ||
          (filmFrame ? m.category !== 'video' && m.category !== 'creative_video' : m.category !== 'ai_short_drama') ||
          !m.domain_documents.some((d) => record(d).document_type === 'project-content')
        : medium === 'video'
        ? !['video', 'creative_video', 'ai_short_drama'].includes(String(m.category))
        : m.category !== medium)
    )
      return denied()
    if (range) {
      if (current.revision_id!==revisionId || current.production_phase || m.category!=='ai_short_drama' ||
          !m.domain_documents.some(d=>record(d).document_type==='project-content')) return denied()
      if (!current.independent_range && input.action==='catalog') return m
      const next=readRange(current.independent_range,m,range)
      if (spec && JSON.stringify(spec)!==JSON.stringify(next)) return denied()
      spec=next
      return m
    }
    // Only Project can confirm the absence of a prior director handoff.
    // Revalidate the adopted frame on every read, including right before create.
    if (shot) {
      if (current.revision_id !== revisionId || current.production_phase ||
          !m.domain_documents.some(d => record(d).document_type === 'project-content')) return denied()
      const confirmed = record(current.independent_shots ?? {})[shot]
      if (!confirmed && input.action === 'catalog') return m
      const board = record(record(m.extensions)['studio.workbench'])
      const pin = record(record(board[shot.replace(/^[^/]+\//, 'frame/')]).adopted)
      const file = Array.isArray(m.files) && m.files.map(record).find(f => f.file_id === pin.value)
      if (typeof confirmed !== 'string' || !id.test(confirmed) || (shotVersion && confirmed !== shotVersion) ||
          pin.human !== true || !id.test(String(pin.version)) || pin.file_version !== confirmed ||
          !file || typeof file.path !== 'string' || file.path.startsWith('workbench/mask/') ||
          !/[.](png|jpe?g|webp)$/i.test(file.path) || record(file.content_ref).version_id !== confirmed) return denied()
      shotVersion = confirmed
      return m
    }
    if (
      draft &&
      medium === 'video' &&
      (current.production_phase ||
        m.domain_documents.some((d) => record(d).document_type === 'project-content') ||
        !/^(main|draft\/[a-z0-9_-]+)$/.test(String(object)))
    )
      return denied()
    return m
  }
  const manifest = await check()
  if ((shot && !shotVersion || range && !spec) && input.action === 'catalog') return { status: 'needs_review' }
  if(input.action==='shoot_info' || input.action==='shoot_approve' || input.action==='shoot' || input.action==='shoot_status'){
    if(medium!=='video' || manifest.category!=='creative_video' || Object.keys(input).length!==1 ||
       !/^shot\/[A-Za-z0-9_-]{1,64}$/.test(object))return denied()
    return productionShot(host,context,project,revisionId,object.slice(5),input.action,manifest)
  }
  if (input.action === 'plan') {
    if (medium !== 'video' || Object.keys(input).length !== 1) return denied()
    const row = record(record(record(manifest.extensions)['studio.workbench'])[object])
    const problem = record(row.requirement).value
    if (typeof problem !== 'string' || Array.from(problem.trim()).length < 2) return denied()
    // Never shorten an approved instruction to fit the guide. Keep its scope
    // identical to the current shot's prompt and shooting sheet.
    const sheet = sections[manifest.category === 'ai_short_drama' ? 'ai_short_drama' : 'creative_video']
    const locked = ['prompt', ...Object.keys(sheet)]
      .flatMap((key) => {
        if (!Object.hasOwn(row, key)) return []
        const field = record(row[key])
        if (field.human !== true) return []
        if (typeof field.value !== 'string') return denied()
        return [key + '=' + (field.value.trim() ? field.value : '已明确清空')]
      })
      .join('；')
    if (Array.from(problem).length > 240 || Array.from(locked).length > 240) throw Error('SCOPE_TOO_LARGE')
    const result = record(
      await host.call(
        'project.skill_guide',
        { project_id: project, revision: revisionId, stage: 'plan', problem, ...(locked ? { locked } : {}) },
        project,
      ),
    )
    await host.authorize()
    if (!Array.isArray(result.tasks) || typeof result.director !== 'string') return denied()
    const tasks = result.tasks.map((task) => {
      const { role, stage, question, field, routine } = record(task)
      if (
        typeof role !== 'string' ||
        typeof stage !== 'string' ||
        typeof question !== 'string' ||
        typeof field !== 'string' ||
        (routine !== undefined && typeof routine !== 'boolean')
      )
        return denied()
      return { role, stage, question, field, ...(routine ? { routine: true } : {}) }
    })
    return { director: result.director, tasks }
  }
  let referenceVersion: string | undefined, guideVersion: string | undefined, maskVersion: string | undefined
  if (draft) {
    const board = record(record(manifest.extensions)['studio.workbench'])
    const row = record(board[String(object)])
    if (frame) {
      // The page supplies neither a source ID nor a second prompt. Only an
      // interactive frame edit saved against this exact document may start.
      const docs = (manifest.domain_documents as unknown[]).map(record).filter(d => d.document_type === 'project-content')
      const doc = Array.isArray(manifest.files) && manifest.files.map(record).find(f => f.file_id === docs[0]?.file_id)
      const source = record(row.source)
      if (docs.length !== 1 || !doc || source.human !== true || !id.test(String(source.value)) ||
          source.value !== record(doc.content_ref).version_id || record(row.prompt).human !== true ||
          record(row.reference).human !== true) return denied()
      if (!look && !record(row.reference).value) {
        const base = record(row.reference)
        if (base.value !== '' || base.file_version || input.edit || input.inpaint ||
            !id.test(String(source.version)) || base.version !== source.version ||
            record(row.prompt).version !== source.version || (row.guide && record(row.guide).value)) return denied()
      }
      if (look) {
        const ref=record(row.reference)
        if ((sharedLook && String(object).split('/')[2] !== record(row.look_state).value) ||
            !id.test(String(source.version)) || !/^[a-zA-Z0-9_-]+$/.test(String(record(row.look_state).value || '')) ||
            typeof record(row.look_version).value !== 'string' ||
            [row.prompt, row.reference, row.look_state, row.look_version].some(field =>
              record(field).human !== true || record(field).version !== source.version) ||
            (ref.value === '' && (ref.file_version || input.edit || input.inpaint || (row.guide && record(row.guide).value))) ||
            typeof ref.value !== 'string') return denied()
      }
    }
    const prompt = spec ? spec.prompt : frame ? record(row.prompt).value : currentPrompt(String(manifest.category), row)
    if (range) {
      if (!spec || input.durationSeconds!==spec.seconds || row.reference) return denied()
      referenceVersion=spec.images[0]
    }
    if ((medium === 'music' ? input.style : input.prompt) !== prompt) return denied()
    if (medium === 'music' && input.lyrics !== record(row.lyrics).value) return denied()
    if (frame && row.guide) {
      const guide = record(row.guide)
      if (guide.value !== '') {
        const file = Array.isArray(manifest.files) && manifest.files.map(record).find(f => f.file_id === guide.value)
        if (!file || guide.human !== true || !id.test(String(guide.version)) ||
            guide.version !== record(row.reference).version || guide.version !== record(row.prompt).version ||
            guide.version !== record(row.source).version || typeof file.path !== 'string' ||
            file.path.startsWith('workbench/candidate/') || file.path.startsWith('workbench/mask/') || !/[.](png|jpe?g|webp)$/i.test(file.path) ||
            typeof guide.file_version !== 'string' || !id.test(guide.file_version) ||
            record(file.content_ref).version_id !== guide.file_version) return denied()
        guideVersion = guide.file_version
      }
    }
    if (frame && (row.mask || (row.region && record(row.region).value) || input.inpaint)) {
      const mask = record(row.mask), region = record(row.region)
      const file = Array.isArray(manifest.files) && manifest.files.map(record).find(f => f.file_id === mask.value)
      if (!guideVersion || input.inpaint !== true || !file || !id.test(String(mask.value)) ||
          file.path !== 'workbench/mask/'+mask.value+'.png' || file.role !== 'mask' ||
          mask.human !== true || mask.version !== record(row.source).version ||
          region.version !== mask.version || region.human !== true || !region.value ||
          typeof mask.file_version !== 'string' || !id.test(mask.file_version) ||
          record(file.content_ref).version_id !== mask.file_version) return denied()
      maskVersion=mask.file_version
    }
    if (shot) {
      if (record(row.prompt).human !== true || !shotVersion) return denied()
      referenceVersion = shotVersion
    }
    if (row.reference) {
      const reference = record(row.reference)
      if (reference.value) {
        if (medium === 'music' || !Array.isArray(manifest.files)) return denied()
        const file = manifest.files.map(record).find((f) => f.file_id === reference.value)
        const version = record(file?.content_ref).version_id
        if (
          typeof file?.path !== 'string' || file.path.startsWith('workbench/mask/') ||
          !/[.](png|jpe?g|webp)$/i.test(file.path) ||
          typeof version !== 'string' ||
          !id.test(version) ||
          version !== reference.file_version ||
          (shot && (version !== shotVersion || reference.value !== record(record(board[shot.replace(/^[^/]+\//, 'frame/')]).adopted).value))
        )
          return denied()
        referenceVersion = version
      }
    }
  }
  const list = async () => {
    await host.authorize()
    return host.list()
  }
  const call = async (tool: string, args: Row, scope?: string) => {
    if (
      !tool.startsWith(medium + '.') ||
      (scope !== undefined && scope !== project) ||
      (args.project_id !== undefined && args.project_id !== project)
    )
      return denied()
    if (input.action === 'quote' && !(tool === 'music.status' && args.creation_spec === true) &&
        ![medium + '.budget', medium + '.capabilities', medium + '.models'].includes(tool))
      return denied()
    if (tool.endsWith('.create') || tool === 'image.edit' || tool === 'image.inpaint') {
      if (maskVersion || tool === 'image.inpaint') {
        if (tool !== 'image.inpaint' || !frame || !maskVersion || args.mask_artifact_id !== 'vfa1_'+maskVersion ||
            args.source_artifact_id !== 'vfa1_'+referenceVersion || !Array.isArray(args.reference_artifact_ids) ||
            args.reference_artifact_ids.length !== 1 || args.reference_artifact_ids[0] !== 'vfa1_'+guideVersion) return denied()
      }
      if (tool === 'image.edit' && (!frame || args.source_artifact_id !== 'vfa1_' + referenceVersion)) return denied()
      await check()
      dispatch()
    } else await host.authorize()
    return host.call(tool, args, scope)
  }
  const space = {
    async lookup() {
      await check()
      return { state: 'ready' as const, projectID: project }
    },
    async beginWrite() {
      await check()
      return project
    },
    async history() {
      return denied()
    },
    async importMossReference() {
      return denied()
    },
  }
  const generation = (source: Row) => {
    const extensions = record(source.extensions ?? {})
    const board = record(extensions['studio.workbench'] ?? {})
    const row = record(board[object as string] ?? {})
    if (!row.generation) return
    const raw = record(row.generation).value
    if (typeof raw !== 'string') return denied()
    return record(JSON.parse(raw))
  }
  const original = () => {
    const saved = generation(manifest)
    if (!saved) throw Error('NO_CREATION_RECEIPT')
    if (!id.test(String(input.intentId)) || saved.intentId !== input.intentId) return denied()
    return saved
  }
  // A task-only status can omit project_id. Without a local submission
  // key, confirm membership in the authorized project's own history.
  async function listedTask(kind: 'image' | 'video', taskId: string) {
    let offset = 0, total = Infinity
    const limit = 50
    while (offset < total) {
      const page = record(await call(kind + '.list', { project_id: project, offset, limit }, project))
      if (page.isError || page.error || !Array.isArray(page.tasks) || !page.tasks.length ||
          page.tasks.length > limit || typeof page.total !== 'number' || !Number.isSafeInteger(page.total) ||
          page.total < offset + page.tasks.length || page.tasks.some(item => record(item).project_id !== project))
        return false
      if (page.tasks.some(item => record(item).task_id === taskId)) return true
      offset += page.tasks.length
      total = Math.min(total, page.total)
    }
    return false
  }
  async function readSaved(kind: 'image' | 'video') {
    const { taskId } = original()
    if (!validTask(kind, taskId) || !['status', 'recover', 'result'].includes(String(input.action)))
      return denied()
    const action = input.action === 'result' ? 'result' : 'status'
    const data = record(await call(kind + '.' + action, { task_id: taskId }, project))
    if (action === 'result') return projectResult(kind, data, project, taskId)
    const status = receipt(kind, data, project, taskId)
    if (data.project_id === undefined && !await listedTask(kind, taskId)) return denied()
    return status
  }
  let result: unknown
  if (medium === 'music') {
    const { intentId, ...musicInput } = input
    if (
      ['submit', 'status'].includes(String(input.action)) &&
      (typeof intentId !== 'string' || !id.test(intentId))
    )
      return denied()
    const scope =
      'vf.project.song:' +
      JSON.stringify([
        context.stationId,
        context.organizationId,
        context.userId,
        context.installationId,
        project,
        object,
      ])
    const key = scope + ':' + project
    // Music may finish before the dashboard receives its first reply. Keep
    // one scoped request ID across that gap. A busy request has no server row.
    const last = key + ':last'
    if (input.action === 'status' && host.storage.getItem(key) !== intentId) {
      if (host.storage.getItem(key) !== null) return denied()
      const recent = host.storage.getItem(last)
      const refused = recent === 'busy:' + intentId
      const saved = !refused && recent !== intentId ? original() : undefined
      if (refused || saved?.status === 'busy') {
        fields(musicInput, ['action'])
        await host.authorize()
        return { status: 'busy' }
      }
    }
    const storage = {
      getItem(k: string) {
        return k === key && input.action === 'status' ? String(intentId) : host.storage.getItem(k)
      },
      setItem(k: string, v: string) {
        host.storage.setItem(k, v)
      },
      removeItem(k: string) {
        if (host.storage.getItem(k) === intentId) host.storage.removeItem(k)
      },
    }
    result = await runMusicCreation(musicInput, {
      ...host,
      beforeRelease(request, busy) {
        if (host.storage.getItem(key) !== request) return
        const marker = busy ? 'busy:' + request : request
        host.storage.setItem(last, marker)
        if (host.storage.getItem(last) !== marker) throw Error('RECOVERY_STORAGE_UNAVAILABLE')
      },
      async call(tool, args, scope) {
        if (tool !== 'music.generate') return call(tool, args, scope)
        // The song journal was reserved under the same lock. Release only
        // this request if the last permission/revision check prevented dispatch.
        if (scope !== project || args.project_id !== project || args.request_id !== intentId) return denied()
        try {
          await check()
        } catch (error) {
          storage.removeItem(key)
          throw error
        }
        dispatch()
        return host.call(tool, args, scope)
      },
      list,
      space,
      scope,
      storage,
      uuid: () => String(intentId),
    })
  } else {
    try {
      result = await runCreation(medium, input, {
        ...host,
        context,
        space,
        call,
        project: { id: project, object, referenceVersion, rangeImages: spec?.images, guideVersion, maskVersion },
        pick: async () => denied(),
        catalog: async (kind) => {
          const models = await readCreationCatalog(kind, list, call, true, true, spec?.images.length)
          if (spec) {
            const {seconds}=spec
            return models.filter(m=>m.channel && m.mode==='reference_to_video' && m.acceptsUpload &&
              !m.personalBlockers.length && m.seconds && m.seconds.minimum<=seconds && seconds<=m.seconds.maximum &&
              (!m.durations || m.durations.includes(seconds)))
          }
          return shot ? models.filter(m => m.referenceCount === 1 &&
            (m.mode === 'image_to_video' || m.mode === 'reference_to_video')) : models
        },
      })
    } catch (error) {
      if (draft || !(error instanceof Error) || error.message !== 'NO_CREATION_RECEIPT') throw error
      result = await readSaved(medium)
    }
    if (input.action === 'status' && record(result).status === 'not_sent' &&
        generation(manifest)?.intentId === input.intentId) {
      // The saved task wins over a local refusal from an earlier attempt.
      result = await readSaved(medium)
    }
    if (input.action === 'result') {
      // Local recovery and cross-device reads must honor the same persisted slots.
      const current = record(result)
      const outputs = current.outputs
      if (!Array.isArray(outputs)) return denied()
      const before = generation(manifest)
      const after = generation(await check())
      if (before?.intentId === input.intentId && after?.intentId !== input.intentId) return denied()
      for (const saved of [before, after]) {
        if (!saved || saved.intentId !== input.intentId) continue
        if ((saved.taskId && saved.taskId !== current.taskId) ||
            (saved.orderId && saved.orderId !== current.orderId)) throw Error('RESULT_MISMATCH')
        if (saved.outputs === undefined) continue
        if (!Array.isArray(saved.outputs) || saved.outputs.length > outputs.length) throw Error('RESULT_MISMATCH')
        saved.outputs.forEach((item, i) => {
          const prior = record(item)
          const next = record(outputs[i])
          if (prior.artifactId !== next.artifactId || prior.sha256 !== next.sha256) throw Error('RESULT_MISMATCH')
        })
      }
    }
  }
  await host.authorize()
  if (input.action === 'quote') {
    await check()
    const row = record(result)
    if (row.status !== 'quoted' || (medium === 'music' ? row.projectId : row.project) !== project) return denied()
    return { status: 'quoted', projectId: project, revisionId, lines: row.lines, uncertain: row.uncertain } as Json
  }
  if (range && spec && input.action==='catalog') {
    const {seconds,prompt,versions,images}=spec
    return JSON.parse(JSON.stringify({models:result,seconds,prompt,versions,imageCount:images.length})) as Json
  }
  return JSON.parse(JSON.stringify(result)) as Json
}

// The approved project attempt is the only submit key. A lost response or
// repeated click must query that attempt, never start a draft or a new order.
async function productionShot(host:Host, context:AppContext, project:string, revision:string, shot:string,
  action:'shoot_info'|'shoot_approve'|'shoot'|'shoot_status', manifest:Row):Promise<Json>{
  const scope=JSON.stringify([context.stationId,context.organizationId,context.userId,project,shot])
  return host.lock('production:'+scope,async():Promise<Json>=>{
    async function current(){
      await host.authorize()
      const r=record(await host.call('project.production_read',{project_id:project},project))
      const state=record(r.production), spec=record(state.request), board=record(state.shot)
      if(r.project_id!==project || r.revision!==revision) return denied()
      if(board.shot_id!==shot && action==='shoot_info') return undefined
      const preview=state.phase==='preview'
      const frame=record(board.frame).artifact_id
      const images=record(spec.references).images
      const files=Array.isArray(manifest.files) ? manifest.files.map(record).filter(file=>
        file.path==='Production/'+shot+'/'+state.draft_id+'/start.png') : []
      if(board.shot_id!==shot || board.schema_version!=='vf.shot.nature/1' ||
         typeof state.draft_id!=='string' || !id.test(state.draft_id) ||
         !['preview','approved','submitted'].includes(String(state.phase)) ||
         (preview ? state.attempt || state.approval : typeof state.attempt!=='string' || !id.test(state.attempt) || !state.approval) ||
         typeof state.input_digest!=='string' || !/^[a-f0-9]{64}$/.test(state.input_digest) ||
         spec.project_id!==project || spec.route!=='h3-singularity' || spec.model!=='minimax-h3-ref2va' ||
         spec.image_guidance!=='first_frame' || typeof spec.duration_seconds!=='number' ||
         !Number.isInteger(spec.duration_seconds) || spec.duration_seconds<4 || spec.duration_seconds>15 ||
         spec.duration_seconds!==(board.duration_seconds??6) || typeof spec.prompt!=='string' || !spec.prompt.trim() ||
         typeof frame!=='string' || !frame.startsWith('vfa1_') || !id.test(frame.slice(5)) ||
         files.length!==1 || record(files[0].content_ref).version_id!==frame.slice(5) ||
         typeof files[0].file_id!=='string' || !id.test(files[0].file_id) ||
         !Array.isArray(images) || images.length!==1 || record(images[0]).artifact_id!==frame ||
         record(images[0]).purpose!=='first frame') return denied()
      return {state,spec,frame,file:files[0].file_id,attempt:state.attempt,digest:state.input_digest}
    }
    const snapshot=await current()
    if(!snapshot)return {status:'other_shot'}
    const {state,spec,attempt,digest,frame,file}=snapshot
    const key='project.shoot:'+scope
    const summary=shot+' · '+spec.model+' · '+spec.duration_seconds+' 秒'
    const info={model:String(spec.model),seconds:Number(spec.duration_seconds),prompt:String(spec.prompt),
      frameFile:file,frameVersion:frame.slice(5)}
    if(state.phase==='preview'){
      if(action==='shoot_info')return {...info,status:'preview',pending:false}
      if(action!=='shoot_approve')return denied()
      if(!host.confirmShot?.([summary,info.prompt,'确认本镜首帧和拍摄要求？本次只确认稿件，不会开始拍摄。'].join('\n')))
        return {status:'cancelled'}
      const latest=await current()
      if(!latest || latest.state.phase!=='preview' || latest.digest!==digest || latest.frame!==frame ||
         latest.spec.prompt!==info.prompt || latest.spec.duration_seconds!==info.seconds)return denied()
      // A lost acknowledgement can only replay the same approval of this revision.
      const approvalKey=key+':approve:'+revision+':'+digest
      const operation=host.storage.getItem(approvalKey) || host.uuid()
      if(!id.test(operation))return denied()
      await host.authorize()
      host.storage.setItem(approvalKey,operation)
      const response=record(await host.call('project.production_apply',{
        action:'approve',project_id:project,expected_revision_id:revision,operation_id:operation,
        reason:'已确认本镜首帧、拍摄要求、模型与时长',input_digest:digest
      },project))
      const approved=record(response.production)
      if(response.project_id!==project || typeof response.revision!=='string' || !id.test(response.revision) ||
         response.revision===revision || approved.phase!=='approved' || approved.attempt!==operation ||
         approved.input_digest!==digest || record(approved.shot).shot_id!==shot)return denied()
      host.storage.removeItem(approvalKey)
      return {status:'reviewed'}
    }
    if(action==='shoot_approve' || typeof attempt!=='string')return denied()
    const base={project_id:project,attempt,input_digest:digest}
    async function call(args:Row){
      await host.authorize()
      const r=record(await host.call('video.production_shoot',args,project))
      if(r.attempt!==attempt || typeof r.status!=='string')return denied()
      return r
    }
    if(action==='shoot_info'){
      const pending=state.phase==='submitted' || host.storage.getItem(key)===attempt ||
        (await call({...base,action:'status'})).status!=='approved'
      return {...info,status:String(state.phase),pending}
    }
    if(action==='shoot_status' || state.phase!=='approved' || host.storage.getItem(key)===attempt){
      const result=await call({...base,action:'status'})
      if(result.status==='approved' && host.storage.getItem(key)===attempt) return {status:'check_original'}
      return {status:String(result.status)}
    }
    const preview=await call({...base,action:'preflight'})
    const mapping=preview.reference_mapping
    if(!Array.isArray(mapping) || mapping.length!==1 || record(mapping[0]).artifact_id!==frame ||
       record(mapping[0]).tag!=='<Picture 1>' || preview.status!=='validated' || preview.approved_digest!==digest || preview.prompt!==spec.prompt ||
       typeof preview.input_digest!=='string' || !/^sha256:[0-9a-f]{64}$/.test(preview.input_digest))return denied()
    const args={...base,action:'submit',preflight_digest:preview.input_digest}
    const tool='video.production_shoot'
    await host.authorize()
    const quote=creationBudget(await host.call('video.budget',{tool,arguments:args},project),
      tool,{count:1,action:'submit',route:spec.route},['video-engine-cluster','h3-singularity'])
    if(!host.confirmShot?.([shot+' · '+spec.model+' · '+spec.duration_seconds+' 秒',spec.prompt,...quote.lines,
      quote.uncertain?'存在未知费用，确认按已审核稿拍摄？':'确认按已审核稿拍摄？'].join('\n')))return {status:'cancelled'}
    const latest=await current()
    if(!latest || latest.frame!==frame || latest.spec.prompt!==info.prompt || latest.spec.duration_seconds!==info.seconds || latest.attempt!==attempt || latest.digest!==digest || latest.state.phase!=='approved')return denied()
    await host.authorize()
    host.storage.setItem(key,attempt)
    const result=record(await host.call(tool,args,project))
    if(result.attempt!==attempt || typeof result.status!=='string')return denied()
    return {status:result.status}
  })
}
