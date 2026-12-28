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

export type ImageReference = { source: 'picked'; handle: string } |
  { source: 'history'; taskId: string; index: number; sha256: string }

function imageReference(input: unknown): ImageReference {
  const ref = record(input)
  if (ref.source === 'picked') {
    fields(ref, ['source','handle'])
    if (typeof ref.handle === 'string' && /^[0-9a-f-]{36}$/.test(ref.handle)) return { source:'picked', handle:ref.handle }
  } else if (ref.source === 'history') {
    fields(ref, ['source','taskId','index','sha256'])
    if (typeof ref.taskId === 'string' && /^imgtask-[a-f0-9]{16}$/.test(ref.taskId) &&
        Number.isSafeInteger(ref.index) && Number(ref.index) >= 0 && typeof ref.sha256 === 'string' && /^[a-f0-9]{64}$/.test(ref.sha256)) {
      return { source:'history', taskId:ref.taskId, index:Number(ref.index), sha256:ref.sha256 }
    }
  }
  throw Error('INVALID_REFERENCE')
}

export function creationInput(medium: Medium, input: Row, catalog: CreationCandidate[], projectReference?:string, guideVersion?:string, maskVersion?:string) {
  const image = medium === 'image'
  const candidates = catalog.filter(c => c.path === input.path && c.model === input.model)
  const options = candidates.filter(c => c.revision === input.revision)
  if (candidates.length && !options.length) throw new Error('CREATION_OPTIONS_CHANGED')
  const option = options[0]
  if (options.length !== 1 || option.personalBlockers.length) throw new Error('CREATION_UNAVAILABLE')
  if (maskVersion || input.inpaint !== undefined) {
    fields(input, ['action','intentId','revision','prompt','model','path','inpaint'])
    if (!image || !option.inpaint || input.inpaint !== true || !maskVersion || !guideVersion || !projectReference ||
        new Set([projectReference,guideVersion,maskVersion]).size !== 3 ||
        typeof input.prompt !== 'string' || !input.prompt.trim() ||
        Array.from(input.prompt).length > Math.min(5000,option.promptLimit || 2000)) throw Error('INPAINT_UNAVAILABLE')
    return {args:{engine:option.path,model:option.model,prompt:input.prompt,wait_seconds:0},channel:option.channel,editing:true}
  }
  const editing = image && input.edit === true
  if (image && input.edit !== undefined && (!editing || !option.edit)) throw Error('EDIT_UNAVAILABLE')
  const inherit = editing && option.edit?.inheritAspect
  const mj = image && option.path === 'midjourney'
  fields(input, ['action', 'intentId', 'revision', 'prompt', 'model', 'path', 'aspectRatio', 'reference', ...(image ? ['edit','references'] : []),
    ...(!mj && option.resolutions.length ? ['resolution'] : []),
    ...(!image ? ['durationSeconds', ...(option.qualityProfiles.length ? ['qualityProfile'] : [])] : [])])
  if (typeof input.prompt !== 'string' || !input.prompt.trim()) throw new Error('PROMPT_REQUIRED')
  if (Array.from(input.prompt).length > Math.min(5000, option.promptLimit || 2000)) throw new Error('PROMPT_TOO_LONG')
  const args: Row = {
    model: option.model, prompt: input.prompt,
    ...(inherit ? {} : {aspect_ratio: selected(input.aspectRatio, option.aspectRatios)})
  }
  if (image) {
    if (inherit && input.aspectRatio !== undefined) throw Error('INHERITED_ASPECT')
    if (editing && option.edit?.scene) args.moss_mode = 'edit'
    args.engine = option.path
    if (mj) {
      if (option.nativeCandidates !== 4) throw new Error('NATIVE_CANDIDATES_REQUIRED')
      args.speed = 'relax'
    } else if (option.resolutions.length) {
      args.resolution = selected(input.resolution, option.resolutions)
    }
    args.wait_seconds = 0
  } else {
    const seconds = input.durationSeconds
    if (!option.seconds || typeof seconds !== 'number' || !Number.isSafeInteger(seconds) ||
        seconds < option.seconds.minimum || seconds > option.seconds.maximum ||
        (option.durations && !option.durations.includes(seconds))) throw new Error('INVALID_DURATION')
    args.route = option.path
    args.duration_seconds = seconds
    if (option.qualityProfiles.length) args.quality_profile = selected(input.qualityProfile, option.qualityProfiles)
    if (option.resolutions.length && option.channel) {
      const resolution = selected(input.resolution, option.resolutions)
      if (!option.fixedResolution) args.resolution = resolution
    }
    args.mode = option.mode
  }
  if (guideVersion && (!image || !projectReference || projectReference === guideVersion ||
      (editing ? option.edit?.max ?? 0 : option.maxImages ?? 0) < 2)) throw Error('INVALID_REFERENCE_COUNT')
  if(projectReference){
    if(input.reference!==undefined||input.references!==undefined||
      (editing ? !option.edit?.max : image ? !(option.maxImages || option.acceptsUpload) : option.mode==='text_to_video'||option.referenceCount!==1)) throw Error('INVALID_REFERENCE')
    return {args,channel:option.channel,...(editing ? {editing:true} : {})}
  }
  if (!image && option.mode === 'text_to_video') {
    if (input.reference !== undefined) throw new Error('INVALID_REFERENCE')
    return { args, channel: option.channel }
  }
  if (image && (editing || input.references !== undefined)) {
    const max = editing ? option.edit!.max : option.maxImages ?? 0
    if (input.reference !== undefined || !Array.isArray(input.references) || !input.references.length ||
        input.references.length > max) throw Error('INVALID_REFERENCE_COUNT')
    const images = input.references.map(imageReference)
    if (new Set(images.map(r => r.source === 'picked' ? r.handle : r.sha256)).size !== images.length) throw Error('DUPLICATE_REFERENCE')
    return { args, images, editing }
  }
  if (input.reference === undefined && image) return { args }
  const ref = record(input.reference)
  if (!option.acceptsUpload && (image || ref.source !== 'moss' || option.referenceCount !== 1)) throw new Error('INVALID_REFERENCE')
  if (ref.source === 'upload' && option.acceptsUpload) {
    fields(ref, ['source'])
    return { args, upload: true, channel: option.channel }
  }
  if (!image && ref.source === 'picked') {
    const image = imageReference(ref)
    if (image.source === 'picked') return { args, picked: image.handle, channel: option.channel }
  }
  if (!image && ref.source === 'moss') {
    fields(ref, ['source', 'taskId', 'sha256'])
    if (typeof ref.taskId === 'string' && /^imgtask-[a-f0-9]{16}$/.test(ref.taskId) &&
        typeof ref.sha256 === 'string' && /^[a-f0-9]{64}$/.test(ref.sha256)) {
      return { args, channel: option.channel, moss: { taskID: ref.taskId, sha256: ref.sha256 } }
    }
  }
  throw new Error('INVALID_REFERENCE')
}

// Channel preflight uses the organization's account. No local GPU assumptions.
export function verifiedChannel(value: unknown, args: Row) {
  const reply = record(value)
  if (reply.isError || reply.error || reply.status !== 'validated' || reply.can_submit !== true ||
      typeof reply.input_digest !== 'string' || !/^sha256:[a-f0-9]{64}$/.test(reply.input_digest) ||
      (reply.route !== undefined && reply.route !== args.route) ||
      (reply.model !== undefined && reply.model !== args.model)) throw Error('PREFLIGHT_DENIED')
  // fal binds its normalized payload in the price receipt, without resolved_output.
  if (args.route === 'fal' && reply.route === args.route && reply.model === args.model) return
  const output = record(reply.resolved_output)
  if (output.mode !== args.mode || output.duration_seconds !== args.duration_seconds ||
      output.aspect_ratio !== args.aspect_ratio || (output.model !== undefined && output.model !== args.model) ||
      (args.resolution !== undefined && output.resolution !== args.resolution)) throw Error('PREFLIGHT_MISMATCH')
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
