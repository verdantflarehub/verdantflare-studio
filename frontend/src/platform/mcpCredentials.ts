export const desktopClients = ['workbuddy', 'codex', 'antigravity'] as const
export type DesktopClient = typeof desktopClients[number]
export interface MCPCredential {
  credential_id: string
  label: string
  client_id: DesktopClient
  created_at: string
  expires_at: string
  revoked_at: string | null
  revision: number
}
export interface CredentialCreation { credential: MCPCredential; secret?: string; created: boolean }
export class MCPCredentialError extends Error {
  constructor(readonly code: 'login' | 'denied' | 'conflict' | 'limit' | 'unavailable') { super('MCP_CREDENTIAL_' + code.toUpperCase()) }
}
const id = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const key = /^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const unavailable = (): never => { throw new MCPCredentialError('unavailable') }
const record = (v: unknown): Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v) ? v as Record<string, unknown> : unavailable()
function exact(v: Record<string, unknown>, keys: string[]) { if (Object.keys(v).some(k => !keys.includes(k))) unavailable() }
function credential(v: unknown): MCPCredential {
  const r = record(v)
  exact(r, ['credential_id','label','client_id','created_at','expires_at','revoked_at','revision'])
  if (typeof r.credential_id !== 'string' || !id.test(r.credential_id)
    || typeof r.label !== 'string' || r.label.trim() !== r.label || !r.label || [...r.label].length > 80 || /[\x00-\x1f\x7f]/.test(r.label)
    || !desktopClients.includes(r.client_id as DesktopClient)
    || typeof r.created_at !== 'string' || !Number.isFinite(Date.parse(r.created_at))
    || typeof r.expires_at !== 'string' || !Number.isFinite(Date.parse(r.expires_at)) || Date.parse(r.expires_at) <= Date.parse(r.created_at)
    || !(r.revoked_at === null || typeof r.revoked_at === 'string' && Number.isFinite(Date.parse(r.revoked_at)))
    || !Number.isSafeInteger(r.revision) || Number(r.revision) < 1) unavailable()
  return Object.freeze(r) as unknown as MCPCredential
}
export function createMCPCredentialsClient(fetcher: typeof fetch = fetch) {
  const root = '/studio/mcp-credentials/v1'
  async function call(path: string, method: 'GET' | 'POST', signal: AbortSignal, body?: object, extra: Record<string,string> = {}): Promise<unknown> {
    signal.throwIfAborted()
    const response = await fetcher(path, { method, credentials: 'same-origin', cache: 'no-store', redirect: 'error', referrerPolicy: 'no-referrer', signal,
      headers: { ...(body ? {'Content-Type':'application/json'} : {}), ...extra }, ...(body ? {body:JSON.stringify(body)} : {}) })
    signal.throwIfAborted()
    if (response.status === 401) throw new MCPCredentialError('login')
    if (response.status === 403) throw new MCPCredentialError('denied')
    if (response.status === 409 || response.status === 412) throw new MCPCredentialError('conflict')
    if (response.status === 429) throw new MCPCredentialError('limit')
    if (![200,201].includes(response.status) || response.redirected || response.headers.get('Content-Type')?.split(';')[0] !== 'application/json') unavailable()
    const raw = await response.text()
    if (raw.length > 128 * 1024) unavailable()
    signal.throwIfAborted()
    try { return JSON.parse(raw) } catch { unavailable() }
  }
  return {
    async list(signal: AbortSignal, after = ''): Promise<{items: readonly MCPCredential[]; next: string}> {
      if (after && !id.test(after)) unavailable()
      const r = record(await call(root + (after ? '?after='+after : ''),'GET',signal))
      exact(r,['items','next'])
      if (!Array.isArray(r.items) || r.items.length > 50 || !(r.next === undefined || typeof r.next === 'string' && id.test(r.next))) unavailable()
      const items = (r.items as unknown[]).map(credential)
      if (items.some((v,i) => (i > 0 && v.credential_id >= items[i-1].credential_id) || after && v.credential_id >= after)
        || r.next !== undefined && (!items.length || r.next !== items.at(-1)?.credential_id)) unavailable()
      return {items:Object.freeze(items),next:r.next as string || ''}
    },
    async create(client_id: DesktopClient, label: string, ttl_days: number, creationKey: string, signal: AbortSignal): Promise<CredentialCreation> {
      if (!desktopClients.includes(client_id) || !key.test(creationKey) || ![7,30,90].includes(ttl_days) || label.trim() !== label || !label || [...label].length > 80 || /[\x00-\x1f\x7f]/.test(label)) unavailable()
      const r = record(await call(root,'POST',signal,{client_id,label,ttl_days},{'Idempotency-Key':creationKey}))
      exact(r,['credential','secret','created'])
      const item = credential(r.credential)
      if (item.client_id !== client_id || item.label !== label || typeof r.created !== 'boolean'
        || (r.created ? typeof r.secret !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(r.secret) : r.secret !== undefined)) unavailable()
      return {credential:item,created:r.created as boolean,...(r.created ? {secret:r.secret as string} : {})}
    },
    async revoke(item: MCPCredential, signal: AbortSignal): Promise<MCPCredential> {
      const expected = credential(item)
      const value = credential(await call(root+'/'+expected.credential_id+'/revoke','POST',signal,{}, {'If-Match':'"'+expected.revision+'"'}))
      if (value.credential_id !== expected.credential_id || !value.revoked_at || value.revision < expected.revision
        || value.label !== expected.label || value.client_id !== expected.client_id || value.expires_at !== expected.expires_at) unavailable()
      return value
    },
  }
}
