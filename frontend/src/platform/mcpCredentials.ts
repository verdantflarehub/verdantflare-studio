export const desktopClients = ['workbuddy', 'codex', 'antigravity'] as const
export const mcpClients = ['mcp', ...desktopClients] as const
export const allowedTTLDays = [7, 30, 90, 180, 365] as const
export const uiTTLDays = [30, 90, 180, 365] as const

export type DesktopClient = typeof desktopClients[number]
export type MCPClientID = typeof mcpClients[number]

export interface MCPCredential {
  credential_id: string
  label: string
  client_id: MCPClientID
  token_prefix: string
  created_at: string
  expires_at: string
  last_used_at: string | null
  revoked_at: string | null
  deleted_at: string | null
  revision: number
  can_copy: boolean
}

export interface MCPCredentialSecret {
  credential_id: string
  secret: string
}

export interface CredentialCreation {
  credential: MCPCredential
  secret?: string
  created: boolean
}

export interface MCPCredentialProbe {
  ok: true
  status: 'active'
  credential_id: string
  expires_at: string
  tools_count: number
}

export interface MCPCredentialDeletion {
  deleted: true
  credential_id: string
}

export class MCPCredentialError extends Error {
  constructor(readonly code: 'login' | 'denied' | 'conflict' | 'limit' | 'locked' | 'unavailable') {
    super('MCP_CREDENTIAL_' + code.toUpperCase())
  }
}

const id = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const key = /^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const unavailable = (): never => {
  throw new MCPCredentialError('unavailable')
}
const record = (v: unknown): Record<string, unknown> =>
  v !== null && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : unavailable()

function exact(v: Record<string, unknown>, keys: string[]) {
  if (Object.keys(v).some(k => !keys.includes(k))) unavailable()
}

function validOptionalTimestamp(value: unknown): value is string | null {
  if (value === undefined || value === null) return true
  return typeof value === 'string' && Number.isFinite(Date.parse(value))
}

function credential(v: unknown, allowDeleted = false, allowRevoked = false): MCPCredential {
  const r = record(v)
  exact(r, [
    'credential_id',
    'label',
    'client_id',
    'token_prefix',
    'created_at',
    'expires_at',
    'last_used_at',
    'revoked_at',
    'deleted_at',
    'revision',
    'can_copy',
  ])
  const prefix = r.token_prefix === undefined ? '' : r.token_prefix
  const canCopy = r.can_copy === undefined ? false : r.can_copy
  if (
    typeof r.credential_id !== 'string' ||
    !id.test(r.credential_id) ||
    typeof r.label !== 'string' ||
    r.label.trim() !== r.label ||
    !r.label ||
    [...r.label].length > 80 ||
    /[\x00-\x1f\x7f]/.test(r.label) ||
    !mcpClients.includes(r.client_id as MCPClientID) ||
    typeof prefix !== 'string' ||
    [...prefix].length > 24 ||
    /[\x00-\x1f\x7f]/.test(prefix) ||
    typeof r.created_at !== 'string' ||
    !Number.isFinite(Date.parse(r.created_at)) ||
    typeof r.expires_at !== 'string' ||
    !Number.isFinite(Date.parse(r.expires_at)) ||
    Date.parse(r.expires_at) <= Date.parse(r.created_at) ||
    !validOptionalTimestamp(r.last_used_at) ||
    !validOptionalTimestamp(r.revoked_at) ||
    !validOptionalTimestamp(r.deleted_at) ||
    (!allowRevoked && r.revoked_at !== undefined && r.revoked_at !== null) ||
    (!allowDeleted && r.deleted_at !== undefined && r.deleted_at !== null) ||
    !Number.isSafeInteger(r.revision) ||
    Number(r.revision) < 1 ||
    typeof canCopy !== 'boolean'
  ) {
    unavailable()
  }
  return Object.freeze({
    credential_id: String(r.credential_id),
    label: String(r.label),
    client_id: r.client_id as MCPClientID,
    token_prefix: String(prefix),
    created_at: String(r.created_at),
    expires_at: String(r.expires_at),
    last_used_at: (r.last_used_at ?? null) as string | null,
    revoked_at: (r.revoked_at ?? null) as string | null,
    deleted_at: (r.deleted_at ?? null) as string | null,
    revision: Number(r.revision),
    can_copy: Boolean(canCopy),
  })
}

export function formatCredentialMask(item: Pick<MCPCredential, 'credential_id' | 'token_prefix'>): string {
  const prefix = item.token_prefix?.trim()
  return prefix ? prefix : `id:${item.credential_id.slice(0, 8)}`
}

export function credentialStatus(
  item: Pick<MCPCredential, 'revoked_at' | 'expires_at'>,
  nowMs = Date.now(),
): 'active' | 'expired' | 'revoked' {
  if (item.revoked_at) return 'revoked'
  if (Date.parse(item.expires_at) <= nowMs) return 'expired'
  return 'active'
}

export function createMCPCredentialsClient(fetcher: typeof fetch = fetch) {
  const root = '/studio/mcp-credentials/v1'
  async function call(
    path: string,
    method: 'GET' | 'POST' | 'DELETE',
    signal: AbortSignal,
    body?: object,
    extra: Record<string, string> = {},
  ): Promise<unknown> {
    signal.throwIfAborted()
    const response = await fetcher(path, {
      method,
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      signal,
      headers: {
        ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
        ...extra,
      },
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    })
    signal.throwIfAborted()
    if (response.status === 401) throw new MCPCredentialError('login')
    if (response.status === 403) throw new MCPCredentialError('denied')
    if (response.status === 409 || response.status === 412) throw new MCPCredentialError('conflict')
    if (response.status === 423) throw new MCPCredentialError('locked')
    if (response.status === 429) throw new MCPCredentialError('limit')
    if (
      ![200, 201].includes(response.status) ||
      response.redirected ||
      response.headers.get('Content-Type')?.split(';')[0] !== 'application/json'
    ) {
      unavailable()
    }
    const raw = await response.text()
    if (raw.length > 128 * 1024) unavailable()
    signal.throwIfAborted()
    try {
      return JSON.parse(raw)
    } catch {
      unavailable()
    }
  }

  return {
    async list(signal: AbortSignal, after = ''): Promise<{ items: readonly MCPCredential[]; next: string }> {
      if (after && !id.test(after)) unavailable()
      const r = record(await call(root + (after ? '?after=' + after : ''), 'GET', signal))
      exact(r, ['items', 'next'])
      if (
        !Array.isArray(r.items) ||
        r.items.length > 50 ||
        !(r.next === undefined || (typeof r.next === 'string' && id.test(r.next)))
      ) {
        unavailable()
      }
      const items = (r.items as unknown[]).map(v => credential(v, false, false))
      if (
        items.some((v, i) => (i > 0 && v.credential_id >= items[i - 1].credential_id) || (after && v.credential_id >= after)) ||
        (r.next !== undefined && (!items.length || r.next !== items.at(-1)?.credential_id))
      ) {
        unavailable()
      }
      return { items: Object.freeze(items), next: (r.next as string) || '' }
    },

    async create(
      client_id: MCPClientID | undefined,
      label: string,
      ttl_days: number,
      creationKey: string,
      signal: AbortSignal,
    ): Promise<CredentialCreation> {
      const expectedClient: MCPClientID = client_id ?? 'mcp'
      if (
        !mcpClients.includes(expectedClient) ||
        !key.test(creationKey) ||
        !(allowedTTLDays as readonly number[]).includes(ttl_days) ||
        label.trim() !== label ||
        !label ||
        [...label].length > 80 ||
        /[\x00-\x1f\x7f]/.test(label)
      ) {
        unavailable()
      }
      const payload = client_id === undefined ? { label, ttl_days } : { client_id, label, ttl_days }
      const r = record(await call(root, 'POST', signal, payload, { 'Idempotency-Key': creationKey }))
      exact(r, ['credential', 'secret', 'created'])
      const item = credential(r.credential, true, true)
      if (
        item.client_id !== expectedClient ||
        item.label !== label ||
        typeof r.created !== 'boolean' ||
        (r.created && item.deleted_at !== null) ||
        (r.created
          ? typeof r.secret !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(r.secret)
          : r.secret !== undefined)
      ) {
        unavailable()
      }
      return {
        credential: item,
        created: r.created as boolean,
        ...(r.created ? { secret: r.secret as string } : {}),
      }
    },

    async createGeneric(
      label: string,
      ttl_days: number,
      creationKey: string,
      signal: AbortSignal,
    ): Promise<CredentialCreation> {
      return this.create(undefined, label, ttl_days, creationKey, signal)
    },

    async probe(
      item: Pick<MCPCredential, 'credential_id'>,
      signal: AbortSignal,
    ): Promise<MCPCredentialProbe> {
      if (!id.test(item.credential_id)) unavailable()
      const r = record(await call(`${root}/${item.credential_id}/probe`, 'POST', signal, {}))
      exact(r, ['ok', 'status', 'credential_id', 'expires_at', 'tools_count'])
      const returnedId = r.credential_id === undefined ? item.credential_id : r.credential_id
      if (
        r.ok !== true ||
        r.status !== 'active' ||
        typeof returnedId !== 'string' ||
        returnedId !== item.credential_id ||
        typeof r.expires_at !== 'string' ||
        !Number.isFinite(Date.parse(r.expires_at)) ||
        !Number.isSafeInteger(r.tools_count) ||
        Number(r.tools_count) < 0
      ) {
        unavailable()
      }
      return Object.freeze({
        ok: true,
        status: 'active',
        credential_id: String(returnedId),
        expires_at: String(r.expires_at),
        tools_count: Number(r.tools_count),
      })
    },

    async revoke(
      item: Pick<MCPCredential, 'credential_id' | 'label' | 'client_id' | 'expires_at' | 'revision'>,
      signal: AbortSignal,
    ): Promise<MCPCredential> {
      if (!id.test(item.credential_id) || !Number.isSafeInteger(item.revision) || item.revision < 1) {
        unavailable()
      }
      const value = credential(
        await call(
          `${root}/${item.credential_id}/revoke`,
          'POST',
          signal,
          {},
          { 'If-Match': `"${item.revision}"` },
        ),
        false,
        true,
      )
      if (
        value.credential_id !== item.credential_id ||
        !value.revoked_at ||
        value.revision < item.revision ||
        value.label !== item.label ||
        value.client_id !== item.client_id ||
        value.expires_at !== item.expires_at
      ) {
        unavailable()
      }
      return value
    },

    async revealSecret(
      item: Pick<MCPCredential, 'credential_id'>,
      signal: AbortSignal,
    ): Promise<MCPCredentialSecret> {
      if (!id.test(item.credential_id)) unavailable()
      const r = record(await call(`${root}/${item.credential_id}/secret`, 'POST', signal, {}))
      exact(r, ['credential_id', 'secret'])
      if (
        r.credential_id !== item.credential_id ||
        typeof r.secret !== 'string' ||
        !/^[A-Za-z0-9_-]{43}$/.test(r.secret)
      ) {
        unavailable()
      }
      return Object.freeze({ credential_id: item.credential_id, secret: String(r.secret) })
    },

    async remove(
      item: Pick<MCPCredential, 'credential_id' | 'revision'>,
      signal: AbortSignal,
    ): Promise<MCPCredentialDeletion> {
      if (!id.test(item.credential_id) || !Number.isSafeInteger(item.revision) || item.revision < 1) {
        unavailable()
      }
      const r = record(
        await call(`${root}/${item.credential_id}`, 'DELETE', signal, undefined, {
          'If-Match': `"${item.revision}"`,
        }),
      )
      exact(r, ['deleted', 'credential_id'])
      if (r.deleted !== true || r.credential_id !== item.credential_id) {
        unavailable()
      }
      return Object.freeze({ deleted: true, credential_id: item.credential_id })
    },
  }
}
