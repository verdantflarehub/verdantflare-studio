/**
 * AppCenter v2 client: dual SSE events (snapshot + card-local progress),
 * desktop 90s fallback calibration, and in-memory idempotency keys.
 */

export type AppStateV2 = 'not_installed' | 'running' | 'stopped' | 'abnormal' | 'processing'
export type StateReasonV2 =
  | 'START_TIMEOUT'
  | 'PROBE_FAILED'
  | 'UPGRADE_FAILED'
  | 'INSTALL_INCOMPLETE'
  | 'STOP_FAILED'
  | 'BINDING_CONFLICT'
export type DesiredStateV2 = 'running' | 'stopped'
export type LifecycleActionV2 = 'install' | 'upgrade' | 'start' | 'stop' | 'restart' | 'remove'
export type ActionKindV2 = LifecycleActionV2 | 'open'
export type ProgressVerbV2 = 'installing' | 'upgrading' | 'starting' | 'stopping' | 'restarting' | 'removing'
export type ProgressStepV2 = 'downloading' | 'deploying' | 'waiting_start'

export interface ProgressV2 {
  operationId: string
  verb: ProgressVerbV2
  stepIndex: number
  step: ProgressStepV2
  downloadedBytes: number
  totalBytes: number | null
  startedAt: string
  deadlineAt: string
}

export interface LastOperationV2 {
  operationId: string
  action: LifecycleActionV2
  result: 'succeeded' | 'failed' | 'timed_out'
  reasonCode: string | null
  message: string | null
  finishedAt: string
}

export interface ActionV2 {
  kind: ActionKindV2
  enabled: boolean
  reasonCode: string | null
  placement: 'primary' | 'inline' | 'menu'
  variant: 'default' | 'retry' | 'adopt'
  options?: {
    purgeDataAvailable?: boolean
    forceConfirmation?: boolean
  }
}

export interface CardV2 {
	/** Studio attaches this from verified registrations; Core omits it. */
	openBinding?: OpenBindingV2 | null
  cardKey: string
  appId: string
  revision: string
  display: {
    name: string
    description: string
    groupId: string
    publisherId: string | null
    iconRef: string | null
    resourceTags: { kind: 'cpu' | 'gpu' | 'models'; value: number; unit: string; sourceRef: string }[]
    models?: string[]
    capabilities?: string[]
    disabledReason?: string | null
  }
  installedVersion: string | null
  candidateVersion: string | null
  updateAvailable: boolean
  state: AppStateV2
  stateReason: StateReasonV2 | null
  stateMessage: string | null
  desiredState: DesiredStateV2 | null
  progress: ProgressV2 | null
  lastOperation: LastOperationV2 | null
  actions: ActionV2[]
}

export interface OpenBindingV2 {
  installationId: string
  appVersion: string
  entryId: 'dashboard'
  transport: 'dashboard'
  bindingRevision: string
  installationRevision: number
  releaseRevision: string
  artifactDigest: string
}

const legacyWorkspaceAppIdsV2 = new Set([
  'image-mcp',
  'image-mcp-server',
  'video-mcp',
  'video-mcp-server',
  'blender',
])

export function isLegacyWorkspaceAppV2(appId: string): boolean {
  return legacyWorkspaceAppIdsV2.has(appId)
}

const nonOpenableAbnormalReasons = new Set([
  'BINDING_CONFLICT',
  'WORKLOAD_BINDING_CONFLICT',
  'MULTIPLE_WORKLOAD_BINDINGS',
  'MULTIPLE_INSTALLATIONS',
  'FOREIGN_WORKLOAD',
  'OPERATION_CONFLICT',
  'INSTALL_INCOMPLETE',
])

/**
 * A stopped app enters the host interstitial without creating a Dashboard session;
 * an installed abnormal app (D1 Option A) enters the host workspace showing the
 * top abnormal notice bar even when the light control plane is unreachable.
 */
export function openIntentV2(card: CardV2, stale = false): 'open' | 'start' | 'unavailable' {
  if (stale || card.installedVersion == null
    || (card.openBinding != null && card.openBinding.appVersion !== card.installedVersion)
    || !card.actions.some(action => action.kind === 'open' && action.enabled)) {
    return 'unavailable'
  }
  if (card.state === 'running') return (card.openBinding || isLegacyWorkspaceAppV2(card.appId)) ? 'open' : 'unavailable'
  if (card.state === 'stopped') return 'start'
  if (card.state === 'abnormal' && !nonOpenableAbnormalReasons.has(card.stateReason ?? '')) {
    return 'open'
  }
  return 'unavailable'
}

export interface ViewV2 {
  schemaVersion: 2
  requestId: string
  scope: {
    userId: string
    organizationId: string
    stationId: string
    authorizationEpoch: string
  }
  revision: string
  generatedAt: string
  syncedAt: string | null
  stale: boolean
  groups: { id: string; label: string; order: number }[]
  items: CardV2[]
}

export interface SnapshotEventV2 {
  schemaVersion: 2
  type: 'snapshot'
  revision: string
  cause: 'periodic' | 'first_subscriber' | 'manual_refresh' | 'operation_terminal'
  emittedAt: string
}

export interface ProgressEventV2 {
  schemaVersion: 2
  type: 'progress'
  cardKey: string
  appId: string
  progress: ProgressV2
  emittedAt: string
}

export const DESKTOP_FALLBACK_INTERVAL_MS = 90_000

/** Generates an in-memory 24-char idempotency key for a user-initiated action. */
export function createInMemoryIdempotencyKey(): string {
  const bytes = new Uint8Array(16)
  if (globalThis.crypto?.getRandomValues) {
    globalThis.crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
  }
  return Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
}

/**
 * Applies a card-local progress SSE event without triggering a full view pull.
 * Rejects events for non-matching cards, stale operationIds, terminal cards,
 * or regressive downloadedBytes.
 */
export function patchCardProgress(card: CardV2, event: ProgressEventV2): CardV2 {
  if (card.cardKey !== event.cardKey || card.appId !== event.appId) return card
  // Terminal or non-processing cards must never regress back into processing via a late progress event.
  if (card.state !== 'processing' || !card.progress) return card
  if (card.progress.operationId !== event.progress.operationId) return card
  if (event.progress.downloadedBytes < card.progress.downloadedBytes) return card
  if (event.progress.totalBytes !== null && event.progress.downloadedBytes > event.progress.totalBytes) return card
  return {
    ...card,
    progress: { ...event.progress },
  }
}

export interface V2EventHandlers {
  onSnapshot: (event: SnapshotEventV2) => void
  onProgress: (event: ProgressEventV2) => void
}

/**
 * Subscribes to /studio/appcenter/v2/events.
 * - `snapshot` events prompt a single view read.
 * - `progress` events patch only the target card locally (never triggering view reads).
 */
export function subscribeAppCenterV2Events(
  handlers: V2EventHandlers,
  factory: () => EventSource = () => new EventSource('/studio/appcenter/v2/events'),
): () => void {
  let stopped = false
  let current: EventSource | undefined
  let retry: ReturnType<typeof setTimeout> | undefined

  function connect() {
    if (stopped) return
    try {
      const stream = factory()
      current = stream
      const failed = () => {
        if (stopped || current !== stream) return
        current = undefined
        stream.close()
        retry = setTimeout(connect, 10_000)
      }
      stream.addEventListener('snapshot', (ev: MessageEvent) => {
        if (stopped || current !== stream) return
        try {
          const parsed = JSON.parse(String(ev.data)) as SnapshotEventV2
          if (parsed?.schemaVersion === 2 && parsed.type === 'snapshot' && typeof parsed.revision === 'string') {
            handlers.onSnapshot(parsed)
          }
        } catch {
          failed()
        }
      })
      stream.addEventListener('progress', (ev: MessageEvent) => {
        if (stopped || current !== stream) return
        try {
          const parsed = JSON.parse(String(ev.data)) as ProgressEventV2
          if (parsed?.schemaVersion === 2 && parsed.type === 'progress' && parsed.progress?.operationId) {
            handlers.onProgress(parsed)
          }
        } catch {
          // Ignore malformed progress frame without tearing down SSE.
        }
      })
      stream.onerror = failed
    } catch {
      retry = setTimeout(connect, 10_000)
    }
  }

  connect()
  return () => {
    stopped = true
    if (retry !== undefined) clearTimeout(retry)
    current?.close()
    current = undefined
  }
}

/**
 * Desktop host fallback calibration: only runs a 90-second view timer when
 * EventSource is unavailable.
 */
export function createV2Calibration(
  readView: () => Promise<void>,
  subscribe?: (handlers: V2EventHandlers) => () => void,
  onProgress?: (event: ProgressEventV2) => void,
  fallbackIntervalMs = DESKTOP_FALLBACK_INTERVAL_MS,
) {
  let scope: string | null = null
  let epoch = 0
  let stop: (() => void) | undefined
  let timer: ReturnType<typeof setInterval> | undefined

  function activate(next: string | null) {
    if (next === scope) return
    epoch++
    scope = next
    if (timer !== undefined) clearInterval(timer)
    timer = undefined
    stop?.()
    stop = undefined
    if (!next) return
    const generation = epoch
    const triggerRead = () => {
      if (generation === epoch) void readView().catch(() => undefined)
    }
    triggerRead()
    if (!subscribe) {
      timer = setInterval(triggerRead, fallbackIntervalMs)
      return
    }
    try {
      stop = subscribe({
        onSnapshot: () => triggerRead(),
        onProgress: ev => {
          if (generation === epoch) onProgress?.(ev)
        },
      })
    } catch {
      timer = setInterval(triggerRead, fallbackIntervalMs)
    }
  }

  return { activate, dispose: () => activate(null) }
}
