import { validAppCenterView } from './schema.generated.ts'
import type { AppCenterCard, AppCenterScope, AppCenterView, V2CommandAccepted, V2CommandRequest } from './schema.generated'
import { patchCardProgress } from './v2-client.ts'
import type { ProgressEventV2 } from './v2-client'

export const SNAPSHOT_TTL_MS = 180_000

export type Identity = Pick<AppCenterScope, 'userId' | 'organizationId' | 'stationId'>
export interface AppCenterTransport {
  read(signal: AbortSignal): Promise<unknown>
  clock?(value: unknown): (() => number) | undefined
  refresh?(signal?: AbortSignal): Promise<unknown>
  submitCommand?(input: V2CommandRequest, signal?: AbortSignal): Promise<V2CommandAccepted>
}
export interface AppCenterState {
  status: 'idle' | 'loading' | 'empty' | 'ready' | 'error'
  value: AppCenterView | null
  refreshing: boolean
  stale: boolean
  error: string
}
export class AppCenterError extends Error {
  constructor(readonly status: number, readonly code: string) { super(code); this.name = 'AppCenterError' }
}
const invalid = (): never => { throw new AppCenterError(502, 'APPCENTER_INVALID_VIEW') }
const scopeMatches = (a: Identity, b: Identity) => a.userId === b.userId && a.organizationId === b.organizationId && a.stationId === b.stationId

export function snapshotExpired(view: Pick<AppCenterView, 'generatedAt' | 'syncedAt' | 'stale'>, now: number): boolean {
  if (!Number.isFinite(now) || view.stale) return true
  const basis = Date.parse(view.syncedAt ?? view.generatedAt)
  return !Number.isFinite(basis) || basis + SNAPSHOT_TTL_MS <= now
}

/** Shape is generated from central v2 schemas; the remaining checks bind one snapshot. */
export function decodeView(value: unknown, identity: Identity, _now?: number): AppCenterView {
  if (!validAppCenterView(value) || !scopeMatches(value.scope, identity)) return invalid()
  const generated = Date.parse(value.generatedAt)
  const synced = value.syncedAt === null ? generated : Date.parse(value.syncedAt)
  if (Number.isNaN(generated) || Number.isNaN(synced)) return invalid()
  const keys = new Set<string>(), groupNames = new Set<string>()
  for (const group of value.groups) {
    if (groupNames.has(group.id)) return invalid()
    groupNames.add(group.id)
  }
  for (const card of value.items) {
    if (keys.has(card.cardKey)) return invalid()
    keys.add(card.cardKey)
    if (card.openBinding && (card.state === 'not_installed' || card.openBinding.appVersion !== card.installedVersion)) {
      return invalid()
    }
    const actionKinds = new Set<string>()
    for (const action of card.actions) {
      if (actionKinds.has(action.kind)) return invalid()
      actionKinds.add(action.kind)
    }
  }
  return structuredClone(value)
}

/** True only when Core confirms an active installed record (excludes first-time pending/failed and unbound conflicts). */
export function isConfirmedInstalledCard(card: AppCenterCard): boolean {
  return card.state !== 'not_installed'
    && card.installedVersion !== null
    && card.stateReason !== 'INSTALL_INCOMPLETE'
    && card.stateReason !== 'BINDING_CONFLICT'
}

/** Counts, filters and launchers consume the same v2 cards; no App names or deployment guesses. */
export function selectCards(view: AppCenterView | null, query = '', group = 'all', filter = 'all', _fresh = true) {
  const all = view?.items ?? []
  const installed = isConfirmedInstalledCard
  const active = (card: AppCenterCard) => card.state === 'processing'
  const isPreinstalled = (card: AppCenterCard) => (card as AppCenterCard & { preinstalled?: boolean }).preinstalled === true
  const needle = query.trim().toLocaleLowerCase()
  const items = all.filter(card => (group === 'all' || card.display.groupId === group)
    && (filter === 'all' || filter === 'installed' && installed(card) || filter === 'active' && active(card))
    && (!needle || [card.display.name, card.display.description, card.appId, card.display.publisherId ?? '',
      ...(card.display.models ?? []), ...(card.display.capabilities ?? [])].some(text => text.toLocaleLowerCase().includes(needle))))
  return {
    items,
    preinstalled: items.filter(isPreinstalled),
    applications: items.filter(card => !isPreinstalled(card)),
    counts: {
      all: view ? all.length : null,
      installed: view ? all.filter(installed).length : null,
      active: view ? all.filter(active).length : null,
    },
  }
}

export function createAppCenterController(transport: AppCenterTransport, now = Date.now) {
  let state: AppCenterState = { status: 'idle', value: null, refreshing: false, stale: true, error: '' }
  let identity: Identity | null = null, generation = 0, pending: AbortController | null = null
  let inflight: Promise<void> | null = null
  let snapshotClock = now, suspended = false
  const currentTime = () => snapshotClock()
  const listeners = new Set<(state: AppCenterState) => void>()
  function publish(next: AppCenterState) { state = next; for (const listener of listeners) listener(state) }
  function cancel() { generation++; pending?.abort(); pending = null }
  function clear(next: Identity | null = null) {
    cancel(); identity = next ? { ...next } : null; snapshotClock = now; suspended = false
    publish({ status: 'idle', value: null, refreshing: false, stale: true, error: '' })
  }
  function expire() {
    if (state.value && !state.stale && snapshotExpired(state.value, currentTime())) {
      publish({ ...state, stale: true })
    }
  }
  function patchProgress(event: ProgressEventV2) {
    if (!state.value) return
    let changed = false
    const items = state.value.items.map(card => {
      const next = patchCardProgress(card, event)
      if (next !== card) changed = true
      return next
    })
    if (changed) publish({ ...state, value: { ...state.value, items } })
  }
  function canExecute(cardKey: string, actionKind: string, expectedRevision?: string): boolean {
    expire()
    if (suspended || !state.value || state.status === 'error') return false
    const card = state.value.items.find(c => c.cardKey === cardKey)
    if (!card) return false
    const normalizedKind = actionKind === 'force_upgrade' ? 'upgrade' : actionKind
    if (expectedRevision) {
      const matches = normalizedKind === 'open'
        ? (card.openBinding?.bindingRevision === expectedRevision || card.revision === expectedRevision)
        : card.revision === expectedRevision
      if (!matches) return false
    }
    return card.actions.some(action => action.kind === normalizedKind && action.enabled)
  }
  async function refresh(): Promise<void> {
    if (!identity) return
    suspended = false
    cancel()
    const epoch = generation, expected = { ...identity }, controller = new AbortController()
    pending = controller
    const timer = setTimeout(() => controller.abort(), 10000)
    publish({ ...state, status: state.value ? state.status : 'loading', refreshing: true, error: '' })
    try {
      const raw = await transport.read(controller.signal)
      if (epoch !== generation) return
      if (controller.signal.aborted) throw new AppCenterError(408, 'APPCENTER_TIMEOUT')
      const clock = transport.clock ? transport.clock(raw) : now
      if (!clock) return invalid()
      const at = clock()
      const value = decodeView(raw, expected, at)
      snapshotClock = clock
      publish({
        status: value.items.length ? 'ready' : 'empty',
        value,
        refreshing: false,
        stale: snapshotExpired(value, at),
        error: '',
      })
    } catch (error) {
      if (epoch !== generation) return
      const denied = error instanceof AppCenterError && (error.status === 401 || error.status === 403)
      publish({
        status: 'error',
        value: denied ? null : state.value,
        refreshing: false,
        stale: true,
        error: error instanceof AppCenterError ? error.code : 'APPCENTER_DEPENDENCY_UNAVAILABLE',
      })
    } finally { clearTimeout(timer); if (pending === controller) pending = null }
  }
  /** Reuses a read already running for this identity instead of restarting it. */
  function join(): Promise<void> {
    if (inflight && pending && !pending.signal.aborted) return inflight
    const run = refresh()
    inflight = run
    void run.finally(() => { if (inflight === run) inflight = null })
    return run
  }
  function dispose() { clear(); listeners.clear() }
  function suspend() {
    cancel()
    suspended = true
    const nextStale = state.value ? snapshotExpired(state.value, currentTime()) : true
    publish({ ...state, status: state.value ? state.status : 'idle', refreshing: false, stale: nextStale })
  }
  return {
    get state() { return state }, clear, refresh, join, expire, patchProgress, canExecute, currentTime, dispose, suspend,
    subscribe(listener: (state: AppCenterState) => void) { listeners.add(listener); listener(state); return () => { listeners.delete(listener) } },
  }
}
