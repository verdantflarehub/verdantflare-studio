import type { NavigationEnvelope } from '../navigation/controller'
import type { OpenedDashboard } from '../app-dashboard/web-client'

export function registeredEntry(menu: NavigationEnvelope | null, target: string) {
  if (menu?.mode !== 'preinstalled') return
  return menu.projection.entries.find(entry => entry.installationId === target || entry.appId === target)
}

type Client = {
  open(id: string, signal?: AbortSignal): Promise<OpenedDashboard>
  close(sessionId: string, signal?: AbortSignal): Promise<void>
}

// The Dashboard service reauthorizes the installation. Discard a response if
// the session, registration or access scope changed while opening it.
export async function openRegisteredDashboard(id: string, read: () => NavigationEnvelope | null, client: Client, signal?: AbortSignal) {
  const menu = read()
  const entry = registeredEntry(menu, id)
  if (!entry || entry.installationId !== id || !menu || signal?.aborted) throw new Error('APPCENTER_BINDING_CHANGED')
  const opened = await client.open(id, signal)
  const current = read()
  const latest = registeredEntry(current, id)
  const { context, launch } = opened
  const matches = [menu.projection.scope, current?.projection.scope].every(scope =>
    scope && scope.userId === context.userId && scope.organizationId === context.organizationId
    && scope.stationId === context.stationId && scope.authorizationEpoch === context.contextRevision)
  if (!matches || signal?.aborted || latest?.installationId !== id || latest.appId !== entry.appId
      || latest.appVersion !== entry.appVersion || latest.entryId !== entry.entryId
      || launch.installationId !== id || launch.appId !== entry.appId || launch.appVersion !== entry.appVersion) {
    await client.close(launch.dashboardSessionId, AbortSignal.timeout(5000)).catch(() => undefined)
    throw new Error(signal?.aborted ? 'REQUEST_CANCELLED' : 'APPCENTER_BINDING_CHANGED')
  }
  return opened
}
