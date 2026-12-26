type Row = Record<string, unknown>
type Call = (name: string, args: Row, projectID?: string) => Promise<unknown>
type Space = { state: 'absent' | 'preparing' } | { state: 'ready'; projectID: string }
type Medium = 'image' | 'video'
interface MossSelection {
  projectID: string
  taskID: string
  sha256: string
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
  throw new Error('无法确认当前创作项目')
}

export function creationSpaceClient(call: Call, listTools: () => Promise<unknown[]>) {
  return {
    lookup: () => resolve(call, 'lookup'),
    // Called only after explicit upload or generation, not on page load/preflight.
    async beginWrite(): Promise<string> {
      const space = await resolve(call, 'ensure')
      if (space.state !== 'ready') throw new Error('当前创作项目尚未就绪')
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
        throw new Error('无法核对作品记录')
      }
      return { ...space, tasks: reply.tasks.map(record), total: reply.total }
    },
    async importMossReference(input: MossSelection) {
      const selection = { ...input }
      const tools = await listTools()
      requireHandoff(tools, 'image.archive_for_video', ['project_id', 'task_id', 'expected_sha256'])
      const space = await resolve(call, 'lookup')
      if (space.state !== 'ready' || space.projectID !== selection.projectID) throw new Error('图片不在当前创作项目')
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

// Image authorizes the task and verifies the selected MOSS digest before returning its fixed version.
async function importMoss(call: Call, { projectID, taskID, sha256 }: MossSelection) {
  if (!/^imgtask-[0-9a-f]{16}$/.test(taskID) || !/^[0-9a-f]{64}$/.test(sha256)) throw new Error('图片来源无效')
  const archive = record(await call('image.archive_for_video', {
    project_id: projectID, task_id: taskID, expected_sha256: sha256
  }, projectID))
  const fixed = archive.artifact_id
  if (Object.keys(archive).some(key => !['status', 'artifact_id', 'sha256', 'size', 'media_type'].includes(key)) ||
      archive.status !== 'archived' || archive.sha256 !== sha256 || typeof fixed !== 'string' ||
      !fixed.startsWith('vfa1_') || !projectIDPattern.test(fixed.slice(5)) ||
      typeof archive.size !== 'number' || !Number.isSafeInteger(archive.size) || archive.size < 1 ||
      archive.size > 32 * 1024 * 1024 || typeof archive.media_type !== 'string' ||
      !['image/png','image/jpeg','image/webp'].includes(archive.media_type)) {
    throw new Error('图片归档回执不一致')
  }
  return { projectID, artifactID: fixed, sha256 }
}
