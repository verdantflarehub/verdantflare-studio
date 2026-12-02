import assert from 'node:assert/strict'
import test from 'node:test'
import { createPinia, setActivePinia } from 'pinia'
import { RECOVERY_DELAYS_MS, hasUnknownInstalledService, needsRecoveryRefresh, nextRefreshDelay } from '../src/app-center/recovery-schedule.ts'
import type { AppCenterState } from '../src/app-center/controller.ts'
import type { AppCenterCard, AppCenterView } from '../src/app-center/schema.generated.ts'

function card(overrides: Partial<AppCenterCard> = {}): AppCenterCard {
  return {
    cardKey: 'installation:01960000-0000-7000-8000-000000000001',
    appId: 'world',
    origin: 'installation',
    preinstalled: true,
    installedVersion: '0.1.73',
    candidateVersion: '0.1.73',
    bindingRevision: 'rev-1',
    installationQuality: 'known',
    installation: { installationId: '01960000-0000-7000-8000-000000000001', appVersion: '0.1.73', state: 'installed' },
    service: { quality: 'known', state: 'ready', observedAt: '2026-12-02T14:00:00Z', reasonCode: 'READY', observationKey: null },
    operation: { quality: 'known', blocking: false, kind: null, status: null, operationId: null },
    entry: { entryId: 'dashboard', transport: 'dashboard', quality: 'known', availability: 'available' },
    display: { name: '数字世界', description: '', groupId: 'core', quality: 'known', resourceTags: [] },
    actions: [{ id: 'open', kind: 'open', enabled: true, reasonCode: null, entryId: 'dashboard', confirmation: 'none' }],
    primaryActionId: 'open',
    ...overrides,
  } as unknown as AppCenterCard
}

function stateOf(status: AppCenterState['status'], items: AppCenterCard[] = [], error = status === 'error' ? 'APPCENTER_TIMEOUT' : ''): AppCenterState {
  const value = items.length ? ({ items } as unknown as AppCenterView) : null
  return { status, value, refreshing: false, stale: status === 'error', error }
}

test('nextRefreshDelay keeps 1500ms polling for active operations', () => {
  assert.equal(nextRefreshDelay(stateOf('ready', [card()]), true, 0), 1500)
  assert.equal(nextRefreshDelay(stateOf('error', [card()]), true, 9), 1500)
})

test('nextRefreshDelay returns null when ready and all installed dashboard services are known', () => {
  const ready = stateOf('ready', [card()])
  assert.equal(hasUnknownInstalledService(ready), false)
  assert.equal(needsRecoveryRefresh(ready), false)
  assert.equal(nextRefreshDelay(ready, false, 0), null)
})

test('nextRefreshDelay uses bounded exponential backoff and stops after max attempts', () => {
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

test('nextRefreshDelay retries unknown installed dashboard services up to limit then stops', () => {
  const unknownService = stateOf('ready', [card({ service: { quality: 'unknown', state: 'unknown', observedAt: null, reasonCode: 'OBSERVATION_EXPIRED', observationKey: null } as unknown as AppCenterCard['service'] })])
  assert.equal(hasUnknownInstalledService(unknownService), true)
  assert.equal(nextRefreshDelay(unknownService, false, 0), 2000)
  assert.equal(nextRefreshDelay(unknownService, false, 2), 8000)
  assert.equal(nextRefreshDelay(unknownService, false, RECOVERY_DELAYS_MS.length), null)
})

test('nextRefreshDelay ignores non-installed or non-dashboard unknown cards', () => {
  const catalogCard = card({
    origin: 'catalog',
    installation: null,
    entry: null,
    service: { quality: 'unknown', state: 'unknown', observedAt: null, reasonCode: null, observationKey: null } as unknown as AppCenterCard['service'],
  })
  assert.equal(hasUnknownInstalledService(stateOf('ready', [catalogCard])), false)
  assert.equal(nextRefreshDelay(stateOf('ready', [catalogCard]), false, 0), null)
})

test('useAppCenterStore initializes cleanly without TDZ errors', async () => {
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
  const server = await createServer({ root: process.cwd(), logLevel: 'silent', server: { middlewareMode: true }, appType: 'custom' })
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
