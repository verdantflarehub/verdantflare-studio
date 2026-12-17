import { uuidV7 } from './desktopOAuth.ts'
export interface SiteGrant {
  grant_id: string
  display_name: string
  resource_kind: 'standard' | 'portable-v1'
  authorized_at: string
  last_successful_call_at?: string
  expires_at: string
  status: 'pending' | 'expired' | 'used'
  revision: number
}
export interface Confirmation {
  request_id: string
  user: string
  organization: string
  client_name: string
  resource: string
  persistent: boolean
  full: boolean
  csrf_proof: string
  expires_at: string
}
export function siteRequest(query: Record<string, unknown>): string {
  return Object.keys(query).length === 1 && uuidV7(query.mcp_oauth_request) ? query.mcp_oauth_request : ''
}
export async function siteJSON(path: string, signal: AbortSignal, options: RequestInit = {}) {
  const response = await fetch(path, {
    ...options,
    signal: AbortSignal.any([signal, AbortSignal.timeout(12000)]),
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    referrerPolicy: 'no-referrer',
  })
  if (!response.ok || response.headers.get('Content-Type')?.split(';')[0] !== 'application/json')
    throw new Error(String(response.status))
  const data = await response.json()
  signal.throwIfAborted()
  return data
}
export async function confirmSite(id: string, signal: AbortSignal): Promise<Confirmation> {
  if (!uuidV7(id)) throw new Error('invalid')
  const d = await siteJSON('/identity/mcp/oauth/confirmation', signal, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ request_id: id }),
  })
  if (
    d.request_id !== id ||
    typeof d.user !== 'string' ||
    typeof d.organization !== 'string' ||
    typeof d.client_name !== 'string' ||
    typeof d.persistent !== 'boolean' ||
    typeof d.full !== 'boolean' ||
    ![location.origin + '/mcp', location.origin + '/studio/mcp/portable-v1'].includes(d.resource) ||
    !(Date.parse(d.expires_at) > Date.now()) ||
    !/^[\w-]{43}$/.test(d.csrf_proof)
  )
    throw new Error('invalid')
  return d
}
const root = '/studio/mcp-authorizations/v1'
export async function listSiteGrants(signal: AbortSignal) {
  const rows: SiteGrant[] = []
  let cursor = ''
  do {
    const page = await siteJSON(root + (cursor ? '?cursor=' + cursor : ''), signal)
    if (
      !Array.isArray(page.items) ||
      page.items.length > 20 ||
      (page.next !== undefined && !uuidV7(page.next))
    )
      throw new Error('invalid')
    for (const row of page.items) {
      if (
        !uuidV7(row.grant_id) ||
        rows.some((x) => x.grant_id === row.grant_id) ||
        !Number.isSafeInteger(row.revision) ||
        row.revision < 1 ||
        typeof row.display_name !== 'string' ||
        !['standard', 'portable-v1'].includes(row.resource_kind) ||
        (row.last_successful_call_at !== undefined &&
          !Number.isFinite(Date.parse(row.last_successful_call_at))) ||
        !Number.isFinite(Date.parse(row.authorized_at)) ||
        !Number.isFinite(Date.parse(row.expires_at)) ||
        !['pending', 'used', 'expired'].includes(row.status)
      )
        throw new Error('invalid')
      rows.push(row)
    }
    if (page.next && (!page.items.length || rows.length >= 1000)) throw new Error('invalid')
    cursor = page.next
  } while (cursor)
  return rows
}
export async function disconnectSiteGrant(row: SiteGrant, operation: string, signal: AbortSignal) {
  if (!uuidV7(row.grant_id) || !uuidV7(operation)) throw new Error('invalid')
  const result = await siteJSON(root + '/' + row.grant_id + '/revoke', signal, {
    method: 'POST',
    headers: { 'If-Match': '"' + row.revision + '"', 'Idempotency-Key': operation },
  })
  if (
    result.grant_id !== row.grant_id ||
    result.operation_id !== operation ||
    result.revision !== row.revision + 1
  )
    throw new Error('invalid')
}
