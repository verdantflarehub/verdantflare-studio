import { fields, record, type Row } from './creation-request.ts'
import { resultSummary, validTask } from './creation-receipt.ts'
import type { creationSpaceClient } from './creation-space'
import type { AppContext } from '../app-dashboard/types'

type Transfer = {
  id: string; owner: string; sender: string; receiver?: string; project: string
  taskId: string; sha256: string; filter: string; until: number
}
type Deps = {
  context: AppContext
  space: ReturnType<typeof creationSpaceClient>
  call: (tool: string, args: Row, project: string) => Promise<unknown>
  thumbnail: (id: string, project: string, sha: string) => Promise<string>
}

export function mossImportKey(task: string, sha: string) { return 'vf-moss-' + task + '-' + sha }

// One transient selection per tab. Neither the identifier nor the thumbnail
// is authority to read a project or import an artifact.
export function imageTransfer(now = Date.now) {
  let pending: Transfer | undefined
  let back: Transfer | undefined
  let sequence = 0
  return async function handle(input: Row, { context: c, space, call, thumbnail }: Deps) {
    const identity = [c.stationId,c.organizationId,c.userId,c.contextRevision]
    if (!identity.every(Boolean) || !c.installationId) throw Error('CONTEXT_CHANGED')
    const owner = JSON.stringify(identity)
    const source = c.appId === 'image-mcp'
    const action = input.action
    if (source && action === 'offerVideo') {
      fields(input,['action','taskId','index','sha256','filter'])
      const {taskId,index,sha256,filter} = input
      if (!validTask('image',taskId) || index !== 0 || typeof sha256 !== 'string' ||
          !/^[0-9a-f]{64}$/.test(sha256) || typeof filter !== 'string' ||
          !['','已完成','已停止','进行中'].includes(filter)) throw Error('INVALID_REFERENCE')
      const current = ++sequence
      pending = back = undefined
      const state = await space.lookup()
      if (state.state !== 'ready') throw Error('REFERENCE_UNAVAILABLE')
      const project = state.projectID
      await verify(taskId,project,sha256)
      if (current !== sequence) throw Error('REFERENCE_EXPIRED')
      const id = crypto.randomUUID()
      pending = back = { id, owner, sender:c.installationId, project, taskId, sha256, filter, until:now()+120_000 }
      return { id }
    }
    if (source && action === 'resumeImage') {
      fields(input,['action'])
      const item = back
      back = pending = undefined
      sequence++
      if (!item || item.owner !== owner || item.sender !== c.installationId || item.until <= now()) return null
      const state = await space.lookup()
      if (state.state !== 'ready' || state.projectID !== item.project) return null
      return {taskId:item.taskId, sha256:item.sha256, filter:item.filter}
    }
    const item = pending
    if (action === 'pendingImage') {
      fields(input,['action'])
      if (!item || item.until <= now() || item.owner !== owner) return null
    } else {
      fields(input,['action','id'])
      if (!item || item.id !== input.id) throw Error('REFERENCE_EXPIRED')
    }
    if (!item || item.owner !== owner || item.until <= now() ||
        (source ? item.sender !== c.installationId : c.appId !== 'video-mcp' ||
          (item.receiver && item.receiver !== c.installationId))) throw Error('REFERENCE_EXPIRED')
    if (action === 'dismissImage') {
      pending = undefined
      if (source) back = undefined
      return null
    }
    if (source) throw Error('INVALID_CREATION_ACTION')
    const {id,taskId,project,sha256} = item
    const state = await space.lookup()
    if (state.state !== 'ready' || state.projectID !== project) throw Error('CREATION_SPACE_CHANGED')
    if (action === 'pendingImage') {
      const output = await verify(taskId,project,sha256)
      const preview = await thumbnail(output.artifactId,project,sha256)
      if (pending !== item || item.until <= now() || item.receiver) return null
      item.receiver = c.installationId
      return {id,taskId,thumbnail:preview}
    }
    if (action !== 'acceptImage' || item.receiver !== c.installationId ||
        pending !== item || item.until <= now()) throw Error('REFERENCE_EXPIRED')
    pending = undefined
    // The existing Director path checks the exact archive version, actor, ACL
    // and digest at both ends. A later explicit submit reuses this import key.
    await space.importMossReference({projectID:project,taskID:taskId,sha256,importKey:mossImportKey(taskId,sha256)})
    if (back !== item || item.until <= now()) throw Error('REFERENCE_EXPIRED')
    return {source:'moss',taskId,sha256}

    async function verify(taskId: string, project: string, sha: string) {
      const row = record(await call('image.result',{task_id:taskId},project))
      const { outputs } = resultSummary('image',row,project,taskId)
      if (record(row.metadata).engine !== 'moss-image' || outputs.length !== 1 ||
          !('index' in outputs[0]) || outputs[0].index !== 0 || outputs[0].sha256 !== sha) throw Error('REFERENCE_MISMATCH')
      return outputs[0]
    }
  }
}
