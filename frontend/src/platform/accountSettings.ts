export interface ServerSettings {
  station_id: string
  display_name: string
  effective_name: string
  core_version: string
  studio_version: string
  revision: number
  updated_at: string
}

export type AccountSettingsErrorCode = 'login' | 'denied' | 'locked' | 'conflict' | 'invalid' | 'unavailable'

export class AccountSettingsError extends Error {
  constructor(readonly code: AccountSettingsErrorCode) {
    super('ACCOUNT_SETTINGS_' + code.toUpperCase())
  }
}

const controlCharRe = /[\x00-\x1f\x7f-\x9f]/

export function hasControlChars(value: string): boolean {
  for (const ch of value) {
    const cp = ch.codePointAt(0) ?? 0
    if (cp <= 0x1f || (cp >= 0x7f && cp <= 0x9f)) return true
  }
  return controlCharRe.test(value)
}

export function validatePasswordChangeInput(
  currentPassword: string,
  newPassword: string,
): string | null {
  const enc = new TextEncoder()
  const currentBytes = enc.encode(currentPassword).length
  if (currentBytes < 1 || currentBytes > 72) {
    return '请输入合法的当前登录密码。'
  }
  const newChars = [...newPassword].length
  const newBytes = enc.encode(newPassword).length
  if (newChars < 12) {
    return '新密码至少需要 12 个字符。'
  }
  if (newBytes > 72) {
    return '新密码长度不能超过 72 个 UTF-8 字节。'
  }
  if (newPassword === currentPassword) {
    return '新密码不能与当前密码相同。'
  }
  return null
}

export function normalizeServerDisplayName(raw: string): {
  valid: boolean
  normalized: string
  error?: string
} {
  const normalized = raw.trim()
  if ([...normalized].length > 64) {
    return { valid: false, normalized, error: '服务器显示名称最多 64 个字符。' }
  }
  if (hasControlChars(normalized)) {
    return { valid: false, normalized, error: '服务器显示名称不能包含控制字符。' }
  }
  return { valid: true, normalized }
}

const unavailable = (): never => {
  throw new AccountSettingsError('unavailable')
}

function record(v: unknown): Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : unavailable()
}

function exact(v: Record<string, unknown>, keys: string[]) {
  if (Object.keys(v).some(k => !keys.includes(k))) unavailable()
}

function parseServerSettings(v: unknown): ServerSettings {
  const r = record(v)
  exact(r, [
    'station_id',
    'display_name',
    'effective_name',
    'core_version',
    'studio_version',
    'revision',
    'updated_at',
  ])
  if (
    typeof r.station_id !== 'string' ||
    !r.station_id.trim() ||
    typeof r.display_name !== 'string' ||
    [...r.display_name].length > 64 ||
    hasControlChars(r.display_name) ||
    typeof r.effective_name !== 'string' ||
    !r.effective_name.trim() ||
    hasControlChars(r.effective_name) ||
    typeof r.core_version !== 'string' ||
    !r.core_version.trim() ||
    typeof r.studio_version !== 'string' ||
    !r.studio_version.trim() ||
    !Number.isSafeInteger(r.revision) ||
    Number(r.revision) < 1 ||
    typeof r.updated_at !== 'string' ||
    !Number.isFinite(Date.parse(r.updated_at))
  ) {
    unavailable()
  }
  return Object.freeze({
    station_id: String(r.station_id),
    display_name: String(r.display_name),
    effective_name: String(r.effective_name),
    core_version: String(r.core_version),
    studio_version: String(r.studio_version),
    revision: Number(r.revision),
    updated_at: String(r.updated_at),
  })
}

export function createAccountSettingsClient(fetcher: typeof fetch = fetch) {
  async function call(
    path: string,
    method: 'GET' | 'POST' | 'PUT',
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
    if (response.status === 400) throw new AccountSettingsError('invalid')
    if (response.status === 401) throw new AccountSettingsError('login')
    if (response.status === 403) throw new AccountSettingsError('denied')
    if (response.status === 409 || response.status === 412) throw new AccountSettingsError('conflict')
    if (response.status === 423) throw new AccountSettingsError('locked')
    if (
      response.status !== 200 ||
      response.redirected ||
      response.headers.get('Content-Type')?.split(';')[0] !== 'application/json'
    ) {
      unavailable()
    }
    const raw = await response.text()
    if (raw.length > 64 * 1024) unavailable()
    signal.throwIfAborted()
    try {
      return JSON.parse(raw)
    } catch {
      unavailable()
    }
  }

  return {
    async changePassword(
      currentPassword: string,
      newPassword: string,
      signal: AbortSignal,
    ): Promise<{ changed: true }> {
      if (validatePasswordChangeInput(currentPassword, newPassword) !== null) {
        throw new AccountSettingsError('invalid')
      }
      const r = record(
        await call('/studio/account/password/v1', 'POST', signal, {
          current_password: currentPassword,
          new_password: newPassword,
        }),
      )
      exact(r, ['changed'])
      if (r.changed !== true) unavailable()
      return { changed: true }
    },

    async getServerSettings(signal: AbortSignal): Promise<ServerSettings> {
      return parseServerSettings(await call('/studio/server-settings/v1', 'GET', signal))
    },

    async updateServerSettings(
      displayName: string,
      revision: number,
      signal: AbortSignal,
    ): Promise<ServerSettings> {
      if (!Number.isSafeInteger(revision) || revision < 1) {
        throw new AccountSettingsError('invalid')
      }
      const check = normalizeServerDisplayName(displayName)
      if (!check.valid) {
        throw new AccountSettingsError('invalid')
      }
      const out = parseServerSettings(
        await call(
          '/studio/server-settings/v1',
          'PUT',
          signal,
          { display_name: check.normalized },
          { 'If-Match': `"${revision}"` },
        ),
      )
      if (out.revision <= revision || out.display_name !== check.normalized) {
        unavailable()
      }
      return out
    },
  }
}
