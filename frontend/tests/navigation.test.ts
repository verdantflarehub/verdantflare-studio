import assert from 'node:assert/strict'
import test from 'node:test'
import { createNavigationController, decodeNavigation, sameNavigationPath, selectedNavigationChild } from '../src/navigation/controller.ts'
import { createNavigationTransport, prefetchNavigation } from '../src/navigation/transport.ts'
import { canonicalAppPath } from '../src/app-dashboard/routes.ts'
import type { NavigationEnvelope, NavigationPreference, NavigationIdentity } from '../src/navigation/controller.ts'

const identity: NavigationIdentity = { userId: '019a00b0-0000-7000-8000-000000000001', organizationId: '019a00b0-0000-7000-8000-000000000002', stationId: '019a00b0-0000-7000-8000-000000000003' }
test('business queries keep exactly one declared navigation child without expanding open permissions', () => {
  const children = [
    { entryId: 'character', title: '角色设计', route: '/character', order: 0 },
    { entryId: 'video', title: '创意视频', route: '/video', order: 1 },
  ]
  assert.equal(selectedNavigationChild(children, '/video?project=one&revision=fixed&q=summer')?.entryId, 'video')
  assert.equal(selectedNavigationChild(children, canonicalAppPath('project', '/projects?project=one&revision=fixed&category=video&q=summer'))?.entryId, 'video')
  assert.equal(selectedNavigationChild(children, '/projects?category=video&category=character'), undefined)
  assert.equal(selectedNavigationChild(children, '/other?category=video'), undefined)
  assert.equal(selectedNavigationChild([...children, { ...children[1], entryId: 'ambiguous' }], '/video'), undefined)
  const resources = [{ entryId: 'monitor', title: '监控', route: '/', order: 0 }, { entryId: 'storage', title: '存储', route: '/storage', order: 1 }, { entryId: 'tasks', title: '任务', route: '/tasks', order: 2 }]
  assert.equal(selectedNavigationChild(resources, '/storage?q=files')?.entryId, 'storage')
  assert.equal(selectedNavigationChild(resources, canonicalAppPath('resources', '/?view=tasks'))?.entryId, 'tasks')
  assert.equal(selectedNavigationChild(resources, '/')?.entryId, 'monitor')
  assert.equal(sameNavigationPath('/video', '/projects?category=video'), false)
  assert.equal(sameNavigationPath('/tasks', '/?view=tasks'), false)
  assert.equal(sameNavigationPath('/video', '/video?q=summer'), false)
})
function envelope(who = identity): NavigationEnvelope {
  return { mode: 'preinstalled', preferenceRevision: '12', projection: { scope: { ...who, authorizationEpoch: 'epoch1' }, revision: `sha256:${'a'.repeat(64)}`, entries: [{
    installationId: '019a00b0-0000-7000-8000-000000000004', appId: 'project', appVersion: '0.1.0', entryId: 'main', title: '项目', iconRef: 'folder', route: '/', group: 'applications', order: 10, pinned: true, pinSource: 'default', availability: 'unknown',
  }] } }
}
function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(yes => { resolve = yes }); return { promise, resolve } }

test('validates the current scope, routes and explicit migration mode', () => {
  assert.equal(decodeNavigation(envelope(), identity).projection.entries[0].availability, 'unknown')
  const registration = envelope()
  delete registration.projection.entries[0].availability
  assert.equal(decodeNavigation(registration, identity).projection.entries[0].appId, 'project')
  const legacy = envelope(); legacy.mode = 'legacy'; legacy.projection.entries = []
  assert.equal(decodeNavigation(legacy, identity).mode, 'legacy')
  for (const mutate of [
    (v: NavigationEnvelope) => { v.projection.scope.stationId = identity.userId },
    (v: NavigationEnvelope) => { v.mode = 'legacy' },
    (v: NavigationEnvelope) => { v.projection.entries[0].route = '//other.example' },
    (v: NavigationEnvelope) => { v.projection.entries[0].route = '/%2e%2e' },
    (v: NavigationEnvelope) => { v.projection.entries[0].iconRef = 'https://tracker.example' },
    (v: NavigationEnvelope) => { v.projection.entries.push(v.projection.entries[0]) },
  ]) { const value = envelope(); mutate(value); assert.throws(() => decodeNavigation(value, identity)) }
})

test('a late response from an old Station cannot restore its entries', async () => {
  const first = deferred<unknown>(); let count = 0
  const other = { ...identity, stationId: '019a00b0-0000-7000-8000-000000000099' }
  const controller = createNavigationController({ read: () => ++count === 1 ? first.promise : Promise.resolve(envelope(other)), write: async () => { throw new Error('unexpected') } })
  controller.clear(identity); const pending = controller.refresh()
  controller.clear(other); await controller.refresh()
  first.resolve(envelope()); await pending
  assert.equal(controller.state.value?.projection.scope.stationId, other.stationId)
  controller.clear(); assert.equal(controller.state.value, null)
})

test('ordinary refresh failure retains the same scope but denial clears it', async () => {
  let failure = ''
  const controller = createNavigationController({ read: async () => { if (failure) throw new Error(failure); return envelope() }, write: async () => { throw new Error('unexpected') } })
  controller.clear(identity); await controller.refresh(); assert.equal(controller.state.status, 'ready')
  failure = 'NAVIGATION_UNAVAILABLE'; await controller.refresh()
  assert.equal(controller.state.status, 'error'); assert.equal(controller.state.value?.projection.entries.length, 1)
  failure = 'NAVIGATION_DENIED'; await controller.refresh()
  assert.equal(controller.state.status, 'error'); assert.equal(controller.state.value, null)
})

test('dynamic child responses validate paths, stable identifiers and finite depth', () => {
  const value = envelope(), parent = value.projection.entries[0]
  parent.children = [{ entryId: 'storage', title: '存储管理', route: '/?view=storage', order: 20 }]
  assert.equal(decodeNavigation(value, identity).projection.entries[0].children?.[0].route, '/?view=storage')
  assert.equal(sameNavigationPath('/?view=tasks&page=1', '/?page=1&view=tasks'), true)
  assert.equal(sameNavigationPath('/?view=tasks', '/?view=storage'), false)
  for (const route of ['//outside', '/?view=a&view=b', '/?view=%2f', '/?view=', '/?view=a#b', '/?view=a?b', '/a/../b']) {
    parent.children[0].route = route; assert.throws(() => decodeNavigation(value, identity))
  }
  parent.children[0].route = '/'
  parent.children[0].entryId = 'main'; assert.throws(() => decodeNavigation(value, identity))
  parent.children[0].entryId = 'storage'
  Object.assign(parent.children[0], { children: [] }); assert.throws(() => decodeNavigation(value, identity))
})

test('authentication denial is recognized before parsing an error body', async () => {
  for (const status of [401, 403]) {
    const transport = createNavigationTransport(async () => new Response('denied', { status }))
    await assert.rejects(transport.read(new AbortController().signal), /NAVIGATION_DENIED/)
  }
})

test('unpin uses server preference revision and a conflict refreshes without replaying the write', async () => {
  let writes = 0; const updated = envelope(); updated.preferenceRevision = '13'; updated.projection.entries[0].pinned = false; updated.projection.entries[0].pinSource = 'user'
  const inputs: NavigationPreference[] = []
  const controller = createNavigationController({ read: async () => writes ? updated : envelope(), write: async input => { writes++; inputs.push(input); throw new Error('NAVIGATION_PREFERENCE_CONFLICT') } })
  controller.clear(identity); await controller.refresh()
  await controller.setPreference(controller.state.value!.projection.entries[0], false)
  assert.equal(writes, 1); assert.deepEqual(inputs[0], { appId: 'project', entryId: 'main', pinned: false, order: 10, preferenceRevision: '12' })
  assert.equal(controller.state.value?.projection.entries[0].pinned, false)
  assert.match(controller.state.error, /其他窗口/)
})

test('logout while a preference write is pending invalidates its successful response', async () => {
  const write = deferred<unknown>()
  const controller = createNavigationController({ read: async () => envelope(), write: () => write.promise })
  controller.clear(identity); await controller.refresh()
  const pending = controller.setPreference(controller.state.value!.projection.entries[0], false)
  controller.clear(); write.resolve(envelope()); await pending
  assert.equal(controller.state.status, 'idle'); assert.equal(controller.state.value, null)
})

test('the host transport uses only the fixed local paths and same-origin credentials', async () => {
  const calls: { path: string; options: RequestInit }[] = []
  const fetcher: typeof fetch = async (input, options) => { calls.push({ path: String(input), options: options! }); return new Response(JSON.stringify(envelope()), { headers: { 'Content-Type': 'application/json' } }) }
  const transport = createNavigationTransport(fetcher)
  const signal = new AbortController().signal
  await transport.read(signal)
  await transport.write({ appId: 'project', entryId: 'main', pinned: false, order: 10, preferenceRevision: '12' }, signal)
  assert.deepEqual(calls.map(call => call.path), ['/studio/navigation', '/studio/navigation/preferences'])
  for (const call of calls) { assert.equal(call.options.credentials, 'same-origin'); assert.equal(call.options.redirect, 'error'); assert.equal(call.options.cache, 'no-store') }
})

test('the boot menu read is adopted once, falls back after failure and expires', async () => {
  let reads = 0, fail = false
  const inner = { read: async () => { reads++; if (fail) throw new Error('NAVIGATION_UNAVAILABLE'); return { n: reads } }, write: async () => ({}) }
  const prefetched = prefetchNavigation(inner)
  assert.equal(reads, 1)
  assert.deepEqual(await prefetched.read(new AbortController().signal), { n: 1 })
  assert.deepEqual(await prefetched.read(new AbortController().signal), { n: 2 })
  fail = true
  const failing = prefetchNavigation(inner)
  fail = false
  await assert.doesNotReject(failing.read(new AbortController().signal))
  let clock = 0
  const old = prefetchNavigation(inner, 5000, () => clock)
  const before = reads; clock = 6000
  await old.read(new AbortController().signal)
  assert.equal(reads, before + 1)
})

test('a cached menu seeds only the same identity and only before any live result', async () => {
  const live = { read: async () => envelope(), write: async () => envelope() }
  const controller = createNavigationController(live)
  assert.equal(controller.seed(envelope()), false)
  controller.clear(identity)
  const stranger = { ...identity, userId: identity.organizationId }
  assert.equal(controller.seed(envelope(stranger)), false)
  assert.equal(controller.state.value, null)
  assert.equal(controller.seed(envelope()), true)
  assert.equal(controller.state.status, 'ready')
  assert.equal(controller.seed(envelope()), false)
  await controller.refresh()
  assert.equal(controller.state.status, 'ready')
})

test('a second read never aborts the adopted boot read', async () => {
  let release!: (value: unknown) => void, aborted = false, reads = 0
  const inner = { read: (signal: AbortSignal) => { reads++; if (reads > 1) return Promise.resolve({ n: reads }); signal.addEventListener('abort', () => { aborted = true }); return new Promise(yes => { release = yes }) }, write: async () => ({}) }
  const prefetched = prefetchNavigation(inner)
  const first = prefetched.read(new AbortController().signal)
  assert.deepEqual(await prefetched.read(new AbortController().signal), { n: 2 })
  release({ n: 1 })
  assert.deepEqual(await first, { n: 1 })
  assert.equal(aborted, false)
})
