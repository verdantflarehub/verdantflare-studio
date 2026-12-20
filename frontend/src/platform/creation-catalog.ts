type Row = Record<string, unknown>
type Medium = 'image' | 'video'

export interface CreationCandidate {
  provider: string
  path: string
  model: string
  label: string
  mode: 'generate' | 'reference_to_video'
  readiness: string
  aspectRatios: string[]
  resolutions: string[]
  qualityProfiles: string[]
  seconds?: { minimum: number; maximum: number }
  referenceCount: 0 | 1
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

function declaresPersonal(schema: Row): boolean {
  const scope = row(row(schema.properties).scope)
  const required = schema.required
  return schema.type === 'object' && scope.type === 'string' &&
    Array.isArray(scope.enum) && scope.enum.length === 1 && scope.enum[0] === 'personal' &&
    (required === undefined || (Array.isArray(required) &&
      required.every(key => typeof key === 'string' && key !== 'project_id')))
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
  call: (name: string, args: Row) => Promise<unknown>
): Promise<CreationCandidate[]> {
  const tools = new Map<string, Row>()
  for (const entry of (await list()).map(row)) {
    const name = text(entry.name)
    if (!name.startsWith(medium + '.')) continue
    if (tools.has(name)) throw new Error('工具定义重复：' + name)
    tools.set(name, row(entry.inputSchema))
  }
  const discovery = medium + '.capabilities'
  if (!tools.has(discovery)) throw new Error('未找到 ' + discovery)
  const reply = row(await call(discovery, {}))
  const image = medium === 'image'
  const items = image ? reply.engines : reply.routes
  if (reply.isError || !Array.isArray(items)) throw new Error('无法读取 ' + discovery)

  const operation = image ? 'image.create' : 'video.generate'
  const mode = image ? 'generate' : 'reference_to_video'
  const required = [operation, ...['status', 'result', 'list', 'cancel'].map(op => medium + '.' + op)]
  if (!image) required.push('video.preflight', 'video.import_prepare', 'video.import_chunk',
    'video.import_status', 'video.import_commit')
  const blockers = required.flatMap(name => {
    const schema = tools.get(name)
    if (!schema) return ['缺少工具：' + name]
    if (!declaresPersonal(schema)) return ['未支持个人范围：' + name]
    if ((name === operation || name.endsWith('.status')) &&
      row(row(schema.properties).idempotency_key).type !== 'string') return ['无法按业务键恢复：' + name]
    return []
  })
  const fields = (image ? [operation] : [operation, 'video.preflight'])
    .filter(name => tools.has(name)).map(name => row(tools.get(name)?.properties))
  const result: CreationCandidate[] = []
  for (const item of items.map(row)) {
    const path = text(image ? item.engine : item.route)
    if (!path) continue
    const catalog = models(item)
    for (const [model, entry] of catalog) {
      const modes = strings(entry.modes ?? item.modes)
      // Legacy image engines may expose names but no generation modes.
      if ((modes.length || !image) && !modes.includes(mode)) continue
      const specific = catalog.size === 1 ? { ...item, ...entry } : entry
      const limits = row(row(specific.mode_constraints)[mode])
      const reasons = [...blockers]
      const references = image ? 0 : 1
      if (!modes.includes(mode) || !strings(limits.supported_scopes).includes('personal')) {
        reasons.push('该模式未声明个人支持')
      }
      if (item.project_write_authorization_required || entry.project_write_authorization_required) {
        reasons.push('需要项目写入权限')
      }
      if (item.configured !== true || item.enabled === false || entry.enabled === false || entry.configured === false) {
        reasons.push('渠道未确认启用')
      }
      if (typeof limits.min_reference_images !== 'number' || typeof limits.max_reference_images !== 'number' ||
        limits.min_reference_images > references || limits.max_reference_images < references) {
        reasons.push('参考数量未确认')
      }
      const readiness = text(entry.readiness ?? item.readiness)
      const wake = !image && readiness === 'scaled_to_zero' && item.operator_managed === true && item.wake_on_task === true
      if (readiness !== 'ready' && !wake) reasons.push('就绪状态未确认')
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
      if (!image && !seconds) reasons.push('缺少可用时长')
      result.push({
        provider: text(entry.provider) || text(item.provider) || text(item.channel_name) || text(item.channel) || path,
        path, model, label: text(entry.display_name) || model, mode, readiness,
        aspectRatios: options('aspect_ratios', 'aspect_ratio'),
        resolutions: options('resolutions', 'resolution'),
        qualityProfiles: options('quality_profiles', 'quality_profile'),
        seconds, referenceCount: references, personalBlockers: reasons
      })
    }
  }
  return result
}
