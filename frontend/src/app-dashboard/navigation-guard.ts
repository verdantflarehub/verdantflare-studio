/** Permission inspection must not let a late request overwrite browser Back. */
export async function inspectNavigation(
  signal: AbortSignal,
  location: () => string,
  inspect: () => Promise<unknown>,
): Promise<void> {
  signal.throwIfAborted()
  const initial = location()
  await inspect()
  signal.throwIfAborted()
  if (location() !== initial) throw new Error('NAVIGATION_SUPERSEDED')
}

export type NavigationOutcome = 'ok' | 'reopen'

/**
 * Inspects dashboard authorization before committing a child-app navigation.
 * When the short-lived dashboard session has expired (410 DASHBOARD_SESSION_EXPIRED)
 * and the navigation was neither cancelled nor superseded by browser Back, returns
 * 'reopen' so the host revokes the stale instance and opens a fresh authenticated
 * session directly at the requested destination.
 */
export async function inspectNavigationOrReopen(
  signal: AbortSignal,
  location: () => string,
  inspect: () => Promise<unknown>,
): Promise<NavigationOutcome> {
  signal.throwIfAborted()
  const initial = location()
  let expired = false
  try {
    await inspect()
  } catch (cause) {
    if (cause instanceof Error && cause.message === 'DASHBOARD_SESSION_EXPIRED') {
      expired = true
    } else {
      throw cause
    }
  }
  signal.throwIfAborted()
  if (location() !== initial) throw new Error('NAVIGATION_SUPERSEDED')
  return expired ? 'reopen' : 'ok'
}
