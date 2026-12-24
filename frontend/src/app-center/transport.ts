import { AppCenterError } from './controller.ts'
import type { AppCenterTransport } from './controller'
import { validAppCenterCommandRequestV2, validAppCenterCommandResponseV2 } from './schema.generated.ts'
import type { V2CommandAccepted, V2CommandRequest } from './schema.generated'
import { responseClock } from '../pages/response-clock.js'
import { withHedge } from '../platform/attempts.ts'

async function readBoundedJson(response: Response, limitBytes: number, limitCode: string, invalidCode: string): Promise<unknown> {
  if (!response.body || response.headers.get('Content-Type')?.split(';')[0].trim() !== 'application/json') {
    throw new AppCenterError(502, invalidCode)
  }
  const reader = response.body.getReader(), decoder = new TextDecoder('utf-8', { fatal: true })
  let size = 0, text = ''
  try {
    for (;;) {
      const part = await reader.read(); if (part.done) break
      size += part.value.byteLength; if (size > limitBytes) throw new AppCenterError(502, limitCode)
      text += decoder.decode(part.value, { stream: true })
    }
    text += decoder.decode()
    return JSON.parse(text) as unknown
  } catch (error) {
    await reader.cancel().catch(() => undefined)
    if (error instanceof AppCenterError) throw error
    throw new AppCenterError(502, invalidCode)
  } finally {
    reader.releaseLock()
  }
}

/** Wails' in-process asset handler forwards these same fixed v2 paths to Studio. */
export function createAppCenterTransport(fetcher: typeof fetch = fetch, monotonic = () => performance.now()): AppCenterTransport {
  const clocks = new WeakMap<object, () => number>()
  return {
    clock: value => value && typeof value === 'object' ? clocks.get(value) : undefined,
    // The complete catalog may take several seconds. Keep one fallback within
    // the controller's 10 s budget without racing normal reads or any writes.
    read: signal => withHedge(readOnce, signal, 3500, 2, 9000),
    refresh: triggerRefresh,
    submitCommand,
  }

  async function readOnce(signal: AbortSignal): Promise<unknown> {
    const started = monotonic()
    const response = await fetcher('/studio/appcenter/v2/view', { method: 'GET', credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal })
    if (response.status === 401 || response.status === 403) throw new AppCenterError(response.status, response.status === 401 ? 'UNAUTHENTICATED' : 'PERMISSION_DENIED')
    const value = await readBoundedJson(response, 4 << 20, 'APPCENTER_LIMIT_EXCEEDED', 'APPCENTER_INVALID_VIEW')
    if (!response.ok) {
      const code = value && typeof value === 'object' && 'code' in value && typeof value.code === 'string' && /^[A-Z][A-Z0-9_]{0,127}$/.test(value.code) ? value.code : 'APPCENTER_DEPENDENCY_UNAVAILABLE'
      throw new AppCenterError(response.status, code)
    }
    if (!value || typeof value !== 'object' || !('requestId' in value) || value.requestId !== response.headers.get('X-Request-ID')) throw new AppCenterError(502, 'APPCENTER_INVALID_VIEW')
    try { clocks.set(value, responseClock(response.headers.get('Date'), started, monotonic)) }
    catch { clocks.set(value, () => Date.now()) }
    return value
  }

  async function triggerRefresh(signal?: AbortSignal): Promise<unknown> {
    const response = await fetcher('/studio/appcenter/v2/refresh', { method: 'POST', credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal })
    if (response.status === 401 || response.status === 403) throw new AppCenterError(response.status, response.status === 401 ? 'UNAUTHENTICATED' : 'PERMISSION_DENIED')
    const value = await readBoundedJson(response, 64 << 10, 'APPCENTER_LIMIT_EXCEEDED', 'APPCENTER_DEPENDENCY_UNAVAILABLE')
    if (!response.ok) {
      const code = value && typeof value === 'object' && 'code' in value && typeof value.code === 'string' && /^[A-Z][A-Z0-9_]{0,127}$/.test(value.code) ? value.code : 'APPCENTER_DEPENDENCY_UNAVAILABLE'
      throw new AppCenterError(response.status, code)
    }
    return value
  }

  async function submitCommand(input: V2CommandRequest, signal?: AbortSignal): Promise<V2CommandAccepted> {
    if (!validAppCenterCommandRequestV2(input)) throw new AppCenterError(400, 'INVALID_ARGUMENT')
    const response = await fetcher('/studio/appcenter/v2/commands', {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
      signal,
    })
    if (response.status === 401) throw new AppCenterError(401, 'UNAUTHENTICATED')
    const value = await readBoundedJson(response, 64 << 10, 'APPCENTER_LIMIT_EXCEEDED', 'APPCENTER_SUBMISSION_UNKNOWN')
    if (validAppCenterCommandResponseV2(value)) {
      if (value.status === 'accepted') return value
      throw new AppCenterError(value.httpStatus, value.code)
    }
    if (!response.ok) {
      const code = value && typeof value === 'object' && 'code' in value && typeof value.code === 'string' && /^[A-Z][A-Z0-9_]{0,127}$/.test(value.code) ? value.code : 'APPCENTER_DEPENDENCY_UNAVAILABLE'
      throw new AppCenterError(response.status, code)
    }
    throw new AppCenterError(502, 'APPCENTER_SUBMISSION_UNKNOWN')
  }
}

/**
 * Starts the view read at boot alongside the session read. The controller
 * adopts it once and still decodes it against the confirmed identity.
 */
export function prefetchView(transport: AppCenterTransport, maxAge = 5000, now = () => Date.now()): AppCenterTransport {
  const started = now(), abort = new AbortController()
  let early: Promise<unknown> | null = transport.read(abort.signal)
  early.catch(() => undefined)
  // Abort only an unused early read; once adopted it belongs to its caller.
  let adopted = false
  const timer = setTimeout(() => { if (!adopted) { early = null; abort.abort() } }, maxAge)
  return {
    clock: transport.clock,
    refresh: transport.refresh,
    submitCommand: transport.submitCommand,
    async read(signal) {
      const first = early
      early = null
      clearTimeout(timer)
      if (first && !adopted && now() - started < maxAge) {
        adopted = true
        try { return await first } catch { /* fall back to a live read */ }
      } else if (!adopted) abort.abort()
      return transport.read(signal)
    },
  }
}
