import { handleMockRequest } from '../mocks'
import { isMockEnabled } from '../mocks/config'
import { readCreationCatalog } from './creation-catalog'
import { creationSpaceClient } from './creation-space'
import { runCreation, stoppedChannel, ChannelNotAdmitted } from './creation-flow'
import { digest, referenceThumbnail } from './creation-reference'
import { imageTransfer } from './creation-transfer'
import { record } from './creation-request'
import { runMusicCreation } from './creation-music'
import { runSpeechCreation } from './creation-speech'
import { creationGallery } from './creation-gallery'
import type { AppContext, Json } from '../app-dashboard/types'

interface MCPError {
  code?: number
  message?: string
}

interface MCPEnvelope<T> {
  result?: T
  error?: MCPError
}

interface MCPToolResult<T> {
  structuredContent?: T
  isError?: boolean
  content?: Array<{ type?: string; text?: string }>
}

interface DesktopMCPResult {
  status: number
  data: unknown
  request_id: string
}

export class MCPRequestError extends Error {
  readonly status: number
  readonly code?: number

  constructor(message: string, status: number, code?: number) {
    super(message)
    this.name = 'MCPRequestError'
    this.status = status
    this.code = code
  }
}

function requestID(): string {
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  const now = BigInt(Date.now())
  bytes[0] = Number((now >> 40n) & 0xffn)
  bytes[1] = Number((now >> 32n) & 0xffn)
  bytes[2] = Number((now >> 24n) & 0xffn)
  bytes[3] = Number((now >> 16n) & 0xffn)
  bytes[4] = Number((now >> 8n) & 0xffn)
  bytes[5] = Number(now & 0xffn)
  bytes[6] = (bytes[6] & 0x0f) | 0x70
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

/** Create a UUIDv7 for a business idempotency key. */
export function uuidv7(): string {
  return requestID()
}

/** Full discovery is a Web operation. Do not leak mock or desktop calls to Web. */
async function listWebMCPTools(): Promise<unknown[]> {
  if (isMockEnabled() || new URLSearchParams(location.search).get('host') === 'desktop') {
    throw new MCPRequestError('Full Studio tool catalog is unavailable on this host', 503)
  }
  const response = await fetch('/mcp', {
    method: 'POST',
    credentials: 'same-origin',
    cache: 'no-store',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-VF-MCP-Tool-Catalog': 'full' },
    body: JSON.stringify({ jsonrpc: '2.0', id: requestID(), method: 'tools/list', params: {} })
  })
  const result = await readResult<{ tools: unknown[] }>(response)
  if (!Array.isArray(result?.tools)) throw new MCPRequestError('Invalid Studio tool catalog', response.status)
  return result.tools
}

export function loadCreationCatalog(medium: 'image' | 'video') {
  return readCreationCatalog(medium, listWebMCPTools, callTool)
}

export const personalCreation = creationSpaceClient(callTool, listWebMCPTools)
const transfer = imageTransfer()

export async function callDashboardCreation(name: 'image.creation' | 'video.creation' | 'speech.creation' | 'music.creation', input: Json,
  context: AppContext, signal: AbortSignal, authorize: () => Promise<void>, pick: () => Promise<File>,
  pickedImages?: Map<string, File>): Promise<Json> {
  const medium = name === 'image.creation' ? 'image' : name === 'video.creation' ? 'video' : name === 'music.creation' ? 'music' : 'speech'
  function active() {
    if (signal.aborted || isMockEnabled() || context.appId !== medium + '-mcp' ||
        new URLSearchParams(location.search).get('host') === 'desktop') throw new Error('CAPABILITY_DENIED')
  }
  active()
  const submission = record(input)
  const publish = submission.action === 'submit' && submission.share === true
  if (publish) {
    const { share: _share, ...draft } = submission
    input = draft as Json
  }
  let privateOnly = false
  function forApp(value: unknown): Json {
    const out = privateOnly ? { ...record(value), privateOnly: true } : value
    return JSON.parse(JSON.stringify(out)) as Json
  }
  // Renew/inspect only. Never wrap a write in dashboard recovery/replay.
  const call = async (tool: string, args: Record<string, unknown>, project?: string) => {
    active()
    await authorize()
    active()
    if (publish && ['image.create','image.edit','video.create','music.generate','speech.create'].includes(tool)) {
      const key = args.idempotency_key ?? args.request_id
      if (!project || typeof key !== 'string') throw Error('INVALID_CREATION_INTENT')
      privateOnly = !(await creationGallery(context).register({ key, project }, signal))
      await authorize()
      active()
    }
    const response = await callTool(tool, args, project, signal)
    active()
    return response
  }
  const list = async () => {
    await authorize()
    active()
    return listWebMCPTools()
  }
  const space = creationSpaceClient(call, list)
  if (medium === 'image' || medium === 'video') {
    const body = record(input)
    const actions = medium === 'image' ? ['offerVideo','resumeImage','dismissImage'] : ['pendingImage','acceptImage','dismissImage']
    if (typeof body.action === 'string' && actions.includes(body.action)) {
      await authorize()
      active()
      const result = await transfer(body, {context, call, space, async thumbnail(id, project, sha) {
        await authorize()
        active()
        const res = await fetch('/apps/image/artifacts/' + id + '/content', {
          headers: {'X-Project-Id':project}, credentials:'same-origin', cache:'no-store', redirect:'error', signal
        })
        const max = 20 * 1024 * 1024
        if (!res.ok || Number(res.headers.get('Content-Length')) > max) throw Error('INVALID_REFERENCE')
        const blob = await res.blob()
        if (blob.size > max || await digest(await blob.arrayBuffer()) !== sha) throw Error('REFERENCE_MISMATCH')
        return referenceThumbnail(new File([blob], 'still.png', {type:blob.type}))
      }})
      await authorize()
      active()
      return JSON.parse(JSON.stringify(result)) as Json
    }
  }
  if (medium === 'music') {
    const result = await runMusicCreation(input, {
      space, call, list, storage: localStorage, uuid: uuidv7,
      scope: 'vf.song.v1:' + JSON.stringify([context.stationId, context.organizationId, context.userId, context.installationId]),
      async lock<T>(name: string, op: () => Promise<T>): Promise<T> {
        return navigator.locks.request(name, async () => op())
      }
    })
    await authorize()
    active()
    return forApp(result)
  }
  if (medium === 'speech') {
    const result = await runSpeechCreation(input, {
      space, call, pick, pickedAudio: pickedImages, context, uuid: uuidv7, storage: localStorage,
      async transfer(path, body) {
        await authorize()
        active()
        const response = await fetch(path, {
          credentials: 'same-origin', redirect: 'error', cache: 'no-store', signal,
          ...(body ? { method: 'PUT', body, headers: { 'Content-Type': 'audio/wav' } } : {})
        })
        if (!response.ok) throw new Error('SPEECH_TRANSFER_FAILED')
        return body ? new ArrayBuffer(0) : response.arrayBuffer()
      }
    })
    await authorize()
    active()
    return forApp(result)
  }
  const response = await runCreation(medium, input, {
    context, storage: localStorage, uuid: uuidv7, pick, call, pickedImages,
    async videoFile(id, project) {
      await authorize()
      active()
      if (!/^art_[a-f0-9]{32}$/.test(id)) throw Error('INVALID_REFERENCE')
      const response = await fetch('/apps/video/artifacts/' + id + '/content', {
        headers: {'X-Project-Id':project}, credentials:'same-origin', cache:'no-store', redirect:'error', signal
      })
      const size = Number(response.headers.get('Content-Length'))
      const sha = response.headers.get('ETag')?.replace(/^"([a-f0-9]{64})"$/, '$1')
      if (!response.ok || !Number.isSafeInteger(size) || size < 1 || size > 20*1024*1024 || !sha || !/^[a-f0-9]{64}$/.test(sha)) throw Error('INVALID_REFERENCE')
      const blob = await response.blob()
      const ext = new Map([['image/jpeg','jpg'],['image/png','png'],['image/webp','webp']]).get(blob.type)
      if (!ext || blob.size !== size || await digest(await blob.arrayBuffer()) !== sha) throw Error('REFERENCE_MISMATCH')
      return new File([blob], 'reference.' + ext, {type:blob.type})
    },
    space,
    catalog: type => readCreationCatalog(type, list, call, true),
    async lock<T>(scope: string, op: () => Promise<T>): Promise<T> {
      if (!navigator.locks) throw new Error('RECOVERY_STORAGE_UNAVAILABLE')
      return navigator.locks.request(scope, { ifAvailable: true }, async lock => {
        if (!lock) throw new Error('CREATION_BUSY')
        return op()
      })
    }
  })
  await authorize()
  active()
  return forApp(response)
}

export async function callTool<T>(name: string, arguments_: Record<string, unknown>, projectID?: string, signal?: AbortSignal): Promise<T> {
  const payload = {
    jsonrpc: '2.0',
    id: requestID(),
    method: 'tools/call',
    params: { name, arguments: arguments_ }
  }
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    Accept: 'application/json'
  }
  if (projectID) headers['X-Project-Id'] = projectID

  let response: Response
  if (isMockEnabled()) {
    const mocked = await handleMockRequest({ path: 'mcp', method: 'POST', body: payload })
    if (mocked) response = mocked
    else throw new MCPRequestError('MCP mock route is unavailable', 503)
  } else if (new URLSearchParams(location.search).get('host') === 'desktop') {
    const { Call } = await import('@wailsio/runtime')
    const result = await Call.ByName('github.com/verdantflarehub/verdantflare-studio/internal/transport/desktop.Service.MCPCall', {
      name,
      arguments: arguments_,
      project_id: projectID || ''
    }) as DesktopMCPResult
    const body = typeof result.data === 'string' ? result.data : JSON.stringify(result.data)
    response = new Response(body, {
      status: result.status,
      headers: { 'Content-Type': 'application/json', 'X-Request-ID': result.request_id }
    })
  } else {
    response = await fetch('/mcp', {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      signal,
      headers,
      body: JSON.stringify(payload)
    })
  }

  return readResult<T>(response, name)
}

async function readResult<T>(response: Response, toolName?: string): Promise<T> {
  let envelope: MCPEnvelope<T>
  try {
    envelope = await response.json() as MCPEnvelope<T>
  } catch {
    throw new MCPRequestError('Studio MCP returned an invalid response', response.status)
  }
  if (!response.ok || envelope.error) {
    throw new MCPRequestError(envelope.error?.message || `Studio MCP request failed (${response.status})`, response.status, envelope.error?.code)
  }
  if (envelope.result === undefined) {
    throw new MCPRequestError('Studio MCP response has no result', response.status)
  }
  // Managed downstream services return the standard MCP tool envelope. The
  // Studio page consumes structuredContent as its typed result, while keeping
  // compatibility with older direct-result services during migration.
  const tool = envelope.result as unknown as MCPToolResult<T> | T
  if (tool && typeof tool === 'object' && 'structuredContent' in tool) {
    const wrapped = tool as MCPToolResult<T>
    if (wrapped.isError) {
      if ((toolName === 'image.create' || toolName === 'image.edit') && stoppedChannel(wrapped.structuredContent)) {
        throw new ChannelNotAdmitted('CHANNEL_UNAVAILABLE')
      }
      const details = wrapped.structuredContent as { message?: string } | undefined
      throw new MCPRequestError(details?.message || 'MCP tool request failed', response.status >= 400 ? response.status : 400)
    }
    return wrapped.structuredContent as T
  }
  return envelope.result as T
}
