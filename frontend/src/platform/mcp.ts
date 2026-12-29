import type { ReferenceWriter } from './creation-reference'
import { handleMockRequest } from '../mocks'
import { isMockEnabled } from '../mocks/config'
import { readCreationCatalog } from './creation-catalog'
import { unsupportedMediaQuote } from './creation-budget'
import { creationSpaceClient } from './creation-space'
import { runCreation, stoppedChannel, ChannelNotAdmitted } from './creation-flow'
import { digest, referenceThumbnail } from './creation-reference'
import { imageTransfer } from './creation-transfer'
import { record } from './creation-request'
import { runMusicCreation } from './creation-music'
import { runSpeechCreation, type SpeechPreview } from './creation-speech'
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
export async function listWebMCPTools(): Promise<unknown[]> {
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
  pickedImages?: Map<string, File>, pickImages?: () => Promise<readonly File[]>, writeReference?: ReferenceWriter,
  previewReference?: (project: string, task: string, fixed: string, sha: string, index?: number | {image: number}, speech?: SpeechPreview) => Promise<Blob>): Promise<Json> {
  const medium = name === 'image.creation' ? 'image' : name === 'video.creation' ? 'video' : name === 'music.creation' ? 'music' : 'speech'
  function active() {
    if (signal.aborted || isMockEnabled() || context.appId !== medium + '-mcp' ||
        new URLSearchParams(location.search).get('host') === 'desktop') throw new Error('CAPABILITY_DENIED')
  }
  active()
  // Older dashboards may still send the retired per-task sharing flag.
  if (record(input).action === 'submit' && 'share' in record(input)) {
    const { share: _share, ...draft } = record(input)
    input = draft as Json
  }
  function forApp(value: unknown): Json {
    return JSON.parse(JSON.stringify(value)) as Json
  }
  // Renew/inspect only. Never wrap a write in dashboard recovery/replay.
  const call = async (tool: string, args: Record<string, unknown>, project?: string) => {
    active()
    await authorize()
    active()
    const response = await callTool(tool, args, project, signal)
    active()
    return response
  }
  const list = async () => {
    await authorize()
    active()
    return listWebMCPTools()
  }
  async function imageThumbnail(id: string, project: string, sha: string, task: string) {
    active()
    if (!previewReference || medium !== 'video') throw Error('CAPABILITY_DENIED')
    const blob = await previewReference(project, task, id, sha)
    if (await digest(await blob.arrayBuffer()) !== sha) throw Error('REFERENCE_MISMATCH')
    await authorize()
    active()
    return referenceThumbnail(new File([blob], 'still.png', {type:blob.type}))
  }
  const space = creationSpaceClient(call, list)
  if (medium === 'image' || medium === 'video') {
    const body = record(input)
    const actions = medium === 'image' ? ['offerVideo','resumeImage','dismissImage'] : ['pendingImage','acceptImage','dismissImage']
    if (typeof body.action === 'string' && actions.includes(body.action)) {
      await authorize()
      active()
      const result = await transfer(body, { context, call, space, thumbnail: imageThumbnail })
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
      writeReference,
      async lock<T>(name: string, op: () => Promise<T>): Promise<T> {
        return navigator.locks.request(name, async () => op())
      },
      async preview(project, task, fixed, sha, speech) {
        active()
        if (!previewReference) throw Error('CAPABILITY_DENIED')
        return previewReference(project, task, fixed, sha, undefined, speech)
      }
    })
    await authorize()
    active()
    return forApp(result)
  }
  const response = await runCreation(medium, input, {
    writeReference, context, storage: localStorage, uuid: uuidv7, pick, call, pickedImages, pickImages, imageThumbnail,
    async verifyPicker() {
      await authorize()
      active()
    },
    async imageOriginal(project, task, id, sha, index) {
      active()
      if (!previewReference || medium !== 'image') throw Error('CAPABILITY_DENIED')
      return previewReference(project, task, id, sha, {image:index})
    },
    async videoFile(id, project, task, sha, index) {
      active()
      if (!previewReference || medium !== 'image') throw Error('CAPABILITY_DENIED')
      const blob = await previewReference(project, task, id, sha, index)
      const ext = new Map([['image/jpeg','jpg'],['image/png','png'],['image/webp','webp']]).get(blob.type)
      if (!ext) throw Error('REFERENCE_MISMATCH')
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
  // Local picks were reauthorized immediately before publishing their handles.
  if (record(input).action !== 'pick') await authorize()
  active()
  if (medium === 'image' && response instanceof Blob) {
    const url = URL.createObjectURL(response)
    // The panel revokes after consumption. Bound the lifetime if it closes before delivery.
    setTimeout(() => URL.revokeObjectURL(url), 30000)
    return {url}
  }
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
      if (unsupportedMediaQuote(toolName, wrapped.structuredContent)) {
        throw new MCPRequestError('QUOTE_OPTION_UNAVAILABLE', 400)
      }
      if ((toolName === 'image.create' || toolName === 'image.edit' || toolName === 'image.inpaint') && stoppedChannel(wrapped.structuredContent)) {
        throw new ChannelNotAdmitted('CHANNEL_UNAVAILABLE')
      }
      const details = wrapped.structuredContent as { message?: string } | undefined
      throw new MCPRequestError(details?.message || 'MCP tool request failed', response.status >= 400 ? response.status : 400)
    }
    return wrapped.structuredContent as T
  }
  return envelope.result as T
}
