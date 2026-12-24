import test from 'node:test'
import assert from 'node:assert/strict'
import {
  createSessionRecovery,
  isCompatibleDashboardSession,
  isDashboardSessionExpiredResponse,
} from '../src/app-dashboard/session-recovery.ts'
import { createAppSDK } from '../src/app-dashboard/sdk.ts'
import type { OpenedDashboard } from '../src/app-dashboard/web-client.ts'

const installationId = '01980000-0000-7000-8000-000000000001'

function makeOpened(
  serial: number,
  overrides?: {
    appVersion?: string
    artifactDigest?: string
    contextRevision?: string
    grantedCapabilities?: string[]
    expiresAt?: string
  },
): OpenedDashboard {
  const contextRevision = overrides?.contextRevision ?? 'rev-1'
  const appVersion = overrides?.appVersion ?? '1.0.0'
  const artifactDigest = overrides?.artifactDigest ?? ('sha256:' + 'a'.repeat(64))
  const grantedCapabilities = overrides?.grantedCapabilities ?? ['app.request', 'image.result.read']
  const context = {
    userId: 'u1',
    organizationId: 'o1',
    stationId: 's1',
    projectId: null,
    appId: 'image-mcp',
    installationId,
    contextRevision,
  }
  const launch = {
    dashboardSessionId: `01980000-0000-4000-8000-${String(serial).padStart(12, '0')}`,
    installationId,
    appId: 'image-mcp',
    appVersion,
    artifactDigest,
    adapter: 'wujie' as const,
    entryUrl: '/entry',
    sdkVersion: '1.2.0',
    grantedCapabilities,
    contextRevision,
    expiresAt: overrides?.expiresAt ?? '2099-01-01T00:15:00Z',
  }
  return {
    launch,
    context,
    policy: {
      assetBaseUrl: 'https://studio.invalid/',
      context,
      installationId,
      appId: 'image-mcp',
      appVersion,
      artifactDigest,
      requiredCapabilities: [],
      allowedCapabilities: grantedCapabilities,
      trusted: true,
    },
  }
}

test('410 DASHBOARD_SESSION_EXPIRED renews compatible session once and retries request transparently', async () => {
  const initial = makeOpened(1, { expiresAt: '2099-01-01T00:15:00Z' })
  const renewed = makeOpened(2, { expiresAt: '2099-01-01T00:30:00Z' })
  const calls: string[] = []
  let renewCalls = 0
  let notifiedExpiry = ''

  const recovery = createSessionRecovery({
    initial,
    async renew(staleId) {
      renewCalls++
      assert.equal(staleId, initial.launch.dashboardSessionId)
      return renewed
    },
    onRenewed(fresh) {
      notifiedExpiry = fresh.launch.expiresAt
    },
  })

  const res = await recovery.runRequest(async sid => {
    calls.push(sid)
    if (sid === initial.launch.dashboardSessionId) {
      return { status: 410, data: { code: 'DASHBOARD_SESSION_EXPIRED' }, requestId: 'req-1' }
    }
    return { status: 200, data: { ok: true, cleaned_failed_count: 3 }, requestId: 'req-2' }
  })

  assert.equal(res.status, 200)
  assert.deepEqual(res.data, { ok: true, cleaned_failed_count: 3 })
  assert.equal(renewCalls, 1)
  assert.equal(notifiedExpiry, renewed.launch.expiresAt)
  assert.equal(recovery.sessionId(), renewed.launch.dashboardSessionId)
  assert.deepEqual(calls, [initial.launch.dashboardSessionId, renewed.launch.dashboardSessionId])
})

test('concurrent 410 DASHBOARD_SESSION_EXPIRED responses share a single renewal flight', async () => {
  const initial = makeOpened(1)
  const renewed = makeOpened(2)
  let renewCalls = 0
  let releaseRenew!: (value: OpenedDashboard) => void

  const recovery = createSessionRecovery({
    initial,
    renew() {
      renewCalls++
      return new Promise(resolve => { releaseRenew = resolve })
    },
  })

  const run = () => recovery.runRequest(async sid => {
    if (sid === initial.launch.dashboardSessionId) {
      return { status: 410, data: { code: 'DASHBOARD_SESSION_EXPIRED' }, requestId: 'expired' }
    }
    return { status: 200, data: { ok: true }, requestId: 'ok' }
  })

  const p1 = run()
  const p2 = run()
  await new Promise(resolve => setTimeout(resolve, 0))
  releaseRenew(renewed)
  const [r1, r2] = await Promise.all([p1, p2])

  assert.equal(renewCalls, 1)
  assert.equal(r1.status, 200)
  assert.equal(r2.status, 200)
  assert.equal(recovery.sessionId(), renewed.launch.dashboardSessionId)
})

test('non-Studio 410 responses pass through untouched without renewing', async () => {
  const initial = makeOpened(1)
  let renewCalls = 0
  const recovery = createSessionRecovery({
    initial,
    async renew() {
      renewCalls++
      return makeOpened(2)
    },
  })

  const upstream410 = { status: 410, data: { code: 'RESOURCE_GONE' }, requestId: 'req-up' }
  assert.equal(isDashboardSessionExpiredResponse(upstream410), false)
  const result = await recovery.runRequest(async () => upstream410)
  assert.deepEqual(result, upstream410)
  assert.equal(renewCalls, 0)
})

test('incompatible renewed binding triggers host reopen and refuses to reuse stale frontend', async () => {
  const initial = makeOpened(1, { artifactDigest: 'sha256:' + 'a'.repeat(64) })
  const upgraded = makeOpened(2, { artifactDigest: 'sha256:' + 'b'.repeat(64) })
  assert.equal(isCompatibleDashboardSession(initial, upgraded), false)

  let incompatibleTriggered = false
  let requestAttempts = 0
  const recovery = createSessionRecovery({
    initial,
    async renew() { return upgraded },
    async onIncompatible(fresh) {
      incompatibleTriggered = fresh.launch.dashboardSessionId === upgraded.launch.dashboardSessionId
    },
  })

  await assert.rejects(
    recovery.runRequest(async () => {
      requestAttempts++
      return { status: 410, data: { code: 'DASHBOARD_SESSION_EXPIRED' }, requestId: 'req-1' }
    }),
    { message: 'DASHBOARD_SESSION_EXPIRED' },
  )
  assert.equal(incompatibleTriggered, true)
  assert.equal(requestAttempts, 1)
  assert.equal(recovery.sessionId(), initial.launch.dashboardSessionId)
})

test('fatal renewal errors invoke onFatalError while transient network errors do not', async () => {
  const initial = makeOpened(1)
  const fatalSeen: string[] = []
  const recovery = createSessionRecovery({
    initial,
    async renew() { throw new Error('APP_STOPPED') },
    onFatalError(cause) { fatalSeen.push((cause as Error).message) },
  })
  await assert.rejects(
    recovery.runRequest(async () => ({ status: 410, data: { code: 'DASHBOARD_SESSION_EXPIRED' }, requestId: 'req-1' })),
    { message: 'APP_STOPPED' },
  )
  assert.deepEqual(fatalSeen, ['APP_STOPPED'])

  const transientSeen: string[] = []
  const recovery2 = createSessionRecovery({
    initial,
    async renew() { throw new Error('DASHBOARD_CONNECTION_FAILED') },
    onFatalError(cause) { transientSeen.push((cause as Error).message) },
  })
  await assert.rejects(
    recovery2.runOperation(async () => { throw new Error('DASHBOARD_SESSION_EXPIRED') }),
    { message: 'DASHBOARD_CONNECTION_FAILED' },
  )
  assert.deepEqual(transientSeen, [])
})

test('runOperation transparently recovers capability calls on DASHBOARD_SESSION_EXPIRED', async () => {
  const initial = makeOpened(1)
  const renewed = makeOpened(2)
  const recovery = createSessionRecovery({
    initial,
    async renew() { return renewed },
  })
  const result = await recovery.runOperation(async sid => {
    if (sid === initial.launch.dashboardSessionId) throw new Error('DASHBOARD_SESSION_EXPIRED')
    return { mode: 'inline', ok: true }
  })
  assert.deepEqual(result, { mode: 'inline', ok: true })
  assert.equal(recovery.sessionId(), renewed.launch.dashboardSessionId)
})

test('hiding an app aborts an unfinished reference picker without a second submission', async () => {
  const opened = makeOpened(1, { grantedCapabilities: ['image.creation'] })
  const calls: AbortSignal[] = []
  const session = createAppSDK(opened.launch, opened.context, {
    navigate: async () => {},
    requestApp: async () => ({ status: 200, data: {}, requestId: 'r' }),
    callCapability: async (_name, _input, signal) => {
      calls.push(signal)
      return new Promise<never>(() => {})
    },
    selectFiles: async () => [], openInstance: async () => {},
    hasUserActivation: () => true, reportListenerError: () => {},
  })
  try {
    const request = session.sdk.capabilities.call('image.creation', { action: 'submit', reference: { source: 'upload' } })
    session.setVisibility(false)
    await assert.rejects(request, /REQUEST_CANCELLED/)
    session.setVisibility(true)
    assert.equal(calls.length, 1)
    assert.ok(calls[0].aborted)
  } finally { session.dispose() }
})

test('creation is app-bound; submit and cancel require a user gesture', async () => {
  const opened = makeOpened(1, { grantedCapabilities: ['image.creation', 'video.creation'] })
  let active = false
  const calls: string[] = []
  const session = createAppSDK(opened.launch, opened.context, {
    navigate: async () => {},
    requestApp: async () => ({ status: 200, data: {}, requestId: 'r' }),
    callCapability: async name => { calls.push(name); return null },
    selectFiles: async () => [],
    openInstance: async () => {},
    hasUserActivation: () => active,
    reportListenerError: () => {},
  })
  try {
    const call = session.sdk.capabilities.call
    await call('image.creation', { action: 'catalog' })
    for (const action of ['submit', 'cancel']) {
      await assert.rejects(call('image.creation', { action }), /USER_ACTIVATION_REQUIRED/)
    }
    active = true
    await assert.rejects(call('video.creation', { action: 'submit' }), /CAPABILITY_DENIED/)
    await call('image.creation', { action: 'submit' })
    assert.deepEqual(calls, ['image.creation', 'image.creation'])
  } finally { session.dispose() }
})

test('foreground revalidation preserves the mounted SDK across a transient outage and its original 8h deadline', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 1000 })
  const hour = 3_600_000
  const deadline = () => new Date(Date.now() + 8 * hour).toISOString()
  const initial = makeOpened(1, { expiresAt: deadline() })
  let checks = 0
  const recovery = createSessionRecovery({
    initial, renew: async () => assert.fail('should not replace a live session'),
    onRenewed: fresh => session.extendExpiry(fresh.launch.expiresAt),
  })
  const session = createAppSDK(initial.launch, initial.context, {
    refreshSession: signal => recovery.refresh(async id => {
      assert.equal(id, initial.launch.dashboardSessionId)
      if (++checks === 1) throw Error('DASHBOARD_CONNECTION_FAILED')
      return makeOpened(1, { expiresAt: deadline() })
    }, signal),
    navigate: async () => {}, requestApp: async () => assert.fail('unexpected app request'),
    callCapability: async () => null, selectFiles: async () => [], openInstance: async () => {},
    hasUserActivation: () => false, reportListenerError: () => {},
  })
  t.after(session.dispose)
  assert.equal('refreshSession' in session.sdk, false)
  const advance = async (ms: number) => {
    t.mock.timers.tick(ms)
    await new Promise(resolve => setImmediate(resolve))
  }
  await advance(16 * 60_000)
  assert.equal(session.sdk.context.get().appId, 'image-mcp')
  assert.equal(checks, 0)
  await advance(8 * hour - 21 * 60_000)
  assert.equal(checks, 1)
  await advance(15_000)
  assert.equal(checks, 2)
  await advance(5 * 60_000)
  assert.equal(session.sdk.context.get().appId, 'image-mcp')
  session.setVisibility(false)
  await advance(8 * hour)
  assert.equal(checks, 2)
  assert.throws(() => session.sdk.context.get(), { code: 'SESSION_REVOKED' })
})

test('late results, changed grants and explicit denial never renew a page', async () => {
  const initial = makeOpened(1)
  const events: string[] = []
  const recovery = createSessionRecovery({
    initial, renew: async () => assert.fail('unexpected open'),
    onRenewed: () => { events.push('renewed') },
    onIncompatible: () => { events.push('incompatible') },
    onFatalError: () => { events.push('denied') },
  })
  const cancelled = new AbortController()
  await recovery.refresh(async () => { cancelled.abort(); return makeOpened(1) }, cancelled.signal)
  const signal = new AbortController().signal
  await assert.rejects(recovery.refresh(async () => makeOpened(1, { grantedCapabilities: [] }), signal), /SESSION_EXPIRED/)
  await assert.rejects(recovery.refresh(async () => { throw Error('DASHBOARD_DENIED') }, signal), /DASHBOARD_DENIED/)
  assert.deepEqual(events, ['incompatible', 'denied'])
})

test('AppSDKSession.extendExpiry reschedules disposal deadline without exposing extendExpiry to child sdk', async () => {
  let clock = Date.parse('2026-12-22T00:00:00Z')
  const opened = makeOpened(1, { expiresAt: '2026-12-22T00:00:00.040Z' })
  const session = createAppSDK(opened.launch, opened.context, {
    now: () => clock,
    navigate: async () => {},
    requestApp: async () => ({ status: 200, data: {}, requestId: 'r' }),
    callCapability: async () => null,
    selectFiles: async () => [],
    openInstance: async () => {},
    hasUserActivation: () => false,
    reportListenerError: () => {},
  })
  assert.equal('extendExpiry' in session.sdk, false)

  session.extendExpiry('2026-12-22T00:15:00Z')
  clock = Date.parse('2026-12-22T00:05:00Z')
  assert.equal(session.sdk.context.get().appId, 'image-mcp')
  session.dispose()
})
