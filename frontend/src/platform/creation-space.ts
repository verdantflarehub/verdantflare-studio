type Row = Record<string, unknown>
type Call = (name: string, args: Row, projectID?: string) => Promise<unknown>
type Space = { state: 'absent' | 'preparing' } | { state: 'ready'; projectID: string }
type Medium = 'image' | 'video'
interface MossSelection {
  projectID: string
  taskID: string
  sha256: string
  importKey: string
}
const projectIDPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/

function record(value: unknown): Row {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('无法核对工具回执')
  return value as Row
}

// No cached project across account changes; the server chooses the owner and project.
async function resolve(call: Call, action: 'lookup' | 'ensure'): Promise<Space> {
  const reply = record(await call('project.creation_space', { action }))
  if (!reply.isError && !reply.error) {
    if (reply.state === 'ready' && typeof reply.project_id === 'string' && projectIDPattern.test(reply.project_id)) {
      return { state: 'ready', projectID: reply.project_id }
    }
    if (action === 'lookup' && !('project_id' in reply) && (reply.state === 'absent' || reply.state === 'preparing')) {
      return { state: reply.state }
    }
  }
  throw new Error('无法确认个人创作空间')
}

export function creationSpaceClient(call: Call, listTools: () => Promise<unknown[]>) {
  return {
    lookup: () => resolve(call, 'lookup'),
    // Called only after explicit upload or generation, not on page load/preflight.
    async beginWrite(): Promise<string> {
      const space = await resolve(call, 'ensure')
      if (space.state !== 'ready') throw new Error('个人创作空间尚未就绪')
      return space.projectID
    },
    async history(medium: Medium, offset = 0, limit = 20) {
      if (!['image', 'video'].includes(medium) || !Number.isSafeInteger(offset) || offset < 0 ||
        !Number.isSafeInteger(limit) || limit < 1 || limit > 50) throw new Error('历史查询参数无效')
      const space = await resolve(call, 'lookup')
      if (space.state !== 'ready') return space
      const { projectID } = space
      const reply = record(await call(medium + '.list', { project_id: projectID, offset, limit }, projectID))
      if (reply.isError || reply.error || !Array.isArray(reply.tasks) || reply.tasks.length > limit ||
        reply.tasks.some(task => record(task).project_id !== projectID) ||
        typeof reply.total !== 'number' || !Number.isSafeInteger(reply.total) || reply.total < reply.tasks.length) {
        throw new Error('无法核对个人创作历史')
      }
      return { ...space, tasks: reply.tasks.map(record), total: reply.total }
    },
    async importMossReference(input: MossSelection) {
      const selection = { ...input }
      const tools = await listTools()
      requireHandoff(tools, 'image.archive_for_video', ['project_id', 'task_id', 'expected_sha256'])
      requireHandoff(tools, 'video.import_prepare', [
        'project_id', 'idempotency_key', 'filename', 'size', 'sha256', 'purpose', 'image_task_id', 'source_content_ref'
      ])
      const space = await resolve(call, 'lookup')
      if (space.state !== 'ready' || space.projectID !== selection.projectID) throw new Error('图片不在当前个人创作空间')
      return importMoss(call, selection)
    }
  }
}

function requireHandoff(tools: unknown[], name: string, fields: string[]) {
  const matches = tools.map(record).filter(tool => tool.name === name)
  if (matches.length !== 1) throw new Error('图片交接工具不可用：' + name)
  const schema = record(matches[0].inputSchema)
  const props = record(schema.properties)
  if (!fields.every(key => Object.hasOwn(props, key)) ||
    (schema.required !== undefined && (!Array.isArray(schema.required) ||
      schema.required.some(key => !fields.includes(key))))) throw new Error('图片交接契约不兼容：' + name)
}

// The Director integration owns all byte transfer. Never fall back to a browser URL,
// a local artifact ID, chunked upload or an unverified import.
async function importMoss(call: Call, { projectID, taskID, sha256, importKey }: MossSelection) {
  if (!/^imgtask-[0-9a-f]{16}$/.test(taskID) || !/^[0-9a-f]{64}$/.test(sha256) ||
    !importKey.trim() || importKey.length > 128) throw new Error('图片来源或导入键无效')
  const archive = record(await call('image.archive_for_video', {
    project_id: projectID, task_id: taskID, expected_sha256: sha256
  }, projectID))
  const keys = ['store_id', 'artifact_id', 'version_id']
  const source = record(archive.source_content_ref)
  if (archive.isError || archive.error || archive.status !== 'archived' || archive.project_id !== projectID ||
    archive.image_task_id !== taskID || archive.sha256 !== sha256 || typeof archive.filename !== 'string' ||
    !archive.filename || typeof archive.size !== 'number' || !Number.isSafeInteger(archive.size) || archive.size < 1 ||
    Object.keys(source).length !== keys.length ||
    keys.some(key => typeof source[key] !== 'string' || !projectIDPattern.test(source[key]))) {
    throw new Error('图片归档回执不一致')
  }
  const receipt = record(await call('video.import_prepare', {
    project_id: projectID, idempotency_key: importKey, purpose: 'reference', filename: archive.filename,
    size: archive.size, sha256, source_content_ref: source, image_task_id: taskID
  }, projectID))
  const pinned = record(receipt.source_content_ref)
  if (receipt.isError || receipt.error || receipt.status !== 'committed' ||
    receipt.source_verification !== 'station_artifact' || receipt.project_id !== projectID ||
    receipt.image_task_id !== taskID || receipt.purpose !== 'reference' || receipt.sha256 !== sha256 ||
    receipt.size !== archive.size || keys.some(key => pinned[key] !== source[key]) ||
    typeof receipt.import_id !== 'string' || !/^imp_[0-9a-f]{32}$/.test(receipt.import_id)) {
    throw new Error('视频参考图未通过来源核验')
  }
  const artifact = record(receipt.artifact)
  if (artifact.project_id !== projectID || artifact.operation !== 'video.import' ||
    artifact.sha256 !== sha256 || artifact.size !== archive.size || artifact.filename !== archive.filename ||
    typeof artifact.artifact_id !== 'string' || !/^art_[0-9a-f]{32}$/.test(artifact.artifact_id) ||
    artifact.artifact_id === archive.image_artifact_id) throw new Error('视频参考文件不匹配')
  return { projectID, importID: receipt.import_id, artifactID: artifact.artifact_id, sha256 }
}
