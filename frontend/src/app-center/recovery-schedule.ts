import type { AppCenterState } from './controller'

export const RECOVERY_DELAYS_MS = [2000, 4000, 8000, 15000] as const

const NON_RETRYABLE_ERRORS = new Set(['UNAUTHENTICATED', 'PERMISSION_DENIED', 'FORBIDDEN'])

/** Installed dashboard Apps whose runtime observation is not known show "待确认" in the sidebar. */
export function hasUnknownInstalledService(state: AppCenterState): boolean {
  const items = state.value?.items
  if (!items?.length) return false
  return items.some(card =>
    card.installationQuality === 'known'
    && card.installation?.state === 'installed'
    && card.entry?.transport === 'dashboard'
    && card.service.quality !== 'known',
  )
}

export function needsRecoveryRefresh(state: AppCenterState): boolean {
  if (state.status === 'error') return !NON_RETRYABLE_ERRORS.has(state.error)
  if (state.status === 'ready') return hasUnknownInstalledService(state)
  return false
}

/**
 * Returns the next poll delay in milliseconds, or null when idle or exhausted.
 * Active lifecycle operations keep the 1500ms progress poll; transient view
 * errors or unknown service observations retry with bounded exponential backoff
 * up to RECOVERY_DELAYS_MS.length attempts, then wait for SSE hints or visibility.
 */
export function nextRefreshDelay(state: AppCenterState, hasActiveOp: boolean, recoveryAttempts: number): number | null {
  if (hasActiveOp) return 1500
  if (!needsRecoveryRefresh(state)) return null
  const attempt = Math.max(0, Math.floor(recoveryAttempts))
  if (attempt >= RECOVERY_DELAYS_MS.length) return null
  return RECOVERY_DELAYS_MS[attempt]
}
