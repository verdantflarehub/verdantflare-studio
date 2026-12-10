import type { AppCenterState } from './controller'

export const ACTIVE_OP_DELAY_MS = 10000
export const RECOVERY_DELAYS_MS = [2000, 4000, 8000, 15000] as const

const NON_RETRYABLE_ERRORS = new Set(['UNAUTHENTICATED', 'PERMISSION_DENIED', 'FORBIDDEN'])

/** v2 projects deterministic 5 states from DB facts and SyncHub; no unknown service quality exists. */
export function hasUnknownInstalledService(_state: AppCenterState): boolean {
  return false
}

export function needsRecoveryRefresh(state: AppCenterState): boolean {
  if (state.status === 'error') return !NON_RETRYABLE_ERRORS.has(state.error)
  if (state.status === 'ready') return state.stale || hasUnknownInstalledService(state)
  return false
}

/**
 * Returns whether the current view needs fallback active-operation polling.
 * Directory views rely on v2 SSE snapshot/progress events instead of polling
 * the full view whenever any unrelated card is processing; fallback polling
 * stays scoped to locally submitted commands or an explicitly opened detail card.
 */
export function hasScopedActiveOp(
  state: AppCenterState,
  detailKey: string,
  hasLocalPendingCommand: boolean,
): boolean {
  if (hasLocalPendingCommand) return true
  if (!detailKey) return false
  const card = state.value?.items.find(item => item.cardKey === detailKey)
  return card?.state === 'processing'
}

/**
 * Returns the next poll delay in milliseconds, or null when idle or exhausted.
 * Scoped active lifecycle operations use a low-frequency 10s fallback poll
 * alongside SSE events; transient view errors retry with bounded exponential
 * backoff up to RECOVERY_DELAYS_MS.length attempts.
 */
export function nextRefreshDelay(state: AppCenterState, hasActiveOp: boolean, recoveryAttempts: number): number | null {
  if (hasActiveOp) return ACTIVE_OP_DELAY_MS
  if (!needsRecoveryRefresh(state)) return null
  const attempt = Math.max(0, Math.floor(recoveryAttempts))
  if (attempt >= RECOVERY_DELAYS_MS.length) return null
  return RECOVERY_DELAYS_MS[attempt]
}
