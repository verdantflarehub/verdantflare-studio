import assert from 'node:assert/strict'
import test from 'node:test'
import { createPinia, setActivePinia } from 'pinia'
import { ACTIVE_OP_DELAY_MS, RECOVERY_DELAYS_MS, hasScopedActiveOp, hasUnknownInstalledService, needsRecoveryRefresh, nextRefreshDelay } from '../src/app-center/recovery-schedule.ts'
import { displayStatusLabel, statusLabels } from '../src/app-center/labels.ts'
import type { AppCenterState } from '../src/app-center/controller.ts'
import type { AppCenterCard, AppCenterView } from '../src/app-center/schema.generated.ts'

const digest = `sha256:${'a'.repeat(64)}`

function card(overrides: Partial<AppCenterCard> = {}): AppCenterCard {
  return {
    cardKey: 'world',
    appId: 'world',
    revision: digest,
    installedVersion: '0.1.73',
    candidateVersion: '0.1.73',
    updateAvailable: false,
    state: 'running',
    stateReason: null,
    stateMessage: null,
    desiredState: 'running',
    progress: null,
    lastOperation: null,
    openBinding: {
      installationId: '01960000-0000-7000-8000-000000000001',
      appVersion: '0.1.73',
      entryId: 'dashboard',
      transport: 'dashboard',
      bindingRevision: digest,
      installationRevision: 1,
      releaseRevision: digest,
      artifactDigest: digest,
    },
    display: { name: '数字世界', description: '', groupId: 'core', publisherId: 'vf', iconRef: null, resourceTags: [] },
    actions: [{ kind: 'open', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' }],
    ...overrides,
  }
}

function stateOf(status: AppCenterState['status'], items: AppCenterCard[] = [], error = status === 'error' ? 'APPCENTER_TIMEOUT' : ''): AppCenterState {
  const value = items.length ? ({ items } as unknown as AppCenterView) : null
  return { status, value, refreshing: false, stale: status === 'error', error }
}

test('nextRefreshDelay uses low-frequency 10s fallback polling for scoped active operations', () => {
  assert.equal(nextRefreshDelay(stateOf('ready', [card()]), true, 0), ACTIVE_OP_DELAY_MS)
  assert.equal(nextRefreshDelay(stateOf('error', [card()]), true, 9), ACTIVE_OP_DELAY_MS)
})

test('hasScopedActiveOp does not poll full directory view for unrelated processing cards', () => {
  const processingCard = card({
    cardKey: 'midjourney',
    appId: 'midjourney',
    state: 'processing',
    progress: {
      operationId: '01960000-0000-7000-8000-000000000010',
      verb: 'restarting',
      stepIndex: 3,
      step: 'waiting_start',
      downloadedBytes: 0,
      totalBytes: null,
      startedAt: '2026-12-09T00:00:00Z',
      deadlineAt: '2026-12-09T00:03:00Z',
    },
  })
  const ready = stateOf('ready', [card(), processingCard])
  assert.equal(hasScopedActiveOp(ready, '', false), false)
  assert.equal(hasScopedActiveOp(ready, 'world', false), false)
  assert.equal(hasScopedActiveOp(ready, 'midjourney', false), true)
  assert.equal(hasScopedActiveOp(ready, '', true), true)
})

test('nextRefreshDelay returns null when ready and fresh, but recovers when snapshot is stale', () => {
  const ready = stateOf('ready', [card()])
  assert.equal(hasUnknownInstalledService(ready), false)
  assert.equal(needsRecoveryRefresh(ready), false)
  assert.equal(nextRefreshDelay(ready, false, 0), null)

  const staleReady = { ...ready, stale: true }
  assert.equal(needsRecoveryRefresh(staleReady), true)
  assert.equal(nextRefreshDelay(staleReady, false, 0), 2000)
})

test('nextRefreshDelay uses bounded exponential backoff on transient view errors and stops after max attempts', () => {
  const errored = stateOf('error', [card()])
  assert.equal(needsRecoveryRefresh(errored), true)
  assert.equal(nextRefreshDelay(errored, false, 0), 2000)
  assert.equal(nextRefreshDelay(errored, false, 1), 4000)
  assert.equal(nextRefreshDelay(errored, false, 2), 8000)
  assert.equal(nextRefreshDelay(errored, false, 3), 15000)
  assert.equal(nextRefreshDelay(errored, false, RECOVERY_DELAYS_MS.length), null)
  assert.equal(nextRefreshDelay(errored, false, 9), null)
})

test('nextRefreshDelay does not retry authentication or permission errors', () => {
  for (const code of ['UNAUTHENTICATED', 'PERMISSION_DENIED', 'FORBIDDEN']) {
    const denied = stateOf('error', [card()], code)
    assert.equal(needsRecoveryRefresh(denied), false)
    assert.equal(nextRefreshDelay(denied, false, 0), null)
  }
})

test('displayStatusLabel maps v2 5 states and remaining status codes while retiring RECOVERY_REQUIRED', () => {
  assert.equal(Object.hasOwn(statusLabels, 'RECOVERY_REQUIRED'), false)
  assert.equal(displayStatusLabel('not_installed'), '未安装')
  assert.equal(displayStatusLabel('running'), '运行中')
  assert.equal(displayStatusLabel('stopped'), '已停止')
  assert.equal(displayStatusLabel('abnormal'), '异常')
  assert.equal(displayStatusLabel('processing'), '处理中')
  assert.equal(displayStatusLabel('READY'), '运行中')
  assert.equal(displayStatusLabel('STOPPED'), '已停止')
  assert.equal(displayStatusLabel('STATE_UNKNOWN', '运行中'), '运行中')
  assert.equal(displayStatusLabel('STATE_UNKNOWN'), '状态待确认')
})

test('useAppCenterStore initializes cleanly without TDZ errors on v2 transport and calibration', async () => {
  const { createServer } = await import('vite')
  const origDocument = globalThis.document
  const origWindow = globalThis.window
  const origLocation = globalThis.location
  const origFetch = globalThis.fetch
  const origBroadcastChannel = globalThis.BroadcastChannel
  const listeners = new Map<string, Set<EventListener>>()
  const stubTarget = {
    hidden: false,
    addEventListener(type: string, fn: EventListener) {
      if (!listeners.has(type)) listeners.set(type, new Set())
      listeners.get(type)!.add(fn)
    },
    removeEventListener(type: string, fn: EventListener) {
      listeners.get(type)?.delete(fn)
    },
  }
  Object.assign(globalThis, {
    document: stubTarget,
    window: stubTarget,
    location: { search: '' },
    fetch: () => new Promise(() => undefined),
    BroadcastChannel: undefined,
  })
  const server = await createServer({ root: process.cwd(), configLoader: 'native', optimizeDeps: { noDiscovery: true, include: [] }, logLevel: 'silent', server: { middlewareMode: true }, appType: 'custom' })
  try {
    setActivePinia(createPinia())
    const { useAppCenterStore } = await server.ssrLoadModule('/src/app-center/store.ts')
    const store = useAppCenterStore()
    assert.equal(store.state.status, 'idle')
    store.clear()
    store.$dispose()
  } finally {
    await server.close()
    Object.assign(globalThis, { document: origDocument, window: origWindow, location: origLocation, fetch: origFetch, BroadcastChannel: origBroadcastChannel })
  }
})
