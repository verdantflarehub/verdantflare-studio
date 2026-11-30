// Native create is a business-browser operation. IDs locate original work;
// only original HttpOnly cookies and server authorization establish authority.
import { uuidV7, validateProof } from './desktopOAuth.ts'
import type { BrowserProof } from './desktopOAuth.ts'
import { boundedConnectionJSON, connectionResponseFailure, DesktopConnectionError, supportedWorkBuddyScope } from './desktopConnections.ts'
import type { ConnectionDetail } from './desktopConnections.ts'
export type NativeCreated = Readonly<Pick<ConnectionDetail, 'connection_id' | 'station_id' | 'organization_id' | 'owner_user_id' | 'device_id' | 'host_product_id' | 'scope_id' | 'environment_ref' | 'revision' | 'authorization_epoch' | 'label' | 'mcp_resource' | 'connection_mode' | 'native_preparation_id'>>
export interface NativePreparation { readonly preparation_id: string; readonly expires_at: string }
const root = '/studio/desktop-connections/native/v1'
const bad = (): never => { throw new DesktopConnectionError('unavailable') }
export function createNativeConnectionClient(origin: string, fetcher: typeof fetch = globalThis.fetch, now = Date.now) {
  try { const u = new URL(origin); if (u.protocol !== 'https:' || u.origin !== origin || u.username || u.password) return bad() }
  catch { return bad() }
  async function post(path: string, body: unknown, proof: BrowserProof, signal: AbortSignal, key?: string) {
    const abort = new AbortController(), cancel = () => abort.abort(), timer = setTimeout(cancel, 6000)
    signal.addEventListener('abort', cancel, { once: true }); if (signal.aborted) abort.abort()
    try {
      validateProof(proof, now()); if (abort.signal.aborted) return bad()
      const response = await fetcher(path, { method: 'POST', credentials: 'same-origin', redirect: 'error', cache: 'no-store',
        referrerPolicy: 'no-referrer', signal: abort.signal, headers: { 'Content-Type': 'application/json', 'X-CSRF-ID': proof.csrf_id,
          'X-CSRF-Token': proof.csrf_token, ...(key ? { 'Idempotency-Key': key } : {}) }, body: JSON.stringify(body) })
      const value = await boundedConnectionJSON(response, abort.signal)
      if (abort.signal.aborted) return bad()
      if (response.status !== 201 && !(key && response.status === 200)) return connectionResponseFailure(value, response.status)
      return { value, etag: response.headers.get('ETag') }
    } catch (error) { throw error instanceof DesktopConnectionError ? error : new DesktopConnectionError('unavailable') }
    finally { clearTimeout(timer); signal.removeEventListener('abort', cancel) }
  }
  return {
    async prepare(proof: BrowserProof, signal: AbortSignal): Promise<NativePreparation> {
      // This exact entry is opt-in controlled server configuration, never a
      // default first organization or an incoming URL parameter.
      const { value } = await post(root + '/preparations', { entry_ref: 'workbuddy-default' }, proof, signal)
      if (!value || typeof value !== 'object' || Array.isArray(value)) return bad()
      const v = value as Record<string, unknown>
      if (Object.keys(v).length !== 3 || v.schema_version !== 1 || !uuidV7(v.preparation_id)
          || typeof v.expires_at !== 'string' || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(v.expires_at)
          || !Number.isFinite(Date.parse(v.expires_at)) || Date.parse(v.expires_at) <= now()
          || Date.parse(v.expires_at) > now() + 305_000) return bad()
      return Object.freeze({ preparation_id: v.preparation_id, expires_at: v.expires_at })
    },
    async create(preparationId: string, proof: BrowserProof, signal: AbortSignal): Promise<NativeCreated> {
      if (!uuidV7(preparationId)) return bad()
      const { value, etag } = await post(root, { preparation_id: preparationId }, proof, signal, preparationId)
      if (!value || typeof value !== 'object' || Array.isArray(value)) return bad()
      const v = value as Record<string, unknown>
      if (v.schema_version !== 2 || v.connection_mode !== 'native_mcp' || v.native_preparation_id !== preparationId
          || !uuidV7(v.connection_id) || !uuidV7(v.station_id) || !uuidV7(v.organization_id) || !uuidV7(v.owner_user_id)
          || typeof v.device_id !== 'string' || !/^[A-Za-z0-9_-]{1,128}$/.test(v.device_id)
          || v.host_product_id !== 'workbuddy' || !supportedWorkBuddyScope(v.scope_id)
          || typeof v.environment_ref !== 'string' || !/^[A-Za-z0-9._-]{1,128}$/.test(v.environment_ref)
          || typeof v.label !== 'string' || new TextEncoder().encode(v.label).byteLength > 128 || /[\p{Cc}\p{Cs}]/u.test(v.label)
          || !Number.isSafeInteger(v.revision) || (v.revision as number) < 1
          || !Number.isSafeInteger(v.authorization_epoch) || (v.authorization_epoch as number) < 1
          || v.intent_id !== null || v.release_id !== null || v.manifest_sha256 !== null || v.deleted_at !== null
          || etag !== `"${v.revision}"` || v.mcp_resource !== origin + '/mcp/desktop/' + v.connection_id) return bad()
      // Creation has no verification material. Do not manufacture ready/checks;
      // the caller must read the actual v2 material projection separately.
      const keys = ['connection_id', 'station_id', 'organization_id', 'owner_user_id', 'device_id', 'host_product_id', 'scope_id',
        'environment_ref', 'revision', 'authorization_epoch', 'label', 'mcp_resource', 'connection_mode', 'native_preparation_id']
      return Object.freeze(Object.fromEntries(keys.map(key => [key, v[key]]))) as NativeCreated
    },
  }
}
