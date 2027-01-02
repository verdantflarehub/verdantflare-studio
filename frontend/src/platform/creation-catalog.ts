type Row = Record<string, unknown>
type Medium = 'image' | 'video'

export interface CreationCandidate {
  provider: string
  path: string
  model: string
  label: string
  mode: 'generate' | 'reference_to_video' | 'text_to_video' | 'image_to_video'
  durations?: number[]
  channel?: boolean
  fixedResolution?: boolean
  revision?: string
  endpoint?: string
  capability?: string
  operations?: string[]
  summary?: string
  promptLimit?: number
  readiness: string
  aspectRatios: string[]
  resolutions: string[]
  qualityProfiles: string[]
  seconds?: { minimum: number; maximum: number }
  referenceCount: 0 | 1
  acceptsUpload?: boolean
  maxImages?: number
  edit?: { max: number; inheritAspect: boolean; scene: boolean }
  resolutionHint?: string
  inpaint?: true
  nativeCandidates?: number
  // An empty list only permits further checks, never authorizes a generation.
  personalBlockers: string[]
}

function row(value: unknown): Row {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Row : {}
}

function text(value: unknown): string {
  return typeof value === 'string' && value.trim() === value ? value : ''
}

function strings(value: unknown): string[] {
  return Array.isArray(value) ? [...new Set(value.map(text).filter(Boolean))] : []
}

function models(item: Row): Map<string, Row> {
  const result = new Map<string, Row>()
  if (Array.isArray(item.model_catalog)) {
    for (const entry of item.model_catalog.map(row)) {
      const id = text(entry.model_id) || text(entry.model)
      if (id) result.set(id, entry)
    }
  }
  if (!result.size) {
    const ids = strings(item.supported_models)
    for (const id of ids.length ? ids : strings([item.model])) result.set(id, {})
  }
  return result
}

function acceptsString(property: unknown): boolean {
  const field = row(property)
  return field.type === 'string' ||
    (Array.isArray(field.anyOf) && field.anyOf.some(option => row(option).type === 'string'))
}

function range(bounds: Row[]): CreationCandidate['seconds'] {
  const minima = bounds.map(b => b.minimum).filter(Number.isSafeInteger) as number[]
  const maxima = bounds.map(b => b.maximum).filter(Number.isSafeInteger) as number[]
  const minimum = Math.max(...minima)
  const maximum = Math.min(...maxima)
  if (minima.length && maxima.length && minimum > 0 && minimum <= maximum) return { minimum, maximum }
}

// Discovery only: no project, upload, preflight, wake-up or paid call.
export async function readCreationCatalog(
  medium: Medium,
  list: () => Promise<unknown[]>,
  call: (name: string, args: Row) => Promise<unknown>,
  includeDirectory = false, projectScoped = false, rangeImages?: number
): Promise<CreationCandidate[]> {
  const tools = new Map<string, Row>()
  for (const entry of (await list()).map(row)) {
    const name = text(entry.name)
    if (name !== 'project.creation_space' && !name.startsWith(medium + '.')) continue
    if (tools.has(name)) throw new Error('工具定义重复：' + name)
    tools.set(name, row(entry.inputSchema))
  }
  const discovery = medium + '.capabilities'
  if (!tools.has(discovery)) throw new Error('未找到 ' + discovery)
  const reply = row(await call(discovery, {}))
  const image = medium === 'image'
  const items = image ? reply.engines : reply.routes
  if (reply.isError || !Array.isArray(items)) throw new Error('无法读取 ' + discovery)

  const operation = medium + '.create'
  const defaultMode = image ? 'generate' : 'reference_to_video'
  const required = [...(projectScoped ? [] : ['project.creation_space']), operation, ...['status', 'result', 'list', 'cancel'].map(op => medium + '.' + op)]
  if (!image) required.push('video.preflight')
  const blockers = required.flatMap(name => {
    const schema = tools.get(name)
    if (!schema) return ['缺少工具：' + name]
    const props = row(schema.properties)
    if (name === 'project.creation_space') {
      const actions = strings(row(props.action).enum)
      return actions.includes('lookup') && actions.includes('ensure') && acceptsString(props.action) &&
        strings(schema.required).every(key => key === 'action') ? [] : ['创作项目契约不兼容']
    }
    if (strings(schema.required).includes('scope')) return ['要求额外作用域：' + name]
    if ((name === operation || name === 'video.preflight' || name.endsWith('.list')) && !acceptsString(props.project_id)) return ['缺少项目参数：' + name]
    if ((name === operation || name.endsWith('.status')) &&
      (!acceptsString(props.idempotency_key) || !acceptsString(props.project_id) || (name.endsWith('.status') &&
        strings(schema.required).some(key => key !== 'project_id' && key !== 'idempotency_key')))) {
      return ['无法按业务键恢复：' + name]
    }
    return []
  })
  const fields = (image ? [operation] : [operation, 'video.preflight'])
    .filter(name => tools.has(name)).map(name => row(tools.get(name)?.properties))
  const editFields = row(tools.get('image.edit')?.properties)
  const maskFields = row(tools.get('image.inpaint')?.properties)
  const maskKeys = ['project_id','idempotency_key','engine','model','source_artifact_id','mask_artifact_id','prompt']
  const maskReady = projectScoped && row(maskFields.reference_artifact_ids).type === 'array' &&
    maskKeys.every(k => acceptsString(maskFields[k])) &&
    ['integer','number'].includes(text(row(maskFields.wait_seconds).type)) &&
    strings(tools.get('image.inpaint')?.required).every(k => [...maskKeys,'wait_seconds','reference_artifact_ids'].includes(k))
  const result: CreationCandidate[] = []
  for (const item of items.map(row)) {
    const path = text(image ? item.engine : item.route)
    if (!path) continue
    const catalog = models(item)
    for (const [model, entry] of catalog) {
      const modes = strings(entry.modes ?? item.modes)
      const capabilities = strings(entry.capabilities ?? item.capabilities)
      if (image && !modes.length && capabilities.length) {
        if (!capabilities.includes('text_to_image')) continue
        modes.push('generate')
      }
      // Legacy image engines may expose names but no generation modes.
      if (!includeDirectory && (modes.length || !image) && !modes.includes(defaultMode)) continue
      const operations = strings(entry.operations)
      if (image && operations.length && !operations.some(o => ['image.generate','image.edit','generate','edit'].includes(o))) continue
      // Project execution modes, not an application-specific supplier list.
      const channel = image ? item.project_write_authorization_required === true && !!text(item.adapter_version)
        : typeof item.can_submit === 'boolean' && !item.operator_managed
      const specific = catalog.size === 1 || channel ? { ...item, ...entry } : entry
      const variants = !image && includeDirectory && channel
        ? modes.filter((m): m is CreationCandidate['mode'] => ['text_to_video','image_to_video','reference_to_video'].includes(m))
        : []
      for (const mode of variants.length ? variants : [defaultMode] as CreationCandidate['mode'][]) {
        const limits = { ...row(specific.limits), ...row(row(specific.mode_constraints)[mode]) }
        const reasons = [...blockers]
        const references = image || mode === 'text_to_video' ? 0 : 1
        const state = text(specific.execution_state)
        if (state === 'catalog_only') reasons.push('仅目录 · 暂不可提交')
        else if (item.can_submit === false || entry.can_submit === false ||
          (state && !['enabled','adapter_connected_unverified','ready'].includes(state))) reasons.push('渠道未开放执行')
        if (image && operations.length && !operations.some(o => ['image.generate','generate'].includes(o))) reasons.push('仅支持编辑')
        if (!modes.includes(mode)) reasons.push('生成模式未确认')
        if ((item.configured !== true && item.enabled !== true && entry.configured !== true) ||
          item.configured === false || item.enabled === false || entry.enabled === false || entry.configured === false) {
          reasons.push('渠道未确认启用')
        }
        const ref = row(specific.reference_limits)
        const reference = { ...ref, ...row(row(ref.by_mode)[mode]) }
        const minimum = limits.min_reference_images ?? (image ? 0 : reference.minimum_total ?? (channel ? references : undefined))
        const maximum = limits.max_reference_images ?? (image ? specific.max_reference_images ?? 0 : reference.images ?? (references === 0 ? 0 : undefined))
        const requiredImages = mode === 'reference_to_video' ? rangeImages ?? references : references
        if (!Number.isSafeInteger(minimum) || !Number.isSafeInteger(maximum) ||
          Number(minimum) < 0 || Number(minimum) > requiredImages || Number(maximum) < requiredImages ||
          (!image && reference.total !== undefined && (!Number.isSafeInteger(reference.total) || Number(reference.total) < requiredImages))) {
          reasons.push('参考数量未确认')
        }
        const readiness = text(entry.readiness ?? item.readiness)
        const wake = !image && readiness === 'scaled_to_zero' && item.operator_managed === true && item.wake_on_task === true
        const atSubmit = channel && (image || item.can_submit === true) && (!readiness || readiness === 'not_checked')
        if (readiness !== 'ready' && !wake && !atSubmit) reasons.push('就绪状态未确认')
        const nativeMJ = image && path === 'midjourney'
        if (nativeMJ && (specific.native_candidates !== 4 ||
            !strings(specific.speeds).includes('relax') || specific.execution_state !== 'enabled' ||
            !acceptsString(fields[0]?.speed))) reasons.push('原生候选或速度未确认')
        function options(key: string, field: string): string[] {
          const choices = strings(limits[key] ?? specific[key])
          const constraints = [specific[key], ...fields.map(f => row(f[field]).enum)]
          return choices.filter(value => constraints.every(c => c === undefined || strings(c).includes(value)))
        }
        // Do not synthesize a duration from the tool's generic minimum and maximum.
        const bounds = row(specific.duration_seconds)
        const seconds = !image && range([bounds])
          ? range([bounds, row(limits.duration_seconds), ...fields.map(f => row(f.duration_seconds))])
          : undefined
        const durations = seconds && Array.isArray(bounds.enum)
          ? bounds.enum.filter((s): s is number => Number.isSafeInteger(s) && s >= seconds.minimum && s <= seconds.maximum)
          : undefined
        if (!image && (!seconds || durations?.length === 0)) reasons.push('缺少可用时长')
        if (includeDirectory && !options('aspect_ratios', 'aspect_ratio').length) reasons.push('缺少可用画幅')
        const props = row(row(item.parameter_schema).properties)
        const promptMax = [row(props.prompt).maxLength, limits.max_prompt_chars, ...fields.map(f => row(f.prompt).maxLength)]
          .filter((v): v is number => Number.isSafeInteger(v) && Number(v)>0)
        const imageOptions: Partial<CreationCandidate> = {}
        if (image && includeDirectory) {
          // The native route explicitly advertises the combination of
          // mask and independent reference. Never infer it from edit alone.
          if (maskReady && nativeMJ && model === 'midjourney-v8.2' &&
              ['engine','model'].every(k => row(maskFields[k]).enum === undefined ||
                strings(row(maskFields[k]).enum).includes(k === 'engine' ? path : model)) &&
              entry.reference_selection === 'enabled' && operations.includes('image.inpaint') &&
              entry.execution_state === 'enabled' && readiness === 'ready') imageOptions.inpaint = true
          const scene = row(item.scene_edit)
          const moss = path === 'moss-image'
          const sceneEdit = moss && scene.configured === true && scene.entrypoint === 'image.edit' &&
            scene.mode === 'edit' && strings(row(editFields.moss_mode).enum).includes('edit')
          const canEdit = moss ? sceneEdit : operations.length
            ? operations.some(o => o === 'image.edit' || o === 'edit') : modes.includes('edit')
          const count = Number.isSafeInteger(maximum) ? Math.min(Number(maximum), 6) : 0
          const referencesAllowed = capabilities.includes('reference_to_image') || specific.accepts_reference_artifacts === true
          imageOptions.maxImages = referencesAllowed && fields[0]?.reference_artifact_ids &&
            !(path === 'apimart' && model === 'midjourney-v9') ? count : 0
          if (canEdit && !nativeMJ && count > 0 &&
              ['project_id','idempotency_key','engine','model','source_artifact_id','prompt'].every(k => acceptsString(editFields[k]))) {
            imageOptions.edit = {
              scene: sceneEdit, inheritAspect: path === 'grok',
              max: !editFields.reference_artifact_ids ? 1 : sceneEdit ? Math.min(count, scene.max_style_references === 1 ? 2 : 1) : count
            }
          }
          if (!options('resolutions','resolution').length) {
            imageOptions.resolutionHint = path === 'codex' || path === 'gemini'
              ? '默认请求 2K · 以原图尺寸为准' : '渠道默认 · 以原图尺寸为准'
          }
        }
        result.push({
          ...imageOptions,
          ...(includeDirectory ? {
            channel, durations, fixedResolution: !image && !specific.resolutions && !!specific.output_resolutions,
            operations: variants.length ? [mode] : modes.length ? modes : operations, endpoint: text(specific.endpoint_id), capability: text(specific.capability_id),
            summary: text(entry.input_summary) || text(item.input_summary),
            promptLimit: promptMax.length ? Math.min(...promptMax) : 2000
          } : {}),
          provider: text(entry.provider) || text(item.provider) || text(item.channel_name) || text(item.channel) || path,
          path, model, label: text(entry.display_name) || text(specific.display_name) || model, mode, readiness,
          aspectRatios: options('aspect_ratios', 'aspect_ratio'),
          resolutions: options('resolutions', 'resolution').length || !includeDirectory ? options('resolutions', 'resolution') : strings(specific.output_resolutions),
          qualityProfiles: options('quality_profiles', 'quality_profile'),
          seconds, referenceCount: references, personalBlockers: reasons,
          ...(nativeMJ && specific.native_candidates === 4
            ? { nativeCandidates: 4 } : {}),
          acceptsUpload: image ? Number(imageOptions.maxImages) > 0 :
            references === 1 && fields.length === 2 && fields.every(f => !!f.references)
        })
      }
    }
  }
  if (includeDirectory) {
    supplement(reply, result, image)
    // Prefer a usable local default. This only orders choices; the user's
    // explicit channel and revision must still match at submission.
    const rank = (c: CreationCandidate) => c.personalBlockers.length ? 2 : c.channel ? 1 : 0
    result.sort((a, b) => rank(a) - rank(b))
    // Bind the draft to the exact public constraints rather than the label.
    await Promise.all(result.map(async item => {
      const data = new TextEncoder().encode(JSON.stringify(item))
      const bytes = new Uint8Array(await crypto.subtle.digest('SHA-256', data))
      item.revision = Array.from(bytes, x => x.toString(16).padStart(2, '0')).join('')
    }))
  }
  return result
}

// Non-submittable endpoints are *descriptions*, not alternative execution paths.
// Only project public display fields. Do not pass adapter URLs or raw schemas to apps.
function supplement(reply: Row, result: CreationCandidate[], image: boolean) {
  if (image) return
  const channels = row(reply.channel_capabilities ?? row(reply.catalog).channel_capabilities)
  for (const [path, raw] of Object.entries(channels)) {
    const entries = row(raw).capabilities
    if (!Array.isArray(entries)) continue
    for (const cap of entries.map(row)) {
      const model = text(cap.model_id)
      const endpoint = text(cap.endpoint_id) || text(cap.capability_id)
      if (!model || !endpoint) continue
      const match = result.find(c => c.path === path &&
        (c.endpoint === endpoint || (c.capability && c.capability === cap.capability_id) ||
          (!cap.endpoint_id && c.model === model)))
      if (match) {
        if (!match.summary) match.summary = text(cap.input_summary)
        if (!match.endpoint) match.endpoint = endpoint
        continue
      }
      const props = row(row(cap.parameter_schema).properties)
      const operation = text(cap.operation).split('.').at(-1) || ''
      result.push({
        provider: path, path, model, label: text(cap.display_name) || model,
        mode: 'reference_to_video', operations: [operation], endpoint,
        summary: text(cap.input_summary), readiness: text(cap.execution_state),
        aspectRatios: strings(row(props.aspect_ratio).enum ?? cap.aspect_ratios),
        resolutions: strings(cap.output_resolutions ?? row(props.resolution).enum),
        qualityProfiles: [], seconds: range([row(props.duration_seconds), row(cap.duration_seconds)]),
        referenceCount: 0, acceptsUpload: false,
        personalBlockers: [cap.execution_state === 'catalog_only' ? '仅目录 · 暂不可提交' : '此操作没有匹配的生成接口']
      })
    }
  }
}
