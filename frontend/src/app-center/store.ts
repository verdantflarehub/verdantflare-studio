import { upgradeStatus } from './upgrade'
import { defineStore } from 'pinia'
import { onScopeDispose, shallowReactive, shallowRef, watch } from 'vue'
import { useHostStore } from '../platform/hostStore'
import { AppCenterError, createAppCenterController } from './controller'
import { createAppCenterTransport, prefetchView } from './transport'
import { createSharedRefresh } from './refresh'
import {
  createInMemoryIdempotencyKey,
  createV2Calibration,
  DESKTOP_FALLBACK_INTERVAL_MS,
  subscribeAppCenterV2Events,
} from './v2-client'
import { hasScopedActiveOp, needsRecoveryRefresh, nextRefreshDelay } from './recovery-schedule'
import { isDesktopHost } from '../platform/desktop'
import { probeServerBuild } from '../platform/versionGuard'
import type { CommandState } from './commands'
import type { OperationProgress } from './operation-progress'
import type { AppCenterCard, V2CommandRequest, V2CommonLifecycleAction } from './schema.generated'

const LIFECYCLE_ACTIONS = new Set<V2CommonLifecycleAction>(['install', 'upgrade', 'start', 'stop', 'restart', 'remove'])

/** One v2 snapshot, SSE event stream, and command owner shared by directory, details and launchers. */
export const useAppCenterStore = defineStore('appcenter', () => {
  const host = useHostStore()
  const baseTransport = createAppCenterTransport()
  const appTransport = isDesktopHost() ? baseTransport : prefetchView(baseTransport)
  const controller = createAppCenterController(appTransport)
  const state = shallowRef(controller.state), consumers = new Set<string>()
  const commandState = shallowRef<CommandState>({ items: [], loading: false, error: '', preparing: false })
  const operationState = shallowRef<OperationProgress>({ value: null, busy: false, stale: false, error: '' })
  let detailKey = '', progressVisible = true

  function setDetail(key: string) {
    detailKey = key
    if (key && progressVisible && visible()) schedule()
  }
  function setProgressVisible(active: boolean) {
    progressVisible = active
    if (!active) sharedRefresh.invalidate()
    else if (visible()) schedule()
  }

  const submissions = shallowReactive(new Map<string, string>())
  const isSubmitting = (cardKey: string) => submissions.has(cardKey)

  async function execute(card: AppCenterCard, actionInput: string, options?: { purgeData?: boolean; previewToken?: string }) {
    if (actionInput === 'upgrade' && !options?.previewToken) throw new AppCenterError(409, 'STALE_REVISION')
    const normalized = (actionInput === 'delete' ? 'remove' : actionInput) as V2CommonLifecycleAction
    if (!LIFECYCLE_ACTIONS.has(normalized)) throw new AppCenterError(400, 'ACTION_UNSUPPORTED')
    if (isSubmitting(card.cardKey)) throw new AppCenterError(409, 'OPERATION_IN_PROGRESS')
    if (!controller.canExecute(card.cardKey, normalized, card.revision)) {
      throw new AppCenterError(409, 'STALE_REVISION')
    }
    const targetVersion = normalized === 'install'
      ? (card.candidateVersion ?? card.installedVersion)
      : normalized === 'upgrade'
        ? card.candidateVersion
        : null
    if ((normalized === 'install' || normalized === 'upgrade') && !targetVersion) {
      throw new AppCenterError(400, 'INVALID_ARGUMENT')
    }
    const reqOptions = normalized === 'remove' && options?.purgeData !== undefined
      ? { purgeData: options.purgeData }
      : normalized === 'upgrade'
        ? { previewToken: options?.previewToken }
        : undefined
    const req: V2CommandRequest = {
      schemaVersion: 2,
      requestId: createInMemoryIdempotencyKey(),
      idempotencyKey: createInMemoryIdempotencyKey(),
      cardKey: card.cardKey,
      action: normalized,
      expectedRevision: card.revision,
      targetVersion,
      ...(reqOptions ? { options: reqOptions } : {}),
    }
    submissions.set(card.cardKey, req.requestId)
    commandState.value = { ...commandState.value, preparing: true, error: '' }
    try {
      // Bound the acknowledgement wait. A timeout does not cancel the server operation.
      const signal = AbortSignal.timeout(30_000)
      let unknown = false
      const key = normalized === 'upgrade' ? 'vf.upgrade.' + JSON.stringify([state.value.value?.scope, card.cardKey, targetVersion]) : ''
      const original = key && sessionStorage.getItem(key)
      if (original) {
        const op = await upgradeStatus(original, card.appId, targetVersion!).catch(() => null)
        if (!op) throw new AppCenterError(504, 'APPCENTER_SUBMISSION_UNKNOWN')
        if (op.status === 'failed' || op.status === 'succeeded') sessionStorage.removeItem(key)
        await sharedRefresh.refreshLatest()
        return
      }
      if (key) sessionStorage.setItem(key, req.idempotencyKey)
      try {
        await baseTransport.submitCommand!(req, signal)
        if (key) sessionStorage.removeItem(key)
      } catch (error) {
        if (!signal.aborted && error instanceof AppCenterError && error.code !== 'APPCENTER_SUBMISSION_UNKNOWN' && error.status < 500) {
          if (key) sessionStorage.removeItem(key)
          throw error
        }
        unknown = true
        if (key && await upgradeStatus(req.idempotencyKey, card.appId, targetVersion!).catch(() => null)) {
          sessionStorage.removeItem(key)
          unknown = false
        }
      }
      if (submissions.get(card.cardKey) !== req.requestId) return
      await sharedRefresh.refreshLatest()
      if (unknown) throw new AppCenterError(504, 'APPCENTER_SUBMISSION_UNKNOWN')
    } finally {
      // A session change can give the same card to a newer request.
      if (submissions.get(card.cardKey) === req.requestId) {
        submissions.delete(card.cardKey)
        commandState.value = { ...commandState.value, preparing: submissions.size > 0 }
        schedule()
      }
    }
  }

  async function resumeCommand(_key: string) { await refresh(true) }
  async function dismissCommand(_key: string) { commandState.value = { items: [], loading: false, error: '', preparing: false } }

  const openBindings = new Map<string, { revision: string; payload?: unknown }>()
  function pinOpen(id: string, binding: string, payload?: unknown) { openBindings.set(id, { revision: binding, payload }) }
  function takeOpenBinding(id: string) { const binding = openBindings.get(id); openBindings.delete(id); return binding?.revision }
  function takeOpenEntry<T = unknown>(id: string) { const binding = openBindings.get(id); openBindings.delete(id); return binding as { revision: string; payload?: T } | undefined }

  let timer: ReturnType<typeof setTimeout> | undefined
  let recoveryAttempts = 0
  const visible = () => consumers.size > 0 && !document.hidden

  controller.subscribe(next => {
    state.value = next
    if (next.status === 'ready' && !needsRecoveryRefresh(next)) recoveryAttempts = 0
    if (next.error === 'UNAUTHENTICATED' && host.connected && host.sessionStatus !== 'loading') void host.init()
    if (!next.refreshing && visible() && host.connected) schedule()
  })

  const sharedRefresh = createSharedRefresh(async () => {
    await controller.join()
  }, schedule)

  const navHintListeners = new Set<() => void>()
  function onNavigationHint(listener: () => void) { navHintListeners.add(listener); return () => { navHintListeners.delete(listener) } }

  const calibration = createV2Calibration(
    () => visible() && host.connected ? sharedRefresh.refreshLatest() : Promise.resolve(),
    !isDesktopHost() && typeof EventSource !== 'undefined'
      ? handlers => subscribeAppCenterV2Events({
        onSnapshot: ev => {
          void probeServerBuild()
          handlers.onSnapshot(ev)
          for (const listener of navHintListeners) listener()
        },
        onProgress: handlers.onProgress,
      })
      : undefined,
    ev => controller.patchProgress(ev),
    DESKTOP_FALLBACK_INTERVAL_MS,
  )

  function syncCalibration() {
    const who = host.identity
    const scope = visible() && host.connected && who.user_id && who.organization_id && who.station_id
      ? JSON.stringify([who.user_id, who.organization_id, who.station_id, who.session_id, who.policy_version, who.revocation_version, who.roles, who.scopes]) : null
    calibration.activate(scope)
  }

  function hasPageConsumer() {
    for (const owner of consumers) {
      if (owner !== 'navigation' && owner !== 'directory-menu') return true
    }
    return false
  }

  function schedule() {
    timer !== undefined && clearTimeout(timer)
    timer = undefined
    if (!visible() || !host.connected) return
    const hasActiveOp = hasPageConsumer() && hasScopedActiveOp(state.value, detailKey, commandState.value.preparing)
    const delay = nextRefreshDelay(state.value, hasActiveOp, recoveryAttempts)
    if (delay === null) return
    const isRecovery = !hasActiveOp
    timer = setTimeout(() => {
      if (isRecovery) recoveryAttempts++
      void refresh(false)
    }, delay)
  }

  /** Opening needs only a current view. */
  function ensureView(): Promise<void> {
    if (state.value.value && state.value.status !== 'error') return Promise.resolve()
    return controller.join()
  }

  async function refresh(force = false): Promise<void> {
    if (force && host.connected) {
      await baseTransport.refresh?.().catch(() => undefined)
      return visible() ? sharedRefresh.refreshLatest() : controller.refresh()
    }
    return visible() ? sharedRefresh.refresh() : Promise.resolve()
  }

  function changedVisibility() {
    timer !== undefined && clearTimeout(timer)
    timer = undefined
    syncCalibration()
    if (visible()) { recoveryAttempts = 0; void refresh() }
    else { recoveryAttempts = 0; sharedRefresh.invalidate(); controller.suspend() }
  }

  function setVisible(owner: string, active: boolean) {
    const wasVisible = visible()
    if (active) consumers.add(owner); else consumers.delete(owner)
    if (wasVisible !== visible()) changedVisibility()
    else if (visible()) schedule()
  }

  function clear() {
    recoveryAttempts = 0
    calibration.activate(null)
    timer !== undefined && clearTimeout(timer)
    timer = undefined
    sharedRefresh.invalidate()
    submissions.clear()
    commandState.value = { items: [], loading: false, error: '', preparing: false }
    operationState.value = { value: null, busy: false, stale: false, error: '' }
    openBindings.clear()
    controller.clear()
  }

  watch(() => JSON.stringify([host.identity.user_id, host.identity.organization_id, host.identity.station_id, host.identity.session_id, host.identity.policy_version, host.identity.revocation_version, host.identity.roles, host.identity.scopes]), () => {
    const who = host.identity
    sharedRefresh.invalidate()
    openBindings.clear()
    submissions.clear()
    commandState.value = { items: [], loading: false, error: '', preparing: false }
    const identity = who.user_id && who.organization_id && who.station_id
      ? { userId: who.user_id, organizationId: who.organization_id, stationId: who.station_id } : null
    controller.clear(identity)
    syncCalibration()
    if (visible()) void refresh()
  }, { immediate: true, flush: 'sync' })

  watch(() => host.connected, connected => {
    syncCalibration()
    if (!connected) { timer !== undefined && clearTimeout(timer); sharedRefresh.invalidate(); controller.suspend() }
    else if (visible()) void refresh()
  }, { flush: 'sync' })

  document.addEventListener('visibilitychange', changedVisibility)
  window.addEventListener('studio:logout', clear)
  onScopeDispose(() => {
    navHintListeners.clear()
    calibration.dispose()
    timer !== undefined && clearTimeout(timer)
    sharedRefresh.invalidate()
    controller.dispose()
    document.removeEventListener('visibilitychange', changedVisibility)
    window.removeEventListener('studio:logout', clear)
  })

  return {
    state, commandState, operationState, ensureView, setDetail, setProgressVisible,
    execute, isSubmitting, resumeCommand, dismissCommand, refresh, clear, setVisible, onNavigationHint,
    pinOpen, takeOpenBinding, takeOpenEntry, canExecute: controller.canExecute, currentTime: controller.currentTime,
  }
})
