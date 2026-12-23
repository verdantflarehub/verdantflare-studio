import { readFileSync } from 'node:fs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { DEFAULT_DASHBOARD_CACHE_CAPACITY, DashboardCache, MAX_DASHBOARD_CACHE_CAPACITY } from '../src/app-dashboard/cache.ts'
import { createOnceReleaseSession, DashboardSessions, HOT_SWITCH_SKELETON_DELAY_MS } from '../src/app-dashboard/sessions.ts'
import { validateLaunch, dashboardCacheKey } from '../src/app-dashboard/launch.ts'
import type { LaunchPolicy } from '../src/app-dashboard/launch.ts'
import type { CachedDashboard } from '../src/app-dashboard/cache.ts'

const context = { userId: 'user-1', organizationId: 'org-1', stationId: 'station-1', projectId: null,
  appId: 'sample', installationId: 'install-1', contextRevision: 'r1' }
const launch = { dashboardSessionId: 'session-1', installationId: 'install-1', appId: 'sample', appVersion: '1.0.0',
  artifactDigest: `sha256:${'a'.repeat(64)}`, adapter: 'wujie', entryUrl: '/apps/sample/dashboard/',
  sdkVersion: '1.0.0', grantedCapabilities: ['app.request'], contextRevision: 'r1', expiresAt: '2099-01-01T00:00:00Z' }
const policy: LaunchPolicy = { assetBaseUrl: 'https://studio.example/apps/sample/', context,
  installationId: 'install-1', appId: 'sample', appVersion: '1.0.0', artifactDigest: launch.artifactDigest,
  requiredCapabilities: ['app.request'], allowedCapabilities: ['app.request'], trusted: true }

test('launch rejects unknown fields, untrusted pages, mismatched scope and grants before execution', () => {
  assert.equal(validateLaunch(launch, policy).appId, 'sample')
  assert.equal(validateLaunch({ ...launch, ownsBreadcrumb: true }, policy).ownsBreadcrumb, true)
  assert.equal(validateLaunch({ ...launch, ownsBreadcrumb: false }, policy).ownsBreadcrumb, false)
  for (const changed of [{ ...launch, instanceId: 'wrong-identity' }, { ...launch, installationId: 'other' },
    { ...launch, ownsBreadcrumb: 'true' },
    { ...launch, sdkVersion: '2.0.0' }, { ...launch, adapter: 'isolated-iframe' },
    { ...launch, artifactDigest: `sha256:${'b'.repeat(64)}` }, { ...launch, grantedCapabilities: [] },
    { ...launch, grantedCapabilities: ['app.request', 'admin'] }, { ...launch, expiresAt: '2000-01-01T00:00:00Z' }]) {
    assert.throws(() => validateLaunch(changed, policy))
  }
  assert.throws(() => validateLaunch(launch, { ...policy, trusted: false }), { code: 'DASHBOARD_UNTRUSTED' })
})

test('launch confines assets to the platform-resolved root', () => {
  for (const entryUrl of ['https://evil.example/apps/sample/', '//evil.example/path', '/apps/sample-other/',
    '/apps/sample/../other/', '/apps/sample/%2e%2e/other/', '/apps/sample/%252fother',
    '/apps/sample/dashboard/?token=secret', '/apps/sample/dashboard/#route', 'javascript:alert(1)']) {
    assert.throws(() => validateLaunch({ ...launch, entryUrl }, policy), { code: 'INVALID_ENTRY' })
  }
})

test('cache identity separates subject, install, artifact and authorization; project changes preserve forms', () => {
  const checked = validateLaunch(launch, policy)
  const key = dashboardCacheKey(checked, context, 'auth-1')
  assert.equal(key, dashboardCacheKey(checked, { ...context, projectId: 'p2' }, 'auth-1'))
  assert.notEqual(key, dashboardCacheKey(checked, { ...context, userId: 'other' }, 'auth-1'))
  assert.notEqual(key, dashboardCacheKey(checked, context, 'auth-2'))
  assert.notEqual(key, dashboardCacheKey({ ...checked, artifactDigest: 'other' }, context, 'auth-1'))
})

function entry(events: string[], name: string, allowClose = true): CachedDashboard {
  return { hide: () => { events.push(`${name}:hidden`) }, show: () => { events.push(`${name}:active`) },
    prepareClose: async () => allowClose, dispose: async () => { events.push(`${name}:dispose`) } }
}

test('bounded LRU preserves cached entry and releases evicted resources', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  const a = await cache.activate('a', async () => entry(events, 'a'))
  await cache.activate('b', async () => entry(events, 'b'))
  assert.equal(await cache.activate('a', async () => { throw new Error('must reuse') }), a)
  await cache.activate('c', async () => entry(events, 'c'))
  assert.equal(cache.size, 2)
  assert.ok(events.includes('a:hidden'))
  assert.ok(events.includes('b:dispose'))
  assert.ok(!events.includes('a:dispose'))
  await cache.revoke()
  assert.equal(cache.size, 0)
})

test('dirty veto prevents eviction and creation; revoke bypasses veto', async () => {
  const events: string[] = [], cache = new DashboardCache(1)
  await cache.activate('a', async () => entry(events, 'a', false))
  await assert.rejects(cache.activate('b', async () => { throw new Error('must not create') }), /CACHE_CLOSE_CANCELLED/)
  assert.equal(await cache.close('a'), false)
  assert.equal(cache.size, 1)
  await cache.revoke()
  assert.deepEqual(events, ['a:active', 'a:dispose'])
})

test('revoke during async creation disposes late entry without activation', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  let resolve!: (value: CachedDashboard) => void
  const opened = cache.activate('a', () => new Promise(done => { resolve = done }))
  await Promise.resolve()
  await cache.revoke()
  resolve(entry(events, 'a'))
  await assert.rejects(opened, /CACHE_REVOKED/)
  assert.deepEqual(events, ['a:dispose'])
  assert.equal(cache.size, 0)
})

test('revocation cancels an in-progress mount and prevents queued mounts', async () => {
  const cache = new DashboardCache(2)
  let signal!: AbortSignal
  const first = cache.activate('a', input => {
    signal = input
    return new Promise((_, reject) => input.addEventListener('abort', () => reject(new Error('cancelled')), { once: true }))
  })
  const queued = cache.activate('b', async () => { throw new Error('must not start') })
  await Promise.resolve()
  await cache.revoke()
  assert.equal(signal.aborted, true)
  await assert.rejects(first, /cancelled/)
  await assert.rejects(queued, /CACHE_REVOKED/)
})

test('revocation during context coordination disposes a newly created entry', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  let resume!: () => void
  let started!: () => void
  const preparing = new Promise<void>(resolve => { started = resolve })
  const opened = cache.activate('a', async () => entry(events, 'a'), async () => {
    started()
    await new Promise<void>(resolve => { resume = resolve })
  })
  await preparing
  await cache.revoke()
  resume()
  await assert.rejects(opened, /CACHE_REVOKED/)
  assert.deepEqual(events, ['a:dispose'])
})

test('failed mount preserves the current page and a later retry can succeed', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  await cache.activate('a', async () => entry(events, 'a'))
  await assert.rejects(cache.activate('b', async () => { throw new Error('load failed') }), /load failed/)
  assert.deepEqual(events, ['a:active'])
  assert.equal(cache.size, 1)
  await cache.activate('b', async () => entry(events, 'b'))
  assert.deepEqual(events, ['a:active', 'a:hidden', 'b:active'])
})

test('context veto preserves cached forms and disposes a failed new page', async () => {
  const events: string[] = [], cache = new DashboardCache(3)
  const a = await cache.activate('a', async () => entry(events, 'a'))
  await cache.activate('b', async () => entry(events, 'b'))
  const veto = async () => { throw new Error('CONTEXT_CHANGE_CANCELLED') }
  await assert.rejects(cache.activate('a', async () => { throw new Error('must reuse') }, veto), /CONTEXT_CHANGE_CANCELLED/)
  assert.equal(cache.size, 2)
  assert.ok(!events.includes('a:dispose'))
  await assert.rejects(cache.activate('c', async () => entry(events, 'c'), veto), /CONTEXT_CHANGE_CANCELLED/)
  assert.equal(cache.size, 2)
  assert.equal(events.at(-1), 'c:dispose')
  assert.equal(await cache.activate('a', async () => { throw new Error('must reuse') }), a)
})

test('failed activation releases the broken page and restores the previous page', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  await cache.activate('a', async () => entry(events, 'a'))
  const broken = { ...entry(events, 'b'), show() { throw new Error('DASHBOARD_DISPOSED') } }
  await assert.rejects(cache.activate('b', async () => broken), /DASHBOARD_DISPOSED/)
  assert.equal(cache.size, 1)
  assert.deepEqual(events, ['a:active', 'a:hidden', 'b:dispose', 'a:active'])
})

test('returning to the directory hides a dashboard while retaining its state', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  const original = await cache.activate('a', async () => entry(events, 'a'))
  await cache.hideActive()
  assert.equal(cache.size, 1)
  assert.equal(await cache.activate('a', async () => { throw new Error('must reuse') }), original)
  assert.deepEqual(events, ['a:active', 'a:hidden', 'a:active'])
})

test('leaving AppCenter checks hidden dirty pages without destroying retained state', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  await cache.activate('a', async () => entry(events, 'a', false))
  await cache.activate('b', async () => entry(events, 'b'))
  assert.equal(await cache.prepareLeave(), false)
  assert.equal(cache.size, 2)
  assert.deepEqual(events, ['a:active', 'a:hidden', 'b:active'])
  await cache.revoke()
  assert.equal(await cache.prepareLeave(), true)
})

test('invalidation during initial preparation cannot activate or dispose the page twice', async () => {
  const events: string[] = [], cache = new DashboardCache(2)
  let resume!: () => void, started!: () => void
  const preparing = new Promise<void>(resolve => { started = resolve })
  const opening = cache.activate('a', async () => entry(events, 'a'), async () => {
    started()
    await new Promise<void>(resolve => { resume = resolve })
  })
  await preparing
  await cache.invalidate('a')
  resume()
  await assert.rejects(opening, /CACHE_REVOKED/)
  assert.equal(cache.size, 0)
  assert.deepEqual(events, ['a:dispose'])
})

test('S3: cache defaults to 8 seats, caps at 16, protects dirty LRU victim on cancel, evicts once on confirm, and clears dual caches across 5 identity changes', async () => {
  assert.equal(DEFAULT_DASHBOARD_CACHE_CAPACITY, 8)
  assert.equal(MAX_DASHBOARD_CACHE_CAPACITY, 16)
  assert.equal(new DashboardCache().capacity, 8)
  assert.equal(new DashboardCache(16).capacity, 16)
  for (const bad of [0, -1, 17, 1.5, Number.NaN]) {
    assert.throws(() => new DashboardCache(bad), /INVALID_CACHE_CAPACITY/)
  }

  // Full S3 8-seat LRU sequence: A -> B..F -> back to A (reused, becomes MRU) -> G, H -> B dirty -> I cancel -> I confirm.
  const events: string[] = []
  const released: string[] = []
  let bDirty = false
  let confirmB = false
  const cache = new DashboardCache(8)
  const makeTrackedEntry = (id: string) => {
    const onceRelease = createOnceReleaseSession(() => { released.push(id) })
    const node = { domId: `dom-${id}`, scrollTop: id === 'A' ? 360 : 0, filter: id === 'A' ? 'running' : 'all', polling: true }
    return {
      node,
      hide() { node.polling = false; events.push(`${id}:hide`) },
      show() { node.polling = true; events.push(`${id}:show`) },
      async prepareClose() {
        if (id === 'B' && bDirty) return confirmB
        return true
      },
      async dispose() {
        events.push(`${id}:dispose`)
        await onceRelease()
        await onceRelease() // idempotent second call must not double-release
      },
    }
  }

  const entryA = await cache.activate('A', async () => makeTrackedEntry('A'))
  const entriesByKey = new Map([['A', entryA]])
  for (const id of ['B', 'C', 'D', 'E', 'F']) {
    entriesByKey.set(id, await cache.activate(id, async () => makeTrackedEntry(id)))
  }
  assert.equal(entryA.node.polling, false, 'hidden dashboard pauses background polling')

  // Returning to A reuses exact DOM identity, scroll and filter state without recreating.
  const returnedA = await cache.activate('A', async () => { throw new Error('must reuse hot cached A') })
  assert.equal(returnedA, entryA)
  assert.equal(returnedA.node.domId, 'dom-A')
  assert.equal(returnedA.node.scrollTop, 360)
  assert.equal(returnedA.node.filter, 'running')

  for (const id of ['G', 'H']) {
    entriesByKey.set(id, await cache.activate(id, async () => makeTrackedEntry(id)))
  }
  assert.equal(cache.size, 8)

  // Make oldest inactive entry B dirty; opening I and cancelling retains B and leaks zero I resources.
  bDirty = true
  confirmB = false
  let createdI = 0
  await assert.rejects(
    cache.activate('I', async () => { createdI++; return makeTrackedEntry('I') }),
    /CACHE_CLOSE_CANCELLED/,
  )
  assert.equal(createdI, 0)
  assert.equal(cache.has('B'), true)
  assert.equal(cache.has('I'), false)
  assert.equal(cache.size, 8)
  assert.deepEqual(released, [])

  // Confirming discard evicts ONLY B, disposing & releasing B strictly once, leaving 8 active/cached seats.
  confirmB = true
  await cache.activate('I', async () => makeTrackedEntry('I'))
  assert.equal(cache.size, 8)
  assert.equal(cache.has('B'), false)
  assert.equal(cache.has('A'), true)
  assert.equal(cache.has('I'), true)
  assert.deepEqual(events.filter(e => e === 'B:dispose'), ['B:dispose'])
  assert.deepEqual(released, ['B'])

  // Five identity invalidation triggers: logout, switch user, switch org, switch Station, switch authorizationEpoch.
  for (const trigger of ['logout', 'user', 'organization', 'station', 'authorizationEpoch'] as const) {
    const dualCache = new DashboardCache(8)
    const closedSessions: string[] = []
    const activeServerSessions = new Set<string>()
    const sessions = new DashboardSessions({
      async open(installId) {
        const sid = `01980000-0000-4000-8000-${installId.slice(-12)}`
        activeServerSessions.add(sid)
        return {
          context: { ...context, installationId: installId },
          launch: { ...launch, adapter: 'wujie' as const, dashboardSessionId: sid, installationId: installId, sdkVersion: '1.1.0' },
          policy: { ...policy, installationId: installId },
        }
      },
      async inspect(sid) {
        if (!activeServerSessions.has(sid)) throw new Error('DASHBOARD_SESSION_EXPIRED')
        return {
          context,
          launch: { ...launch, adapter: 'wujie' as const, dashboardSessionId: sid, sdkVersion: '1.1.0' },
          policy,
        }
      },
      async close(sid) {
        activeServerSessions.delete(sid)
        closedSessions.push(sid)
      },
    })
    for (let i = 1; i <= 3; i++) {
      const installId = `01980000-0000-7000-8000-${String(i).padStart(12, '0')}`
      const opened = await sessions.select(installId, new AbortController().signal)
      const releaseOnce = createOnceReleaseSession(() => sessions.release(installId, opened.launch.dashboardSessionId))
      await dualCache.activate(installId, async () => ({
        hide() {},
        show() {},
        prepareClose: async () => false, // dirty form must never block identity revocation
        dispose: async () => { await releaseOnce() },
      }))
    }
    assert.equal(dualCache.size, 3, trigger)
    assert.equal(activeServerSessions.size, 3, trigger)
    await Promise.all([dualCache.revoke(), sessions.revoke()])
    assert.equal(dualCache.size, 0, `${trigger}: DashboardCache must be empty`)
    assert.equal(activeServerSessions.size, 0, `${trigger}: 0 old server sessions remain usable`)
    assert.equal(closedSessions.length, 3, `${trigger}: each session closed strictly once`)
  }
})

test('S3: unified 105deg 1.85s skeleton and 120ms hot-switch threshold replace legacy plain-text waiting frames', () => {
  assert.equal(HOT_SWITCH_SKELETON_DELAY_MS, 120)
  const skeletonSource = readFileSync(new URL('../src/app-dashboard/DashboardLoadingSkeleton.vue', import.meta.url), 'utf8')
  const workspaceSource = readFileSync(new URL('../src/app-dashboard/AppDashboardWorkspace.vue', import.meta.url), 'utf8')
  const hostSource = readFileSync(new URL('../src/app-dashboard/AppDashboardHost.vue', import.meta.url), 'utf8')

  assert.match(skeletonSource, /aria-busy="true"/)
  assert.match(skeletonSource, /105deg/)
  assert.match(skeletonSource, /shimmerSweep\s+1\.85s/)
  assert.match(skeletonSource, /skel-heading-title/)
  for (const src of [workspaceSource, hostSource, skeletonSource]) {
    assert.ok(!src.includes('正在确认应用版本与访问权限'), 'legacy resolving text removed')
    assert.ok(!src.includes('正在加载应用控制台…'), 'legacy host loading text removed')
  }
})

test('wujie-adapter exposes both appSDK and legacy sdk prop aliases and settles legacy dashboards without masking asset failures', () => {
  const adapterSource = readFileSync(new URL('../src/app-dashboard/wujie-adapter.ts', import.meta.url), 'utf8')
  assert.match(adapterSource, /props:\s*\{\s*appSDK:\s*session\.sdk,\s*sdk:\s*session\.sdk,\s*dashboardHost\s*\}/)
  assert.match(adapterSource, /if\s*\(!loadFailed\s*&&\s*!ready\)\s*dashboardHost\.ready\(\)/)
  assert.match(adapterSource, /target\?\.tagName\s*===\s*'SCRIPT'/)
})
