import type { AppResponse } from './types'
import type { OpenedDashboard } from './web-client'

const FATAL_SESSION_ERROR_CODES = new Set([
  'DASHBOARD_DENIED',
  'DASHBOARD_SESSION_EXPIRED',
  'SESSION_EXPIRED',
  'UNAUTHENTICATED',
  'APP_STOPPED',
  'INVALID_DASHBOARD_BINDING',
  'DASHBOARD_UNSUPPORTED',
])

export function isDashboardSessionExpiredResponse(response: AppResponse): boolean {
  return response.status === 410
    && Boolean(response.data)
    && typeof response.data === 'object'
    && !Array.isArray(response.data)
    && (response.data as Record<string, unknown>).code === 'DASHBOARD_SESSION_EXPIRED'
}

export function isDashboardSessionExpiredError(cause: unknown): boolean {
  return cause instanceof Error && cause.message === 'DASHBOARD_SESSION_EXPIRED'
}

export function isFatalDashboardSessionError(cause: unknown): boolean {
  return cause instanceof Error && FATAL_SESSION_ERROR_CODES.has(cause.message)
}

export function isCompatibleDashboardSession(previous: OpenedDashboard, fresh: OpenedDashboard): boolean {
  if (previous.context.userId !== fresh.context.userId
    || previous.context.organizationId !== fresh.context.organizationId
    || previous.context.stationId !== fresh.context.stationId
    || previous.context.appId !== fresh.context.appId
    || previous.context.installationId !== fresh.context.installationId
    || previous.context.contextRevision !== fresh.context.contextRevision) {
    return false
  }
  if (previous.launch.appId !== fresh.launch.appId
    || previous.launch.installationId !== fresh.launch.installationId
    || previous.launch.appVersion !== fresh.launch.appVersion
    || previous.launch.artifactDigest !== fresh.launch.artifactDigest
    || previous.launch.adapter !== fresh.launch.adapter
    || previous.launch.sdkVersion !== fresh.launch.sdkVersion
    || previous.launch.contextRevision !== fresh.launch.contextRevision) {
    return false
  }
  const prevGrants = previous.launch.grantedCapabilities
  const nextGrants = fresh.launch.grantedCapabilities
  if (prevGrants.length !== nextGrants.length) return false
  const nextSet = new Set(nextGrants)
  return prevGrants.every(grant => nextSet.has(grant))
}

export interface SessionRecoveryOptions {
  initial: OpenedDashboard
  renew(staleSessionId: string, signal?: AbortSignal): Promise<OpenedDashboard>
  onRenewed?: (fresh: OpenedDashboard) => void
  onIncompatible?: (fresh: OpenedDashboard) => Promise<void> | void
  onFatalError?: (cause: unknown) => Promise<void> | void
}

/**
 * Coordinates single-flight recovery when a mounted dashboard receives
 * 410 DASHBOARD_SESSION_EXPIRED (e.g. Studio restart).
 * Compatible renewals transparently swap the session ID and retry once;
 * binding/version/permission changes trigger a clean host reopen.
 */
export function createSessionRecovery(options: SessionRecoveryOptions) {
  let current = options.initial
  let inflight: { staleId: string; promise: Promise<string> } | undefined

  async function recover(staleId: string, signal?: AbortSignal): Promise<string> {
    if (current.launch.dashboardSessionId !== staleId) {
      return current.launch.dashboardSessionId
    }
    if (inflight && inflight.staleId === staleId) {
      return inflight.promise
    }
    const promise = (async () => {
      let fresh: OpenedDashboard
      try {
        fresh = await options.renew(staleId, signal)
      } catch (cause) {
        if (isFatalDashboardSessionError(cause)) {
          await options.onFatalError?.(cause)
        }
        throw cause
      }
      await adopt(fresh)
      return fresh.launch.dashboardSessionId
    })().finally(() => {
      if (inflight?.staleId === staleId) inflight = undefined
    })
    inflight = { staleId, promise }
    return promise
  }

  async function adopt(fresh: OpenedDashboard) {
    if (!isCompatibleDashboardSession(current, fresh)) {
      await options.onIncompatible?.(fresh)
      throw new Error('DASHBOARD_SESSION_EXPIRED')
    }
    current = fresh
    options.onRenewed?.(fresh)
  }

  return {
    sessionId: () => current.launch.dashboardSessionId,
    expiresAt: () => current.launch.expiresAt,
    async refresh(inspect: (sessionId: string) => Promise<OpenedDashboard>, signal: AbortSignal) {
      const previous = current
      let fresh: OpenedDashboard
      try {
        fresh = await inspect(previous.launch.dashboardSessionId)
      } catch (cause) {
        if (signal.aborted || previous !== current) return
        if (isDashboardSessionExpiredError(cause)) {
          await recover(previous.launch.dashboardSessionId, signal)
          return
        }
        if (isFatalDashboardSessionError(cause)) await options.onFatalError?.(cause)
        throw cause
      }
      if (signal.aborted || previous !== current) return
      await adopt(fresh)
    },
    async runRequest(execute: (sessionId: string) => Promise<AppResponse>, signal?: AbortSignal): Promise<AppResponse> {
      const staleId = current.launch.dashboardSessionId
      const response = await execute(staleId)
      if (!isDashboardSessionExpiredResponse(response)) return response
      const nextId = await recover(staleId, signal)
      return execute(nextId)
    },
    async runOperation<T>(execute: (sessionId: string) => Promise<T>, signal?: AbortSignal): Promise<T> {
      const staleId = current.launch.dashboardSessionId
      try {
        return await execute(staleId)
      } catch (cause) {
        if (!isDashboardSessionExpiredError(cause)) throw cause
        const nextId = await recover(staleId, signal)
        return execute(nextId)
      }
    },
  }
}
