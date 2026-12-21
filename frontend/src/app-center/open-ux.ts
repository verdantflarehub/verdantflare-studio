import type { AppCenterCard, AppCenterView } from './schema.generated.ts'
import { openIntentV2 } from './v2-client.ts'
import type { OpenedDashboard } from '../app-dashboard/web-client.ts'

export type NoticeOriginView = 'directory' | 'runtime'

export interface RuntimeNoticeMessage {
  appId: string
  text: string
}

export interface NoticeScopeSnapshot {
  viewMode: NoticeOriginView
  appId: string
  selectedKey: string
  filter: string
  group: string
}

export interface ScopedNoticeController {
  readonly directoryMessage: string
  readonly runtimeMessage: RuntimeNoticeMessage | null
  readonly generation: number
  syncScope(next: NoticeScopeSnapshot): void
  setDirectoryMessage(text: string): void
  clearDirectoryMessage(): void
  setRuntimeMessage(appId: string, text: string): void
  clearRuntimeMessage(): void
  visibleRuntimeMessage(currentAppId: string | null | undefined, inRuntimeView: boolean): string
  captureOrigin(originView: NoticeOriginView, originAppId: string): {
    generation: number
    originView: NoticeOriginView
    originAppId: string
    selectedKey: string
  }
  applyAsyncOutcome(
    token: { generation: number; originView: NoticeOriginView; originAppId: string; selectedKey: string },
    errorText: string | null,
  ): void
}

/**
 * Isolates directory operation notices from single-app runtime notices so errors
 * never bleed across routes or inject stale async failures into another app.
 */
export function createScopedNoticeController(initial: NoticeScopeSnapshot): ScopedNoticeController {
  let directoryMessage = ''
  let runtimeMessage: RuntimeNoticeMessage | null = null
  let current: NoticeScopeSnapshot = { ...initial }
  let generation = 0

  return {
    get directoryMessage() { return directoryMessage },
    get runtimeMessage() { return runtimeMessage },
    get generation() { return generation },

    syncScope(next: NoticeScopeSnapshot) {
      const leavingDirectory = current.viewMode === 'directory' && next.viewMode !== 'directory'
      const directoryContextChanged = next.filter !== current.filter
        || next.group !== current.group
        || next.selectedKey !== current.selectedKey
      if (leavingDirectory || next.viewMode !== 'directory' || directoryContextChanged) {
        directoryMessage = ''
      }
      if (next.viewMode !== 'runtime' || (runtimeMessage && next.appId && runtimeMessage.appId !== next.appId) || !next.appId) {
        runtimeMessage = null
      }
      if (
        next.viewMode !== current.viewMode
        || next.appId !== current.appId
        || next.selectedKey !== current.selectedKey
        || next.filter !== current.filter
        || next.group !== current.group
      ) {
        generation++
      }
      current = { ...next }
    },

    setDirectoryMessage(text: string) {
      if (current.viewMode !== 'directory') return
      directoryMessage = text
    },

    clearDirectoryMessage() {
      directoryMessage = ''
    },

    setRuntimeMessage(appId: string, text: string) {
      if (current.viewMode !== 'runtime' || !appId || current.appId !== appId) return
      runtimeMessage = text ? { appId, text } : null
    },

    clearRuntimeMessage() {
      runtimeMessage = null
    },

    visibleRuntimeMessage(currentAppId: string | null | undefined, inRuntimeView: boolean): string {
      if (!inRuntimeView || !currentAppId || !runtimeMessage || runtimeMessage.appId !== currentAppId) return ''
      return runtimeMessage.text
    },

    captureOrigin(originView: NoticeOriginView, originAppId: string) {
      return {
        generation,
        originView,
        originAppId,
        selectedKey: current.selectedKey,
      }
    },

    applyAsyncOutcome(token, errorText) {
      if (token.generation !== generation) return
      if (token.originView === 'directory') {
        if (current.viewMode !== 'directory' || current.selectedKey !== token.selectedKey) return
        directoryMessage = errorText ?? ''
        return
      }
      if (current.viewMode !== 'runtime' || !token.originAppId || current.appId !== token.originAppId) return
      runtimeMessage = errorText ? { appId: token.originAppId, text: errorText } : null
    },
  }
}

export function matchesRuntimeTarget(card: AppCenterCard, id: string): boolean {
  if (!id || card.state === 'not_installed' || card.installedVersion === null) return false
  return card.openBinding?.installationId === id || card.appId === id
}

export interface OpenDashboardDependencies {
  getView(): AppCenterView | null
  isStale(): boolean
  canExecute(cardKey: string, kind: string, expectedRevision: string): boolean
  refreshForce(): Promise<void>
  openAppCenterV2(
    input: { schemaVersion: 2; cardKey: string; expectedBindingRevision: string },
    installationId: string,
    signal?: AbortSignal,
  ): Promise<OpenedDashboard>
  closeSession(sessionId: string): Promise<void>
}

// A deep link does not pass through the directory's refresh-before-open action.
// Re-read at most once. Never use a previously resolved installation after a refresh.
type DashboardAccess = Pick<OpenDashboardDependencies, 'getView' | 'isStale' | 'canExecute' | 'refreshForce'>

export async function resolveDashboardTarget(id: string, deps: DashboardAccess, signal: AbortSignal): Promise<string> {
  const initial = deps.getView()
  if (!initial || signal.aborted) throw new Error(signal.aborted ? 'REQUEST_CANCELLED' : 'APPCENTER_OPEN_UNAVAILABLE')
  const scope = JSON.stringify(initial.scope)
  for (let pass = 0; pass < 2; pass++) {
    const view = deps.getView()
    if (signal.aborted || !view || JSON.stringify(view.scope) !== scope) throw new Error('REQUEST_CANCELLED')
    const matches = view.items.filter(card => matchesRuntimeTarget(card, id))
    if (matches.length > 1) break
    const card = matches[0]
    if (card && !deps.isStale()) {
      if (openIntentV2(card, false) !== 'open') break
      if (!card.openBinding) throw new Error('DASHBOARD_UNAVAILABLE')
      const allowed = deps.canExecute(card.cardKey, 'open', card.openBinding.bindingRevision)
      // canExecute also advances the snapshot clock and checks suspension.
      if (allowed && !deps.isStale()) return card.openBinding.installationId
    }
    if (pass === 0) await deps.refreshForce()
  }
  throw new Error('APPCENTER_OPEN_UNAVAILABLE')
}

async function openDashboardOnce(
  id: string,
  deps: OpenDashboardDependencies,
  signal?: AbortSignal,
): Promise<OpenedDashboard> {
  const view = deps.getView()
  const card = view?.items.find(item => matchesRuntimeTarget(item, id))
  if (!view || !card || openIntentV2(card, deps.isStale()) !== 'open') {
    throw new Error('APPCENTER_OPEN_UNAVAILABLE')
  }
  if (!card.openBinding) {
    throw new Error('DASHBOARD_UNAVAILABLE')
  }
  if (!deps.canExecute(card.cardKey, 'open', card.openBinding.bindingRevision)) {
    throw new Error('APPCENTER_OPEN_UNAVAILABLE')
  }
  const opened = await deps.openAppCenterV2({
    schemaVersion: 2,
    cardKey: card.cardKey,
    expectedBindingRevision: card.openBinding.bindingRevision,
  }, card.openBinding.installationId, signal)
  const current = deps.getView()
  if (
    signal?.aborted
    || !current
    || JSON.stringify(current.scope) !== JSON.stringify(view.scope)
    || opened.context.contextRevision !== view.scope.authorizationEpoch
    || opened.context.userId !== view.scope.userId
    || opened.context.organizationId !== view.scope.organizationId
    || opened.context.stationId !== view.scope.stationId
    || opened.launch.appVersion !== card.installedVersion
    || opened.launch.appId !== card.appId
  ) {
    await deps.closeSession(opened.launch.dashboardSessionId).catch(() => undefined)
    throw new Error(signal?.aborted ? 'REQUEST_CANCELLED' : 'APPCENTER_BINDING_CHANGED')
  }
  return opened
}

/**
 * Executes v2/open and retries at most once via a forced view refresh when a
 * rolling upgrade or cache skew returns 409 APPCENTER_BINDING_CHANGED.
 */
export async function openDashboardWithSingleBindingRetry(
  id: string,
  deps: OpenDashboardDependencies,
  signal?: AbortSignal,
): Promise<OpenedDashboard> {
  try {
    return await openDashboardOnce(id, deps, signal)
  } catch (error) {
    const code = error instanceof Error ? error.message : ''
    if (signal?.aborted || code !== 'APPCENTER_BINDING_CHANGED') {
      throw error
    }
    await deps.refreshForce()
    if (signal?.aborted) throw new Error('REQUEST_CANCELLED')
    return await openDashboardOnce(id, deps, signal)
  }
}
