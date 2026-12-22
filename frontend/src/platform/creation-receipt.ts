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

function artifact(medium: Medium, id: unknown, sha: unknown) {
  const pattern = medium === 'image' ? /^art-[0-9a-f]{16}$/ : /^art_[0-9a-f]{32}$/
  if (typeof id !== 'string' || !pattern.test(id) || typeof sha !== 'string' || !/^[a-f0-9]{64}$/.test(sha)) {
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
      return { ...artifact(medium, item.artifact_id, item.sha256), index: item.index, bytes: item.size_bytes }
    })
    if (outputs[0].artifactId !== row.artifact_id || outputs[0].sha256 !== row.sha256 ||
        new Set(outputs.map(o => o.index)).size !== outputs.length ||
        new Set(outputs.map(o => o.artifactId)).size !== outputs.length) throw new Error('AMBIGUOUS_OUTPUT')
    return { taskId, outputs }
  }
  if (row.status !== 'succeeded' || row.video_task_id !== taskId) throw new Error('VIDEO_NOT_READY')
  const media = record(row.media)
  if (media.sha256 && row.output_sha256 && row.output_sha256 !== media.sha256) throw new Error('RESULT_MISMATCH')
  const output = artifact(medium, row.artifact_id, row.output_sha256 ?? media.sha256)
  const duration = media.duration_seconds ?? media.video_duration_seconds
  if (typeof duration !== 'number' || !Number.isFinite(duration) || duration <= 0) throw new Error('INVALID_DURATION')
  return { taskId, outputs: [{ ...output, duration }] }
}
