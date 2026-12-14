import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { appCenterReturnLocation, appCenterTargetLocation, appTargetLocation, decodeAppTarget, legacyAppTarget } from '../src/navigation/app-target.ts'
import { STUDIO_FRONTEND_VERSION, consumeBuildReloadTicket, hasServerBuildSkew } from '../src/platform/versionGuard.ts'
import type { AppCenterCard, AppCenterView } from '../src/app-center/schema.generated'
import type { NavigationEnvelope } from '../src/navigation/controller'

const now = Date.parse('2026-11-14T06:00:00Z')
const digest = `sha256:${'a'.repeat(64)}`
const viewerCard: AppCenterCard = {
  cardKey: 'viewer',
  appId: 'viewer',
  revision: digest,
  display: { name: 'Viewer', description: '', groupId: 'desktop', publisherId: 'vf', iconRef: null, resourceTags: [] },
  installedVersion: '0.1.3',
  candidateVersion: '0.1.3',
  updateAvailable: false,
  state: 'running',
  stateReason: null,
  stateMessage: null,
  desiredState: 'running',
  progress: null,
  lastOperation: null,
  openBinding: {
    installationId: '01980000-0000-7000-8000-000000000099',
    appVersion: '0.1.3',
    entryId: 'dashboard',
    transport: 'dashboard',
    bindingRevision: digest,
    installationRevision: 1,
    releaseRevision: digest,
    artifactDigest: digest,
  },
  actions: [{ kind: 'open', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' }],
}
const appCenterSnapshot = (): AppCenterView => ({
  schemaVersion: 2,
  requestId: 'req-1',
  revision: digest,
  generatedAt: new Date(now - 1000).toISOString(),
  syncedAt: new Date(now - 1000).toISOString(),
  stale: false,
  scope: {
    userId: '01980000-0000-7000-8000-000000000001',
    organizationId: '01980000-0000-7000-8000-000000000002',
    stationId: '01980000-0000-7000-8000-000000000003',
    authorizationEpoch: 'epoch-1',
  },
  groups: [],
  items: [structuredClone(viewerCard)],
})

test('cross-app navigation accepts product and path only and resolves an unpinned authorized install', () => {
  const target = decodeAppTarget({ appId: 'project', path: '/projects?revision=fixed' })
  const navigation = { mode: 'preinstalled', projection: { entries: [{ appId: 'project', installationId: '01980000-0000-7000-8000-000000000001', pinned: false }] } } as NavigationEnvelope
  assert.deepEqual(appTargetLocation(target, navigation), { path: '/apps/project/projects', query: { revision: 'fixed' } })
  for (const value of [{ appId: 'project', path: '//evil.invalid' }, { appId: 'project', path: '/', installationId: 'spoof' }, { appId: 'project', path: '/%2e%2e/other' }]) assert.throws(() => decodeAppTarget(value))
  assert.throws(() => appTargetLocation({ appId: 'missing', path: '/' }, navigation))
  assert.throws(() => appTargetLocation(target, { ...navigation, mode: 'legacy' }))
})

test('non-sidebar installed Dashboard apps resolve through the identity-bound AppCenter v2 snapshot', () => {
  const viewerTarget = decodeAppTarget({ appId: 'viewer', path: '/?source=world&asset=01980000-0000-7000-8000-000000000010&version=01980000-0000-7000-8000-000000000011' })
  assert.deepEqual(appCenterTargetLocation(viewerTarget, appCenterSnapshot(), now, 'epoch-1'), {
    path: '/apps/viewer/',
    query: { source: 'world', asset: '01980000-0000-7000-8000-000000000010', version: '01980000-0000-7000-8000-000000000011' },
  })

  // Stopped app still resolves to the app route so StoppedAppInterstitial renders.
  const stoppedView = appCenterSnapshot()
  stoppedView.items[0].state = 'stopped'
  stoppedView.items[0].desiredState = 'stopped'
  assert.deepEqual(appCenterTargetLocation(viewerTarget, stoppedView, now, 'epoch-1'), {
    path: '/apps/viewer/',
    query: { source: 'world', asset: '01980000-0000-7000-8000-000000000010', version: '01980000-0000-7000-8000-000000000011' },
  })

  const tryonView = appCenterSnapshot()
  tryonView.items[0].appId = 'tryon'
  tryonView.items[0].cardKey = 'tryon'
  const tryonTarget = decodeAppTarget({ appId: 'tryon', path: '/?costume=01980000-0000-7000-8000-000000000020' })
  assert.deepEqual(appCenterTargetLocation(tryonTarget, tryonView, now, 'epoch-1'), {
    path: '/apps/tryon/',
    query: { costume: '01980000-0000-7000-8000-000000000020' },
  })

  assert.throws(() => appCenterTargetLocation(viewerTarget, appCenterSnapshot(), now + 180_000, 'epoch-1'), /APPCENTER_VIEW_EXPIRED/)
  const staleView = appCenterSnapshot()
  staleView.stale = true
  assert.throws(() => appCenterTargetLocation(viewerTarget, staleView, now, 'epoch-1'), /APPCENTER_VIEW_EXPIRED/)
  assert.throws(() => appCenterTargetLocation(viewerTarget, appCenterSnapshot(), now, 'epoch-other'), /CONTEXT_CHANGED/)

  const uninstalled = appCenterSnapshot()
  uninstalled.items[0].state = 'not_installed'
  uninstalled.items[0].installedVersion = null
  uninstalled.items[0].openBinding = null
  assert.throws(() => appCenterTargetLocation(viewerTarget, uninstalled, now, 'epoch-1'), /APP_NAVIGATION_UNAVAILABLE/)

  const forbidden = appCenterSnapshot()
  forbidden.items[0].actions[0].enabled = false
  forbidden.items[0].actions[0].reasonCode = 'PERMISSION_DENIED'
  assert.throws(() => appCenterTargetLocation(viewerTarget, forbidden, now, 'epoch-1'), /PERMISSION_DENIED/)
})

test('compatibility bookmarks preserve fixed versions and route local copies through Project', () => {
  assert.deepEqual(legacyAppTarget('/projects?mode=world&asset=asset&version=fixed'), { appId: 'world', path: '/?asset=asset&version=fixed' })
  assert.deepEqual(legacyAppTarget('/projects?project=project&revision=fixed&tab=music'), { appId: 'project', path: '/projects?project=project&revision=fixed&tab=music' })
  assert.deepEqual(legacyAppTarget('/projects?view=files'), { appId: 'project', path: '/projects' })
  const project = '01980000-0000-7000-8000-000000000001'
  assert.deepEqual(legacyAppTarget(`/projects?view=files&project=${project}&revision=fixed`), { appId: 'project', path: `/workspace?project=${project}&revision=fixed` })
  assert.throws(() => legacyAppTarget('/projects?view=files&project=invalid'))
  assert.deepEqual(legacyAppTarget('/projects?mode=world&view=files&asset=asset&version=fixed'), { appId: 'world', path: '/?view=files&asset=asset&version=fixed' })
  assert.deepEqual(legacyAppTarget('/resources'), { appId: 'resources', path: '/' })
  assert.equal(legacyAppTarget('/station/proxies')?.appId, 'network')
  assert.throws(() => legacyAppTarget('/projects?mode=world&mode=projects'))
})

test('appcenter return navigation supports plain root and ?app=<appId> filter while rejecting invalid paths', () => {
  assert.equal(appCenterReturnLocation('/', '/market?view=installed'), '/market?view=installed')
  assert.deepEqual(appCenterReturnLocation('/?app=viewer', '/market'), {
    path: '/market',
    query: { view: 'all', q: 'viewer' },
  })
  for (const invalid of ['/viewer', '/?app=viewer&extra=1', '/?other=viewer', '/?app=', '/?app=../bad', '//evil.invalid']) {
    assert.throws(() => appCenterReturnLocation(invalid), /INVALID_PATH/)
  }
})

test('frontend and server use the same injected release version, local builds default to dev', () => {
  const buildInfo = readFileSync(new URL('../../internal/buildinfo/version.go', import.meta.url), 'utf8')
  const script = readFileSync(new URL('../../scripts/build.sh', import.meta.url), 'utf8')
  const stages = readFileSync(new URL('../../Dockerfile', import.meta.url), 'utf8')
  assert.equal(STUDIO_FRONTEND_VERSION, 'dev')
  assert.match(buildInfo, /Version\s*=\s*"dev"/)
  assert.ok(script.includes('VITE_STUDIO_VERSION="${STUDIO_VERSION:-dev}"'))
  assert.ok(script.includes('$buildinfo.Version=$STUDIO_VERSION'))
  for (const name of ['frontend', 'backend']) {
    const stage = stages.split(/^FROM /m).find(s => s.includes(' AS '+name+'\n'))!
    assert.match(stage, /ARG STUDIO_VERSION=\s*[^]*RUN bash .*build.sh/)
  }
  assert.equal(hasServerBuildSkew('dev', '0.5.999'), false)
  assert.equal(hasServerBuildSkew('0.5.998', 'dev'), false)
  assert.equal(hasServerBuildSkew('0.5.999', '0.5.999'), false)
  assert.equal(hasServerBuildSkew('0.5.998', '0.5.999'), true)
})

test('reload at most once per target build and only with a durable ticket', () => {
  const store = new Map<string, string>()
  const storage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => { store.set(k, v) } }
  const take = (version: string) => consumeBuildReloadTicket(version, storage, '0.5.998')
  assert.equal(take('0.5.999'), true)
  assert.equal(take('0.5.999'), false)
  assert.equal(take('0.6.000'), true)
  for (const setItem of [() => {}, () => { throw Error('storage denied') }]) {
    assert.equal(consumeBuildReloadTicket('0.6.001', { getItem: () => null, setItem }, '0.5.998'), false)
  }
})
