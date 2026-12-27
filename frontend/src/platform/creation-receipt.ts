import { record, type Medium, type Row } from './creation-request.ts'

const states = new Set(['pending', 'accepted', 'queued', 'waiting', 'warming', 'running', 'processing',
  'collecting', 'completed', 'succeeded', 'failed', 'canceled', 'cancelled', 'canceling', 'cancelling', 'partial'])

export function validTask(medium: Medium, id: unknown): id is string {
  return typeof id === 'string' && (medium === 'image'
    ? /^imgtask-[a-f0-9]{16}$/.test(id)
    : /^(video_task_[a-f0-9]{32}|vec-[0-9]{14}-[0-9]{4,})$/.test(id))
}

// Only the minimum display fields cross the Dashboard boundary.
export function receipt(medium: Medium, row: Row, project: string, expected?: string) {
  const taskId = row.task_id
  if (row.isError || !validTask(medium, taskId) || (expected && taskId !== expected) ||
    (row.project_id !== undefined && row.project_id !== project) ||
    (row.video_task_id !== undefined && row.video_task_id !== taskId) ||
    typeof row.status !== 'string' || !states.has(row.status) || (row.error && row.status !== 'failed')) {
    throw new Error('INVALID_CREATION_RECEIPT')
  }
  return {
    taskId, status: row.status,
    cancelPending: row.cancel_requested === true || row.cancel_pending === true
  }
}

export const fixedID = /^vfa1_[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/

function artifact(medium: Medium, id: unknown, sha: unknown) {
  if (typeof id !== 'string' || (!fixedID.test(id) && !(medium === 'image' && /^art-[0-9a-f]{16}$/.test(id))) ||
      typeof sha !== 'string' || !/^[a-f0-9]{64}$/.test(sha)) {
    throw new Error('UNVERIFIED_ARTIFACT')
  }
  return { artifactId: id, sha256: sha }
}

export function resultSummary(medium: Medium, row: Row, project: string, taskId: string) {
  if (row.isError || row.error || row.task_id !== taskId || row.project_id !== project) throw new Error('RESULT_MISMATCH')
  if (medium === 'image') {
    if (!Array.isArray(row.outputs) || !row.outputs.length || row.received_count !== row.outputs.length) {
      throw new Error('MISSING_OUTPUTS')
    }
    const outputs = row.outputs.map((entry: unknown) => {
      const item = record(entry)
      if (!Number.isSafeInteger(item.index) || Number(item.index) < 0 ||
          !Number.isSafeInteger(item.size_bytes) || Number(item.size_bytes) < 1) throw new Error('INVALID_OUTPUT')
      if (item.station_receipt !== undefined && record(item.station_receipt).artifact_id !== item.artifact_id) {
        throw new Error('RESULT_MISMATCH')
      }
      return { ...artifact(medium, item.artifact_id, item.sha256), index: item.index, bytes: item.size_bytes }
    })
    if (outputs[0].artifactId !== row.artifact_id || outputs[0].sha256 !== row.sha256 ||
        new Set(outputs.map(o => o.index)).size !== outputs.length ||
        new Set(outputs.map(o => o.artifactId)).size !== outputs.length) throw new Error('AMBIGUOUS_OUTPUT')
    return { taskId, outputs }
  }
  if (row.status !== 'succeeded') throw new Error('VIDEO_NOT_READY')
  if ((row.video_task_id !== undefined && row.video_task_id !== taskId) ||
      (row.output_artifact_id !== undefined && row.output_artifact_id !== row.artifact_id)) throw Error('RESULT_MISMATCH')
  const media = record(row.media)
  if ((row.output_sha256 !== undefined && row.output_sha256 !== media.sha256) ||
      !Number.isSafeInteger(media.size) || Number(media.size) < 1 ||
      (media.mime !== 'video/mp4' && media.mime !== 'video/webm')) throw Error('RESULT_MISMATCH')
  const output = artifact(medium, row.artifact_id, media.sha256)
  if (media.duration_ms === undefined) return { taskId, outputs: [output] }
  if (!Number.isSafeInteger(media.duration_ms) || Number(media.duration_ms) < 1) throw Error('INVALID_DURATION')
  return { taskId, outputs: [{ ...output, duration: Number(media.duration_ms) / 1000 }] }
}

// Some providers archive task outputs under a generation order. Only
// forward the order paired with this verified Project result, never input.
export function projectResult(medium: Medium, row: Row, project: string, taskId: string) {
  const result = resultSummary(medium, row, project, taskId)
  if (!validTask(medium, taskId) || result.outputs.some(o => !fixedID.test(o.artifactId))) {
    throw Error('UNVERIFIED_ARTIFACT')
  }
  const orderId = row.order_id
  if (orderId == null || orderId === '') return result
  const format = medium === 'image' ? /^image_order_[0-9a-f]{32}$/ : /^video_order_[0-9a-f]{32}$/
  if (typeof orderId !== 'string' || !format.test(orderId)) {
    throw Error('INVALID_GENERATION_ORDER')
  }
  return { ...result, orderId }
}

export function mossOutput(row: Row, project: string, task: string) {
  const { outputs } = resultSummary('image', row, project, task)
  const first = outputs[0]
  if (row.status !== 'completed' || row.engine !== 'moss-image' || outputs.length !== 1 ||
      !('index' in first) || first.index !== 0 || !fixedID.test(first.artifactId)) throw Error('REFERENCE_MISMATCH')
  return first
}
