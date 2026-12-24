import { readFileSync } from 'node:fs'
import assert from 'node:assert/strict'
import test from 'node:test'
import { AppCenterError, SNAPSHOT_TTL_MS, createAppCenterController, decodeView, selectCards } from '../src/app-center/controller.ts'
import { createScopedNoticeController, openDashboardWithSingleBindingRetry, resolveDashboardTarget } from '../src/app-center/open-ux.ts'
import { createAppCenterTransport } from '../src/app-center/transport.ts'
import { validAppCenterView } from '../src/app-center/schema.generated.ts'
import type { AppCenterCard, AppCenterView, V2CommandRequest } from '../src/app-center/schema.generated.ts'
import { appCenterNavigationEntries } from '../src/app-center/navigation.ts'
import { managementActions, versionLabel } from '../src/app-center/card-actions.ts'
import { publisherLabel } from '../src/app-center/presentation.ts'
import { directoryLocation, directoryView } from '../src/app-center/directory-route.ts'
import { openIntentV2 } from '../src/app-center/v2-client.ts'
import type { NavigationEnvelope } from '../src/navigation/controller.ts'

const now = Date.parse('2026-10-12T00:00:00Z'), digest = `sha256:${'a'.repeat(64)}`
const id = (n: number) => `00000000-0000-7000-8000-${String(n).padStart(12, '0')}`
const identity = { userId: id(1), organizationId: id(2), stationId: id(3) }

function view(): AppCenterView {
  const card: AppCenterCard = {
    cardKey: 'sample',
    appId: 'sample',
    revision: digest,
    display: { name: 'Sample', description: '', groupId: 'system', publisherId: null, iconRef: null, resourceTags: [] },
    installedVersion: '1.0.0',
    candidateVersion: '1.0.0',
    updateAvailable: false,
    state: 'running',
    stateReason: null,
    stateMessage: null,
    desiredState: 'running',
    progress: null,
    lastOperation: null,
    openBinding: {
      installationId: id(4),
      appVersion: '1.0.0',
      entryId: 'dashboard',
      transport: 'dashboard',
      bindingRevision: digest,
      installationRevision: 1,
      releaseRevision: `sha256:${'b'.repeat(64)}`,
      artifactDigest: `sha256:${'d'.repeat(64)}`,
    },
    actions: [
      { kind: 'open', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' },
      { kind: 'restart', enabled: true, reasonCode: null, placement: 'menu', variant: 'default' },
    ],
  }
  return {
    schemaVersion: 2,
    requestId: 'test-request',
    scope: { ...identity, authorizationEpoch: 'c'.repeat(64) },
    revision: digest,
    generatedAt: new Date(now).toISOString(),
    syncedAt: new Date(now).toISOString(),
    stale: false,
    groups: [{ id: 'system', label: 'System', order: 1 }],
    items: [card],
  }
}

function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(yes => { resolve = yes }); return { promise, resolve } }

test('MCP server order survives installed, category and search filters without inserting absent cards', () => {
  const data = view(), base = data.items[0]
  data.items = ['image', 'video', 'music'].flatMap(group => [true, false].map(mcp => {
    const card = structuredClone(base)
    card.appId = `${group}-${mcp ? 'mcp-server' : 'ordinary'}`
    card.cardKey = card.appId
    card.display.groupId = group
    card.display.name = mcp ? `${group} MCP` : 'A ordinary application'
    if (group === 'music' && mcp) {
      card.state = 'not_installed'
      card.installedVersion = null
      card.desiredState = null
      card.openBinding = null
      card.actions = [{ kind: 'install', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' }]
    }
    return card
  }))
  const before = structuredClone(data)
  const ids = (cards: AppCenterCard[]) => cards.map(card => card.appId)
  assert.deepEqual(ids(selectCards(data).items), ids(data.items))
  assert.deepEqual(ids(selectCards(data, '', 'all', 'installed').items), [
    'image-mcp-server', 'image-ordinary', 'video-mcp-server', 'video-ordinary', 'music-ordinary',
  ])
  assert.deepEqual(ids(selectCards(data, 'MCP').items), ['image-mcp-server', 'video-mcp-server', 'music-mcp-server'])
  assert.deepEqual(ids(selectCards(data, 'MCP', 'all', 'installed').items), ['image-mcp-server', 'video-mcp-server'])
  assert.deepEqual(ids(selectCards(data, '', 'video').items), ['video-mcp-server', 'video-ordinary'])
  assert.deepEqual(ids(selectCards(data, 'ordinary', 'video').items), ['video-ordinary'])
  assert.deepEqual(selectCards(data, 'no match').items, [])
  assert.deepEqual(data, before, 'filtering preserves server facts and order')
})

test('sidebar view bookmarks keep one fact filter across direct links and detail return', () => {
  const data = view(), catalog = structuredClone(data.items[0])
  catalog.state = 'not_installed'; catalog.installedVersion = null; catalog.desiredState = null; catalog.openBinding = null
  catalog.cardKey = 'available'; catalog.appId = 'available'
  catalog.actions = [{ kind: 'install', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' }]
  data.items.push(catalog)
  for (const input of [undefined, 'installed', 'all', 'active', ['all'], null]) {
    const selected = directoryView(input)
    const location = directoryLocation(selected)
    assert.equal(location.path, '/market')
    assert.equal(directoryView(location.query.view), selected, 'return location keeps the selected business view')
    assert.equal(selectCards(data, '', 'all', selected).items.length, input === 'all' ? 2 : 1)
  }
})

test('my apps retains installed services through stop, abnormal and removal processing until not_installed', () => {
  const data = view(), card = data.items[0]
  card.state = 'stopped'; card.desiredState = 'stopped'
  assert.deepEqual(selectCards(data, '', 'all', 'installed').items, [card])
  assert.equal(selectCards(data).counts.installed, 1)

  card.state = 'abnormal'; card.stateReason = 'PROBE_FAILED'; card.stateMessage = 'probe failed'
  assert.deepEqual(selectCards(data, '', 'all', 'installed').items, [card])

  card.state = 'processing'; card.stateReason = null; card.stateMessage = null
  card.progress = { operationId: id(10), verb: 'removing', stepIndex: 2, step: 'deploying', downloadedBytes: 0, totalBytes: null, startedAt: new Date(now).toISOString(), deadlineAt: new Date(now + 60_000).toISOString() }
  assert.deepEqual(selectCards(data, '', 'all', 'installed').items, [card])
  assert.deepEqual(selectCards(data, '', 'all', 'active').items, [card])

  card.state = 'not_installed'; card.installedVersion = null; card.desiredState = null; card.progress = null; card.openBinding = null
  assert.equal(selectCards(data, '', 'all', 'installed').items.length, 0)
  assert.deepEqual(selectCards(data).items, [card])
  assert.equal(managementActions(card, false).length, 0)

  // First-time INSTALL_INCOMPLETE and BINDING_CONFLICT stay in All Apps, never entering My Apps.
  card.state = 'abnormal'; card.stateReason = 'INSTALL_INCOMPLETE'; card.stateMessage = 'install incomplete'; card.installedVersion = '1.0.0'; card.desiredState = 'running'
  assert.equal(selectCards(data, '', 'all', 'installed').items.length, 0)
  assert.equal(selectCards(data).counts.installed, 0)
  assert.equal(selectCards(data).counts.all, 1)

  card.stateReason = 'BINDING_CONFLICT'; card.stateMessage = 'conflict'
  assert.equal(selectCards(data, '', 'all', 'installed').items.length, 0)
  assert.equal(selectCards(data).counts.installed, 0)
})

test('management menu reflects v2 menu placement, denies stale or unauthorized capabilities, and hides on uninstalled cards', () => {
  const card = view().items[0]
  card.actions = [
    { kind: 'open', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' },
    { kind: 'stop', enabled: true, reasonCode: null, placement: 'menu', variant: 'default' },
    { kind: 'remove', enabled: false, reasonCode: 'PERMISSION_DENIED', placement: 'menu', variant: 'default', options: { purgeDataAvailable: true } },
  ]
  const before = structuredClone(card)
  const actions = managementActions(card, false)
  assert.equal(actions[0].id, 'stop'); assert.equal(actions[0].enabled, true)
  assert.equal(actions[1].id, 'remove'); assert.equal(actions[1].enabled, false)
  assert.equal(actions[1].reason, '当前账号没有权限')
  assert.equal(actions[1].purgeDataAvailable, true)
  assert.ok(managementActions(card, true).every(item => !item.enabled && item.reason.includes('已过期')))
  assert.deepEqual(card, before, 'presentation does not mutate bindings or permission facts')
  card.state = 'not_installed'; card.installedVersion = null
  assert.deepEqual(managementActions(card, false), [])
})

test('missing metadata stays explicit and candidate updates do not replace installation versions', () => {
  const card = view().items[0]
  assert.equal(publisherLabel(null), '发布方资料待补充')
  card.candidateVersion = '2.0.0'
  assert.equal(versionLabel(card), '1.0.0')
  card.state = 'not_installed'; card.installedVersion = null
  assert.equal(versionLabel(card), '2.0.0')
  card.candidateVersion = null
  assert.equal(versionLabel(card), '版本待确认')
})

test('declared models, capabilities and publishers share directory filtering without granting actions', () => {
  const v = view(), card = v.items[0] as AppCenterCard & { preinstalled?: boolean }
  card.display.models = ['Example Model']; card.display.capabilities = ['scene.read']; card.display.publisherId = 'publisher'
  card.preinstalled = true
  const before = structuredClone(card.actions), rev = card.revision
  for (const query of ['example MODEL', 'SCENE.READ', 'publisher']) {
    const found = selectCards(v, query, 'system', 'installed')
    assert.deepEqual(found.items, [card]); assert.deepEqual(found.preinstalled, [card]); assert.equal(found.applications.length, 0)
    assert.equal(selectCards(v, query, 'other').items.length, 0)
    assert.equal(selectCards(v, query, 'system', 'active').items.length, 0)
  }
  card.display.models = []; card.display.capabilities = []
  assert.equal(selectCards(v, 'Example Model').items.length, 0)
  assert.equal(selectCards(v, 'scene.read').items.length, 0)
  assert.deepEqual(card.actions, before); assert.equal(card.revision, rev)
})

test('display arrays preserve missing versus declared empty and reject malformed or duplicate terms', () => {
  const v = view()
  assert.equal(validAppCenterView(v), true)
  for (const name of ['models', 'capabilities'] as const) {
    v.items[0].display[name] = []
    assert.equal(validAppCenterView(v), true)
    v.items[0].display[name] = ['模型 Alpha', 'sample.read']
    assert.equal(validAppCenterView(v), true)
    for (const invalid of [['same', 'same'], [''], ['  '], [' padded'], ['bad\nvalue'], ['x'.repeat(129)], Array.from({ length: 65 }, (_, i) => String(i)), null, 'text']) {
      const bad = structuredClone(v); Object.assign(bad.items[0].display, { [name]: invalid })
      assert.equal(validAppCenterView(bad), false, `${name}: ${JSON.stringify(invalid)}`)
    }
    delete v.items[0].display[name]
    assert.equal(validAppCenterView(v), true)
  }
})

test('menus use the shared v2 snapshot while preserving title, pin and order', () => {
  const v = view()
  const navigation: NavigationEnvelope = {
    mode: 'preinstalled', preferenceRevision: '7', projection: {
      scope: v.scope, revision: digest, entries: [{
        installationId: id(4), appId: 'sample', appVersion: '1.0.0', entryId: 'main',
        title: 'My title', iconRef: 'app', route: '/', group: 'applications', order: 17, pinned: false, pinSource: 'user', availability: 'unknown',
      }],
    },
  }
  const state = { status: 'ready' as const, value: v, stale: false, error: '', refreshing: false }
  const entry = appCenterNavigationEntries(navigation, state, now)[0]
  assert.equal(entry.availability, 'ready')
  assert.equal(entry.title, 'My title')
  assert.equal(entry.order, 17)
  assert.equal(entry.pinned, false)
  assert.equal(entry.bindingRevision, v.items[0].openBinding?.bindingRevision)
  assert.equal(entry.entryId, 'main', 'navigation entry is not the Dashboard entry')
  assert.equal(appCenterNavigationEntries(navigation, state, now + 86400000)[0].availability, 'ready')
  assert.equal(appCenterNavigationEntries(navigation, { ...state, stale: true }, now)[0].availability, 'ready', 'background stale flag does not flash sidebar entries to unknown')
  for (const scenario of ['failed', 'suspended', 'scope', 'version', 'reinstalled', 'blocked', 'no-binding', 'removed']) {
    const next = structuredClone(state) as any, nav = structuredClone(navigation)
    switch (scenario) {
      case 'failed': next.status = 'error'; next.stale = true; next.error = 'SOURCE_UNAVAILABLE'; break
      case 'suspended': next.status = 'idle'; next.stale = true; break
      case 'scope': next.value.scope.authorizationEpoch = 'changed'; break
      case 'version': next.value.items[0].installedVersion = '1.1.0'; break
      case 'reinstalled': next.value.items[0].openBinding.installationId = id(9); break
      case 'blocked': next.value.items[0].actions[0].enabled = false; next.value.items[0].actions[0].reasonCode = 'OPERATION_IN_PROGRESS'; break
      case 'no-binding': next.value.items[0].openBinding = null; break
      case 'removed': next.value.items = []; break
    }
    const closed = appCenterNavigationEntries(nav, next, now)[0]
    assert.notEqual(closed.availability, 'ready', scenario)
    assert.equal(closed.bindingRevision, undefined, scenario)
    assert.equal(closed.title, 'My title')
    assert.equal(closed.pinned, false)
  }
  state.value.items[0].state = 'stopped'
  state.value.items[0].desiredState = 'stopped'
  state.value.items[0].actions[0].enabled = false
  state.value.items[0].actions[0].reasonCode = 'SERVICE_NOT_READY'
  assert.equal(appCenterNavigationEntries(navigation, state, now)[0].availability, 'offline')
  assert.equal(appCenterNavigationEntries(navigation, state, now)[0].openReason, 'SERVICE_NOT_READY')
  assert.equal(navigation.projection.entries[0].availability, 'unknown', 'source preferences not mutated')
})

test('generated v2 schema rejects malformed values and retired v1 fields', () => {
  assert.equal(validAppCenterView(view()), true)
  for (const mutate of [
    (v: any) => { v.schemaVersion = 1 },
    (v: any) => { v.items[0].origin = 'installation' },
    (v: any) => { v.items[0].installationQuality = 'known' },
    (v: any) => { v.items[0].display.quality = 'known' },
    (v: any) => { v.items[0].operation = { blocking: false, phase: null } },
    (v: any) => { v.items[0].state = 'RECOVERY_REQUIRED' },
    (v: any) => { v.items[0].token = 'unexpected' },
    (v: any) => { v.items[0].state = 'invented' },
    (v: any) => { v.items[0].display.resourceTags = null },
    (v: any) => { v.generatedAt = 'not-a-date' },
    (v: any) => { v.generatedAt = '2026-02-30T00:00:00Z' },
    (v: any) => { v.items[0].state = 'not_installed'; v.items[0].installedVersion = null; v.items[0].desiredState = null; v.items[0].updateAvailable = false /* openBinding non-null! */ },
  ]) { const data = view(); mutate(data); assert.equal(validAppCenterView(data), false) }
})

test('decoder binds identity, unique card keys, unique actions, and openBinding version consistency', () => {
  assert.equal(decodeView(view(), identity, now).items.length, 1)
  for (const mutate of [
    (v: AppCenterView) => { v.scope.userId = id(8) },
    (v: AppCenterView) => { v.items.push(structuredClone(v.items[0])) },
    (v: AppCenterView) => { v.groups.push(structuredClone(v.groups[0])) },
    (v: AppCenterView) => { v.items[0].actions.push(structuredClone(v.items[0].actions[0])) },
    (v: AppCenterView) => { v.items[0].openBinding!.appVersion = '9.9.9' },
    (v: AppCenterView) => { v.generatedAt = 'invalid-date' },
  ]) { const data = view(); mutate(data); assert.throws(() => decodeView(data, identity, now)) }
})

test('all filters and counts use v2 card states', () => {
  const data = view()
  const stopped = structuredClone(data.items[0])
  stopped.cardKey = 'stopped-app'; stopped.appId = 'stopped-app'; stopped.state = 'stopped'; stopped.desiredState = 'stopped'
  const processing = structuredClone(data.items[0])
  processing.cardKey = 'proc-app'; processing.appId = 'proc-app'; processing.state = 'processing'
  processing.progress = { operationId: id(6), verb: 'installing', stepIndex: 1, step: 'downloading', downloadedBytes: 10, totalBytes: 100, startedAt: new Date(now).toISOString(), deadlineAt: new Date(now + 60_000).toISOString() }
  processing.installedVersion = null; processing.desiredState = null; processing.openBinding = null
  processing.actions = []
  const uninstalled = structuredClone(data.items[0])
  uninstalled.cardKey = 'catalog-app'; uninstalled.appId = 'catalog-app'; uninstalled.state = 'not_installed'
  uninstalled.installedVersion = null; uninstalled.desiredState = null; uninstalled.openBinding = null
  uninstalled.actions = [{ kind: 'install', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' }]
  data.items.push(stopped, processing, uninstalled)
  assert.deepEqual(selectCards(data).counts, { all: 4, installed: 2, active: 1 })
  assert.equal(selectCards(data, '', 'system', 'installed').items.length, 2)
  assert.equal(selectCards(data, 'proc', 'all', 'active').items[0].cardKey, 'proc-app')
  assert.equal(selectCards(data, 'absent').items.length, 0)
})

test('late requests cannot restore a cleared identity or overwrite newer data', async () => {
  const first = deferred<unknown>(), second = deferred<unknown>(); let calls = 0
  const controller = createAppCenterController({ read: () => ++calls === 1 ? first.promise : second.promise }, () => now)
  controller.clear(identity)
  const a = controller.refresh(), b = controller.refresh()
  const newer = view(); newer.items = []; second.resolve(newer); await b
  assert.equal(controller.state.status, 'empty')
  first.resolve(view()); await a
  assert.equal(controller.state.status, 'empty')
  const late = deferred<unknown>(), other = createAppCenterController({ read: () => late.promise }, () => now)
  other.clear(identity); const pending = other.refresh(); other.clear(); late.resolve(view()); await pending
  assert.equal(other.state.value, null)
  controller.dispose(); other.dispose()
})

test('failed refresh retains read-only same-scope data; authentication loss clears it', async () => {
  let failure: Error | null = null
  const controller = createAppCenterController({ read: async () => { if (failure) throw failure; return view() } }, () => now)
  controller.clear(identity); await controller.refresh()
  assert.equal(controller.canExecute(view().items[0].cardKey, 'open', digest), true)
  failure = new AppCenterError(503, 'APPCENTER_DEPENDENCY_UNAVAILABLE'); await controller.refresh()
  assert.equal(controller.state.status, 'error'); assert.equal(controller.state.value?.items.length, 1)
  assert.equal(controller.canExecute(view().items[0].cardKey, 'open', digest), false)
  failure = new AppCenterError(401, 'UNAUTHENTICATED'); await controller.refresh()
  assert.equal(controller.state.value, null); controller.dispose()
})

test('stale snapshot marks stale at 180s TTL while old bindings and missing cards fail', async () => {
  let time = now
  const controller = createAppCenterController({ read: async () => view() }, () => time)
  controller.clear(identity); await controller.refresh()
  const card = view().items[0]
  assert.equal(controller.state.stale, false)
  assert.equal(controller.canExecute(card.cardKey, 'open', `sha256:${'f'.repeat(64)}`), false)
  time += SNAPSHOT_TTL_MS
  controller.expire()
  assert.equal(controller.state.stale, true)
  assert.equal(controller.canExecute(card.cardKey, 'open', digest), true)
  controller.dispose()
})

test('Web and desktop transport use fixed v2 endpoints for view, refresh and commands', async () => {
  const seen: [unknown, string | undefined, RequestCredentials | undefined, RequestRedirect | undefined][] = []
  const opId = id(99)
  const fetcher = (async (url, init) => {
    seen.push([url, init?.method, init?.credentials, init?.redirect])
    if (url === '/studio/appcenter/v2/refresh') {
      return new Response(JSON.stringify({ coalesced: false }), { status: 200, headers: { 'Content-Type': 'application/json' } })
    }
    if (url === '/studio/appcenter/v2/commands') {
      const body = JSON.parse(String(init?.body)) as V2CommandRequest
      if (body.expectedRevision !== digest) {
        return new Response(JSON.stringify({
          schemaVersion: 2, status: 'rejected', httpStatus: 409, code: 'STALE_REVISION', message: 'stale', activeOperationId: null,
        }), { status: 409, headers: { 'Content-Type': 'application/json' } })
      }
      return new Response(JSON.stringify({
        schemaVersion: 2, status: 'accepted', operationId: opId, replayed: false, deadlineAt: new Date(now + 60_000).toISOString(),
      }), { status: 202, headers: { 'Content-Type': 'application/json' } })
    }
    return snapshotResponse()
  }) as typeof fetch
  const transport = createAppCenterTransport(fetcher)
  assert.deepEqual(await transport.read(new AbortController().signal), view())
  assert.deepEqual(await transport.refresh!(), { coalesced: false })
  const accepted = await transport.submitCommand!({
    schemaVersion: 2,
    requestId: 'req-0000000000000001',
    idempotencyKey: 'idem-0000000000000001',
    cardKey: 'sample',
    action: 'restart',
    expectedRevision: digest,
    targetVersion: null,
  })
  assert.equal(accepted.operationId, opId)
  await assert.rejects(
    transport.submitCommand!({
      schemaVersion: 2,
      requestId: 'req-0000000000000002',
      idempotencyKey: 'idem-0000000000000002',
      cardKey: 'sample',
      action: 'restart',
      expectedRevision: `sha256:${'e'.repeat(64)}`,
      targetVersion: null,
    }),
    (e: unknown) => e instanceof AppCenterError && e.status === 409 && e.code === 'STALE_REVISION',
  )
  assert.deepEqual(seen.map(s => [s[0], s[1], s[2], s[3]]), [
    ['/studio/appcenter/v2/view', 'GET', 'same-origin', 'error'],
    ['/studio/appcenter/v2/refresh', 'POST', 'same-origin', 'error'],
    ['/studio/appcenter/v2/commands', 'POST', 'same-origin', 'error'],
    ['/studio/appcenter/v2/commands', 'POST', 'same-origin', 'error'],
  ])
  const denied = createAppCenterTransport((async () => new Response('forbidden', { status: 403 })) as typeof fetch)
  await assert.rejects(denied.read(new AbortController().signal), (e: unknown) => e instanceof AppCenterError && e.status === 403)
})

test('a slow but healthy catalog can complete after 3 seconds with just one GET', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  let calls = 0
  const transport = createAppCenterTransport(async (_, init) => {
    calls++
    assert.equal(init?.method, 'GET')
    await new Promise(resolve => setTimeout(resolve, 3400))
    init?.signal?.throwIfAborted()
    return snapshotResponse()
  })
  const read = transport.read(new AbortController().signal)
  t.mock.timers.tick(3400)
  assert.deepEqual(await read, view())
  assert.equal(calls, 1)
})

test('a stalled catalog starts just one backup; caller deadline aborts outstanding reads', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const signals: AbortSignal[] = []
  const transport = createAppCenterTransport((_, init) => new Promise<Response>((_, reject) => {
    const signal = init!.signal!
    signals.push(signal)
    signal.addEventListener('abort', () => reject(signal.reason))
  }))
  const caller = new AbortController()
  const done = assert.rejects(transport.read(caller.signal), { name: 'AbortError' })
  t.mock.timers.tick(3500)
  assert.equal(signals.length, 2)
  t.mock.timers.tick(5500)
  assert.deepEqual(signals.map(s => s.aborted), [true, false])
  caller.abort()
  await done
  assert.ok(signals.every(s => s.aborted))
})

function snapshotResponse(value = view(), date: string | null = new Date(now).toUTCString()) {
  const headers = new Headers({ 'Content-Type': 'application/json', 'X-Request-ID': value.requestId })
  if (date !== null) headers.set('Date', date)
  return new Response(JSON.stringify(value), { headers })
}

test('server snapshot clock tolerates skew and wall-clock changes without extending 180s expiry', async () => {
  for (const skew of [-3600000, -10000, 0, 3600000]) {
    let elapsed = 0, wall = now + skew
    const transport = createAppCenterTransport((async () => { elapsed += 250; return snapshotResponse() }) as typeof fetch, () => elapsed)
    const controller = createAppCenterController(transport, () => wall)
    controller.clear(identity); await controller.refresh()
    assert.equal(controller.state.status, 'ready')
    assert.equal(controller.currentTime(), now + 1250)
    const card = view().items[0]
    wall -= 86400000; elapsed = SNAPSHOT_TTL_MS - 1001
    assert.equal(controller.canExecute(card.cardKey, 'open', digest), true)
    assert.equal(controller.state.stale, false)
    wall += 172800000; elapsed = SNAPSHOT_TTL_MS
    assert.equal(controller.canExecute(card.cardKey, 'open', digest), true)
    assert.equal(controller.state.stale, true)
    controller.dispose()
  }
})

test('join reuses a running view read while refresh still supersedes it', async () => {
  const first = deferred<unknown>(); let calls = 0
  const controller = createAppCenterController({ read: () => ++calls === 1 ? first.promise : Promise.resolve(view()) }, () => now)
  controller.clear(identity)
  const a = controller.join(), b = controller.join()
  assert.equal(calls, 1)
  first.resolve(view()); await Promise.all([a, b])
  assert.equal(controller.state.status, 'ready')
  await controller.join()
  assert.equal(calls, 2)
  controller.dispose()
})

test('stopped dashboard App routes to StoppedAppInterstitial while uninstalled App blocks opening', () => {
  const value = view()
  const card = value.items[0]
  assert.equal(openIntentV2(card, false), 'open')

  card.state = 'stopped'
  card.desiredState = 'stopped'
  assert.equal(openIntentV2(card, false), 'start')
  const envelope = {
    mode: 'preinstalled', preferenceRevision: '0', projection: {
      scope: value.scope, revision: digest, entries: [{
        installationId: card.openBinding!.installationId, appId: card.appId, appVersion: card.installedVersion!,
        entryId: 'main', title: 'Sample', iconRef: 'app', route: '/', group: 'applications', order: 1,
        pinned: true, pinSource: 'default', availability: 'unknown',
      }],
    },
  } as NavigationEnvelope
  const [entry] = appCenterNavigationEntries(envelope, { status: 'ready', value, refreshing: false, stale: false, error: '' })
  assert.equal(entry.availability, 'offline')
  assert.equal(entry.cardKey, card.cardKey)
  assert.equal(entry.bindingRevision, card.openBinding!.bindingRevision)

  card.state = 'not_installed'
  card.installedVersion = null
  card.desiredState = null
  card.openBinding = null
  card.actions = [{ kind: 'install', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' }]
  assert.equal(openIntentV2(card, false), 'unavailable')
})

test('S1: directoryMessage and runtimeMessage stay strictly isolated across routes, filters, detail selection and late async errors', () => {
  const notices = createScopedNoticeController({
    viewMode: 'directory',
    appId: '',
    selectedKey: '',
    filter: 'installed',
    group: 'all',
  })

  // Directory 409 error appears in directory and never bleeds into opened app workspace.
  notices.setDirectoryMessage('请等待当前操作结束')
  assert.equal(notices.directoryMessage, '请等待当前操作结束')
  assert.equal(notices.visibleRuntimeMessage('speech-mcp', false), '')

  // Leaving /market to /apps/speech-mcp/ clears directoryMessage immediately (0 residual banner).
  notices.syncScope({ viewMode: 'runtime', appId: 'speech-mcp', selectedKey: '', filter: 'installed', group: 'all' })
  assert.equal(notices.directoryMessage, '')
  assert.equal(notices.visibleRuntimeMessage('speech-mcp', true), '')

  // Target app runtime error binds exclusively to speech-mcp and clears on app switch or directory return.
  notices.setRuntimeMessage('speech-mcp', '启动超时，请重试')
  assert.equal(notices.visibleRuntimeMessage('speech-mcp', true), '启动超时，请重试')
  assert.equal(notices.visibleRuntimeMessage('music-mcp', true), '')

  notices.syncScope({ viewMode: 'runtime', appId: 'music-mcp', selectedKey: '', filter: 'installed', group: 'all' })
  assert.equal(notices.runtimeMessage, null)
  assert.equal(notices.visibleRuntimeMessage('music-mcp', true), '')

  // Returning to directory and changing filter / group / selectedKey clears directoryMessage.
  notices.syncScope({ viewMode: 'directory', appId: '', selectedKey: '', filter: 'installed', group: 'all' })
  notices.setDirectoryMessage('操作冲突')
  notices.syncScope({ viewMode: 'directory', appId: '', selectedKey: '', filter: 'all', group: 'all' })
  assert.equal(notices.directoryMessage, '')

  notices.setDirectoryMessage('分类切换测试')
  notices.syncScope({ viewMode: 'directory', appId: '', selectedKey: '', filter: 'all', group: 'image' })
  assert.equal(notices.directoryMessage, '')

  notices.setDirectoryMessage('详情抽屉切换测试')
  notices.syncScope({ viewMode: 'directory', appId: '', selectedKey: 'image-moss', filter: 'all', group: 'image' })
  assert.equal(notices.directoryMessage, '')

  // Async command generation guard: late failure from an earlier view never injects into current app.
  const staleDirectoryToken = notices.captureOrigin('directory', 'image-moss')
  notices.syncScope({ viewMode: 'runtime', appId: 'speech-mcp', selectedKey: '', filter: 'all', group: 'image' })
  notices.applyAsyncOutcome(staleDirectoryToken, '迟到的目录错误')
  assert.equal(notices.directoryMessage, '')
  assert.equal(notices.runtimeMessage, null)
  assert.equal(notices.visibleRuntimeMessage('speech-mcp', true), '')
})

test('openDashboard retries at most once on 409 APPCENTER_BINDING_CHANGED and stops on persistent conflict', async () => {
  let currentView = view()
  const freshRevision = `sha256:${'e'.repeat(64)}`
  let refreshCount = 0
  let openAttempts: string[] = []

  const makeOpened = (appVersion: string) => ({
    context: {
      userId: currentView.scope.userId,
      organizationId: currentView.scope.organizationId,
      stationId: currentView.scope.stationId,
      projectId: null,
      appId: 'sample',
      installationId: currentView.items[0].openBinding!.installationId,
      contextRevision: currentView.scope.authorizationEpoch,
    },
    launch: {
      dashboardSessionId: '01980000-0000-4000-8000-000000000001',
      installationId: currentView.items[0].openBinding!.installationId,
      appId: 'sample',
      appVersion,
      artifactDigest: currentView.items[0].openBinding!.artifactDigest,
      adapter: 'wujie' as const,
      entryUrl: '/studio/dashboards/01980000-0000-4000-8000-000000000001/assets/dashboard/index.html',
      sdkVersion: '1.2.0',
      grantedCapabilities: ['app.request'],
      contextRevision: currentView.scope.authorizationEpoch,
      expiresAt: '2099-01-01T00:00:00Z',
    },
    policy: {
      assetBaseUrl: 'https://studio.example/assets/',
      context: {} as any,
      installationId: currentView.items[0].openBinding!.installationId,
      appId: 'sample',
      appVersion,
      artifactDigest: currentView.items[0].openBinding!.artifactDigest,
      requiredCapabilities: [],
      allowedCapabilities: ['app.request'],
      trusted: true,
    },
  })

  const opened = await openDashboardWithSingleBindingRetry('sample', {
    getView: () => currentView,
    isStale: () => false,
    canExecute: (_key, _kind, rev) => currentView.items[0].openBinding?.bindingRevision === rev,
    async refreshForce() {
      refreshCount++
      currentView = structuredClone(currentView)
      currentView.items[0].installedVersion = '1.0.1'
      currentView.items[0].openBinding!.appVersion = '1.0.1'
      currentView.items[0].openBinding!.bindingRevision = freshRevision
    },
    async openAppCenterV2(input) {
      openAttempts.push(input.expectedBindingRevision)
      if (openAttempts.length === 1) throw new Error('APPCENTER_BINDING_CHANGED')
      return makeOpened('1.0.1')
    },
    closeSession: async () => {},
  })

  assert.equal(refreshCount, 1)
  assert.deepEqual(openAttempts, [digest, freshRevision])
  assert.equal(opened.launch.appVersion, '1.0.1')

  // Persistent 409 conflict stops after 1 retry (2 open attempts total, 1 refresh).
  refreshCount = 0
  openAttempts = []
  await assert.rejects(
    openDashboardWithSingleBindingRetry('sample', {
      getView: () => currentView,
      isStale: () => false,
      canExecute: () => true,
      async refreshForce() { refreshCount++ },
      async openAppCenterV2(input) {
        openAttempts.push(input.expectedBindingRevision)
        throw new Error('APPCENTER_BINDING_CHANGED')
      },
      closeSession: async () => {},
    }),
    { message: 'APPCENTER_BINDING_CHANGED' },
  )
  assert.equal(refreshCount, 1)
  assert.equal(openAttempts.length, 2)
})

test('D1 & template guard: AppCenterPage never passes directoryMessage into AppDashboardWorkspace #notice and renders zero Pod statistics', () => {
  const pageSource = readFileSync(new URL('../src/app-center/AppCenterPage.vue', import.meta.url), 'utf8')
  const cardSource = readFileSync(new URL('../src/app-center/AppCard.vue', import.meta.url), 'utf8')
  const workspaceBlock = pageSource.split('<AppDashboardWorkspace')[1]?.split('</AppDashboardWorkspace>')[0] ?? ''
  assert.ok(!workspaceBlock.includes('directoryMessage'), 'directoryMessage must not be passed to AppDashboardWorkspace #notice')
  assert.ok(pageSource.includes('AppForceUpgradeConfirm'), 'force_upgrade confirmation dialog flow must remain intact')
  assert.ok(pageSource.includes('aria-label="关闭提示"'), 'directoryMessage banner must expose a manual close button')
  for (const src of [pageSource, cardSource]) {
    assert.doesNotMatch(src, /\bpods?\b|副本数|容器数/i)
  }
})

test('a first deep link refreshes an expired or suspended view and resolves the fresh installation only', async () => {
  for (const reason of ['fresh', 'expired', 'clock', 'suspended', 'absent', 'still-stale', 'denied', 'switched', 'cancel']) {
    let reads = 0, time = now
    const signal = new AbortController()
    const controller = createAppCenterController({ read: async () => {
      const v = view()
      if (++reads === 1) {
        if (reason === 'absent') v.items = []
        if (reason === 'denied') v.items[0].actions[0].enabled = false
        if (['expired', 'still-stale', 'switched', 'cancel'].includes(reason)) v.stale = true
      } else {
        v.items[0].openBinding!.installationId = id(77)
        v.syncedAt = v.generatedAt = new Date(time).toISOString()
        if (reason === 'still-stale') v.stale = true
        if (reason === 'switched') v.scope.authorizationEpoch = 'a'.repeat(64)
        if (reason === 'cancel') signal.abort()
      }
      return v
    } }, () => time)
    controller.clear(identity)
    await controller.join()
    if (reason === 'suspended') controller.suspend()
    if (reason === 'clock') time += SNAPSHOT_TTL_MS
    const resolve = resolveDashboardTarget('sample', {
      getView: () => controller.state.value,
      isStale: () => controller.state.stale,
      canExecute: controller.canExecute,
      refreshForce: controller.refresh,
    }, signal.signal)
    if (['cancel', 'switched'].includes(reason)) await assert.rejects(resolve, /REQUEST_CANCELLED/, reason)
    else if (['denied', 'still-stale'].includes(reason)) await assert.rejects(resolve, /APPCENTER_OPEN_UNAVAILABLE/, reason)
    else assert.equal(await resolve, reason === 'fresh' ? view().items[0].openBinding!.installationId : id(77), reason)
    assert.equal(reads, ['denied', 'fresh'].includes(reason) ? 1 : 2, reason)
    controller.dispose()
  }
})
