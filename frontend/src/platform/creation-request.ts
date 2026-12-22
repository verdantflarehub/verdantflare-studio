import type { CreationCandidate } from './creation-catalog'

export type Medium = 'image' | 'video'
export type Row = Record<string, unknown>

export function record(value: unknown): Row {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('INVALID_CREATION_DATA')
  return value as Row
}

export function fields(row: Row, allowed: string[]) {
  if (Object.keys(row).some(k => !allowed.includes(k))) throw new Error('INVALID_CREATION_FIELD')
}

export function selected(value: unknown, options: string[]) {
  if (typeof value !== 'string' || !value || !options.includes(value)) throw new Error('UNSUPPORTED_CREATION_OPTION')
  return value
}

export function supported(medium: Medium, option: CreationCandidate) {
  if (medium === 'image' && option.path === 'midjourney') {
    return ['midjourney-v9', 'midjourney-v8.2', 'midjourney-niji-8'].includes(option.model) &&
      option.mode === 'generate' && option.nativeCandidates === 4 && option.budgetUnit === 'gpu_minutes'
  }
  return medium === 'image'
    ? option.path === 'moss-image' && option.model === 'moss-image-sft-int8-convrot' && option.mode === 'generate'
    : ['h3-fasth3', 'h3-singularity'].includes(option.path) &&
      option.model === 'minimax-h3-ref2va' && option.mode === 'reference_to_video'
}

export function creationInput(medium: Medium, input: Row, catalog: CreationCandidate[]) {
  const image = medium === 'image'
  const mj = image && input.path === 'midjourney'
  fields(input, ['action', 'intentId', 'revision', 'prompt', 'model', 'path', 'aspectRatio', 'reference',
    ...(mj ? ['budgetLimit'] : image ? ['resolution'] : ['durationSeconds', 'qualityProfile'])])
  const options = catalog.filter(c => c.path === input.path && c.model === input.model)
  const option = options[0]
  if (options.length !== 1 || option.personalBlockers.length || !supported(medium, option)) {
    throw new Error('CREATION_UNAVAILABLE')
  }
  if (input.revision !== undefined && input.revision !== option.revision) throw new Error('CREATION_OPTIONS_CHANGED')
  if (typeof input.prompt !== 'string' || !input.prompt.trim()) throw new Error('PROMPT_REQUIRED')
  if (option.promptLimit && input.prompt.length > option.promptLimit) throw new Error('PROMPT_TOO_LONG')
  const args: Row = {
    model: option.model, prompt: input.prompt, aspect_ratio: selected(input.aspectRatio, option.aspectRatios)
  }
  if (image) {
    args.engine = option.path
    if (mj) {
      if (typeof input.budgetLimit !== 'string' || !/^(0|[1-9][0-9]{0,4})(\.[0-9]{1,4})?$/.test(input.budgetLimit) ||
          Number(input.budgetLimit) <= 0) throw new Error('GPU_MINUTE_LIMIT_REQUIRED')
      args.budget_limit = input.budgetLimit
      args.budget_unit = 'gpu_minutes'
      args.speed = 'relax'
    } else {
      args.resolution = selected(input.resolution, option.resolutions)
    }
    args.wait_seconds = 0
  } else {
    const seconds = input.durationSeconds
    if (!option.seconds || typeof seconds !== 'number' || !Number.isSafeInteger(seconds) ||
        seconds < option.seconds.minimum || seconds > option.seconds.maximum) throw new Error('INVALID_DURATION')
    args.route = option.path
    args.duration_seconds = seconds
    args.quality_profile = selected(input.qualityProfile, option.qualityProfiles)
    args.mode = option.mode
  }
  if (input.reference === undefined && image) return { args }
  const ref = record(input.reference)
  if (ref.source === 'upload' && option.acceptsUpload) {
    fields(ref, ['source'])
    return { args, upload: true }
  }
  if (!image && ref.source === 'moss') {
    fields(ref, ['source', 'taskId', 'sha256'])
    if (typeof ref.taskId === 'string' && /^imgtask-[a-f0-9]{16}$/.test(ref.taskId) &&
        typeof ref.sha256 === 'string' && /^[a-f0-9]{64}$/.test(ref.sha256)) {
      return { args, moss: { taskID: ref.taskId, sha256: ref.sha256 } }
    }
  }
  throw new Error('INVALID_REFERENCE')
}

export function verifiedOutput(value: unknown, args: Row, artifact: string) {
  const reply = record(value)
  const output = record(reply.resolved_output)
  const refs = reply.reference_mapping
  const ref = Array.isArray(refs) && refs.length === 1 ? record(refs[0]) : {}
  const { width, height, frames, fps, video_duration_seconds: duration } = output
  if (reply.isError || reply.error || reply.status !== 'validated' ||
    reply.operator_app_id !== 'video-engine-cluster' || reply.wake_on_task !== true || reply.submission_lookup !== true ||
    typeof reply.input_digest !== 'string' || !/^sha256:[a-f0-9]{64}$/.test(reply.input_digest) ||
    reply.prompt !== String(args.prompt).trim() || ref.artifact_id !== artifact || ref.role !== 'images' ||
    ref.tag !== '<Picture 1>' || output.requested_aspect_ratio !== args.aspect_ratio ||
    output.requested_seconds !== args.duration_seconds || fps !== 24 ||
    ![width, height, frames].every(v => Number.isSafeInteger(v) && Number(v) > 0) ||
    Number(frames) % 17 !== 5 || duration !== Number(frames) / fps ||
    Number(duration) < Number(args.duration_seconds) || Number(duration) >= Number(args.duration_seconds) + 17 / fps) {
    throw new Error('PREFLIGHT_MISMATCH')
  }
  return { width, height, frames, fps, duration }
}
