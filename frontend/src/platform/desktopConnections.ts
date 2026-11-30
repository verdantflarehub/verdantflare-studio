// Business-browser reads only. No administrator client, storage or credentials
// are imported; a connection URL is a locator, never proof of desktop readiness.
import { uuidV7, validateProof } from './desktopOAuth.ts'
import type { BrowserProof } from './desktopOAuth.ts'

export type ConnectionFailure = 'login' | 'denied' | 'missing' | 'changed' | 'expired' | 'exists' | 'unavailable'
export class DesktopConnectionError extends Error {
  readonly code: ConnectionFailure
  constructor(code: ConnectionFailure) { super('DESKTOP_CONNECTION_UNAVAILABLE'); this.code = code }
}
export type MaterialStatus = 'pending' | 'reported_unverified' | 'expired' | 'invalidated'
export interface ConnectionTarget {
  readonly connection_id: string; readonly station_id: string; readonly organization_id: string
  readonly owner_user_id: string; readonly device_id: string; readonly host_product_id: string
  readonly scope_id: string; readonly environment_ref: string; readonly release_id: string | null
  readonly manifest_sha256: string | null; readonly revision: number; readonly authorization_epoch: number
  readonly label: string
  readonly connection_mode?: 'managed_install' | 'native_mcp'; readonly native_preparation_id?: string | null; readonly intent_id?: string | null
  readonly verification: Readonly<{ verification_id: string; status: 'pending' | 'collecting' | 'expired' | 'invalidated' }> | null
  readonly checks: readonly Readonly<{ kind: string; status: MaterialStatus }>[]
}
export interface ConnectionDetail extends ConnectionTarget { readonly mcp_resource: string }
export interface ConnectionPage { readonly items: readonly ConnectionTarget[]; readonly next_cursor: string }
export interface DesktopConnectionsClient {
  list(proof: BrowserProof, signal: AbortSignal, cursor?: string, limit?: number): Promise<ConnectionPage>
  detail(id: string, proof: BrowserProof, signal: AbortSignal): Promise<ConnectionDetail>
}

const root = '/studio/desktop-connections/v1'
const kinds = ['installed', 'loaded', 'connected', 'capabilities_ready'] as const
const maxBody = 256 * 1024
export function supportedWorkBuddyScope(value: unknown): value is string {
  return typeof value === 'string' && ['workbuddy-b01-v1', 'workbuddy-b02-v1', 'workbuddy-b03-v1'].includes(value)
}
const bad = (): never => { throw new DesktopConnectionError('unavailable') }
function record(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : bad()
}
function positive(value: unknown): value is number { return Number.isSafeInteger(value) && (value as number) > 0 }
function reference(value: unknown, dot = false): value is string {
  return typeof value === 'string' && (dot ? /^[A-Za-z0-9._-]{1,128}$/ : /^[A-Za-z0-9_-]{1,128}$/).test(value)
}
function cursorValue(value: unknown, version = 1): value is string { return typeof value === 'string' && (value === '' || (version === 2 ? /^v2\.[A-Za-z0-9_-]{1,509}$/ : /^[A-Za-z0-9_-]{1,512}$/).test(value)) }
function sameContext(a: ConnectionTarget, b: ConnectionTarget): boolean {
  return a.station_id === b.station_id && a.organization_id === b.organization_id
    && a.owner_user_id === b.owner_user_id && a.environment_ref === b.environment_ref
}

function target(value: unknown, version = 1): ConnectionTarget {
  const v = record(value)
  const native = version === 2 && v.connection_mode === 'native_mcp'
  if (version === 2 && (!['managed_install', 'native_mcp'].includes(v.connection_mode as string)
      || (native ? !uuidV7(v.native_preparation_id) || v.intent_id !== null || v.release_id !== null || v.manifest_sha256 !== null
        || v.host_product_id !== 'workbuddy' || !supportedWorkBuddyScope(v.scope_id)
        : v.native_preparation_id !== null || !uuidV7(v.intent_id)))) return bad()
  if (!uuidV7(v.connection_id) || !uuidV7(v.station_id) || !uuidV7(v.organization_id) || !uuidV7(v.owner_user_id)
      || !reference(v.device_id) || !reference(v.scope_id) || !reference(v.environment_ref, true) || (!native && !reference(v.release_id, true))
      || !['codex', 'claude', 'antigravity', 'workbuddy', 'deepseek'].includes(v.host_product_id as string)
      || !positive(v.revision) || !positive(v.authorization_epoch) || v.deleted_at !== null
      || typeof v.label !== 'string' || new TextEncoder().encode(v.label).byteLength > 128 || /[\p{Cc}\p{Cs}]/u.test(v.label)
      || (!native && (typeof v.manifest_sha256 !== 'string' || !/^[0-9a-f]{64}$/.test(v.manifest_sha256)))
      || !Array.isArray(v.checks) || v.checks.length !== 4) return bad()
  let verification: ConnectionTarget['verification'] = null
  if (v.verification !== null) {
    const batch = record(v.verification)
    if (!uuidV7(batch.verification_id) || batch.connection_id !== v.connection_id
        || !positive(batch.connection_revision) || batch.connection_revision > v.revision
        || !positive(batch.authorization_epoch) || batch.authorization_epoch > v.authorization_epoch
        || !['pending', 'collecting', 'expired', 'invalidated'].includes(batch.status as string)
        || (['pending', 'collecting'].includes(batch.status as string)
          && (batch.connection_revision !== v.revision || batch.authorization_epoch !== v.authorization_epoch))) return bad()
    verification = Object.freeze({ verification_id: batch.verification_id, status: batch.status as NonNullable<ConnectionTarget['verification']>['status'] })
  }
  const seen = new Set<string>()
  let count = 0
  const checks = v.checks.map((value, index) => {
    const check = record(value)
    if (check.kind !== kinds[index] || !Array.isArray(check.observations)) return bad()
    count += check.observations.length
    if (count > 64) return bad()
    for (const value of check.observations) {
      const observation = record(value)
      if (!uuidV7(observation.observation_id) || seen.has(observation.observation_id)
          || observation.kind !== check.kind || observation.source !== 'local_reported') return bad()
      seen.add(observation.observation_id)
    }
    const expected = verification === null ? 'pending'
      : verification.status === 'expired' || verification.status === 'invalidated' ? verification.status
      : check.observations.length ? 'reported_unverified' : 'pending'
    if (check.status !== expected || (verification === null && check.observations.length !== 0)) return bad()
    return Object.freeze({ kind: kinds[index], status: expected as MaterialStatus })
  })
  return Object.freeze({
    connection_id: v.connection_id, station_id: v.station_id, organization_id: v.organization_id, owner_user_id: v.owner_user_id,
    device_id: v.device_id, host_product_id: v.host_product_id as string, scope_id: v.scope_id,
    environment_ref: v.environment_ref, release_id: v.release_id as string | null, manifest_sha256: v.manifest_sha256 as string | null,
    ...(version === 2 ? { connection_mode: v.connection_mode as 'managed_install' | 'native_mcp', native_preparation_id: v.native_preparation_id as string | null, intent_id: v.intent_id as string | null } : {}),
    revision: v.revision, authorization_epoch: v.authorization_epoch, label: v.label,
    verification, checks: Object.freeze(checks),
  })
}

export function validateConnectionPage(value: unknown, limit = 20, version: 1 | 2 = 1): ConnectionPage {
  const v = record(value)
  if (!Number.isInteger(limit) || limit < 1 || limit > 100 || v.schema_version !== version
      || !Array.isArray(v.items) || v.items.length > limit || !cursorValue(v.next_cursor, version)
      || (v.items.length === 0 && v.next_cursor !== '')) return bad()
  const items = v.items.map(item => target(item, version))
  for (let i = 1; i < items.length; i++) {
    if (items[i].connection_id <= items[i - 1].connection_id || !sameContext(items[0], items[i])) return bad()
  }
  return Object.freeze({ items: Object.freeze(items), next_cursor: v.next_cursor })
}

export function validateConnectionDetail(value: unknown, id: string, origin: string, etag: string | null, version: 1 | 2 = 1): ConnectionDetail {
  const v = record(value)
  const out = target(v, version)
  if (!uuidV7(id) || v.schema_version !== version || out.connection_id !== id || etag !== `"${out.revision}"`
      || v.mcp_resource !== origin + '/mcp/desktop/' + id) return bad()
  return Object.freeze({ ...out, mcp_resource: v.mcp_resource as string })
}

export async function boundedConnectionJSON(response: Response, signal: AbortSignal): Promise<unknown> {
  if (signal.aborted || response.redirected || response.headers.get('Content-Type')?.split(';')[0]?.trim().toLowerCase() !== 'application/json'
      || !response.body) { await response.body?.cancel(); return bad() }
  const length = response.headers.get('Content-Length')
  if (length !== null && (!/^\d+$/.test(length) || Number(length) > maxBody)) { await response.body.cancel(); return bad() }
  const reader = response.body.getReader(), chunks: Uint8Array[] = []
  const cancel = () => { void reader.cancel().catch(() => {}) }
  signal.addEventListener('abort', cancel, { once: true })
  let size = 0
  try {
    while (true) {
      if (signal.aborted) return bad()
      const chunk = await reader.read()
      if (signal.aborted) return bad()
      if (chunk.done) break
      size += chunk.value.byteLength
      if (size > maxBody) { await reader.cancel(); return bad() }
      chunks.push(chunk.value)
    }
    const bytes = new Uint8Array(size)
    let offset = 0
    for (const chunk of chunks) { bytes.set(chunk, offset); offset += chunk.byteLength }
    return JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)) as unknown
  } finally { signal.removeEventListener('abort', cancel); reader.releaseLock() }
}

export function connectionResponseFailure(value: unknown, status: number): never {
  const error = record(value)
  if (Object.keys(error).length !== 4 || typeof error.code !== 'string' || typeof error.message !== 'string'
      || !uuidV7(error.request_id) || typeof error.retryable !== 'boolean') return bad()
  const code: ConnectionFailure = status === 401 && error.code === 'BUSINESS_LOGIN_REQUIRED' ? 'login'
    : status === 403 && error.code === 'REQUEST_DENIED' ? 'denied'
    : status === 404 && error.code === 'CONNECTION_NOT_FOUND' ? 'missing'
    : status === 412 && error.code === 'REVISION_MISMATCH' ? 'changed'
    : status === 410 && error.code === 'PREPARATION_EXPIRED' ? 'expired'
    : status === 409 && error.code === 'CONNECTION_EXISTS' ? 'exists'
    : status === 409 && error.code === 'IDEMPOTENCY_CONFLICT' ? 'changed' : 'unavailable'
  throw new DesktopConnectionError(code)
}

export function createDesktopConnectionsClient(origin: string, fetcher: typeof fetch = globalThis.fetch, now = Date.now, version: 1 | 2 = 1): DesktopConnectionsClient {
  const readRoot = version === 2 ? '/studio/desktop-connections/v2' : root
  // The caller supplies the current browser origin, never a redirect/header or
  // a value from connection data. HTTPS and exact serialization are required.
  try {
    const url = new URL(origin)
    if (url.protocol !== 'https:' || url.origin !== origin || url.username || url.password) return bad()
  } catch { return bad() }
  async function read(path: string, proof: BrowserProof, signal: AbortSignal): Promise<{ value: unknown; etag: string | null }> {
    const abort = new AbortController(), cancel = () => abort.abort()
    const timer = setTimeout(cancel, 6000)
    signal.addEventListener('abort', cancel, { once: true })
    if (signal.aborted) abort.abort()
    try {
      validateProof(proof, now())
      if (abort.signal.aborted) return bad()
      const response = await fetcher(path, {
        method: 'GET', credentials: 'same-origin', cache: 'no-store', redirect: 'error', referrerPolicy: 'no-referrer', signal: abort.signal,
        headers: { 'X-CSRF-ID': proof.csrf_id, 'X-CSRF-Token': proof.csrf_token },
      })
      const value = await boundedConnectionJSON(response, abort.signal)
      if (abort.signal.aborted) return bad()
      if (response.status !== 200) return connectionResponseFailure(value, response.status)
      return { value, etag: response.headers.get('ETag') }
    } catch (error) { throw error instanceof DesktopConnectionError ? error : new DesktopConnectionError('unavailable') }
    finally { clearTimeout(timer); signal.removeEventListener('abort', cancel) }
  }
  return {
    async list(proof, signal, cursor = '', limit = 20) {
      if (!cursorValue(cursor, version) || !Number.isInteger(limit) || limit < 1 || limit > 100) return bad()
      const { value } = await read(readRoot + `?limit=${limit}` + (cursor ? '&cursor=' + cursor : ''), proof, signal)
      return validateConnectionPage(value, limit, version)
    },
    async detail(id, proof, signal) {
      if (!uuidV7(id)) return bad()
      const { value, etag } = await read(readRoot + '/' + id, proof, signal)
      return validateConnectionDetail(value, id, origin, etag, version)
    },
  }
}
