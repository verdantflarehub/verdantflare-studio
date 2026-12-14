import assert from 'node:assert/strict'
import test from 'node:test'
import {
  createLegacyClient,
  legacyAppLocation,
  legacyLocation,
  legacyMediaBookmarkRedirect,
  legacyTarget,
  selectLegacyCard,
} from '../src/app-center/legacy.ts'
import { createBlenderFetcher, validStudioOrigin, blenderMCPAddress } from '../src/app-center/legacy-blender.ts'
import type { AppCenterCard, AppCenterView } from '../src/app-center/schema.generated.ts'

const digest = `sha256:${'a'.repeat(64)}`, key = `obs:${'b'.repeat(64)}`
const blenderCard = {
  cardKey: key,
  appId: 'blender',
  revision: digest,
  bindingRevision: digest,
  entry: { transport: 'legacy', entryId: 'blender-host-v1' },
} as unknown as AppCenterCard
const view = { revision: digest, items: [blenderCard] } as AppCenterView
const opened = {
  schemaVersion: 1 as const,
  transport: 'legacy' as const,
  adapterId: 'blender-host-v1' as const,
  bindingId: 'legacy-blender-v1',
  bindingRevision: digest,
  route: '/market?blender=instances',
}

test('retired media market bookmarks normalize one-way via replace to pure Wujie routes while /apps/:appId/* falls through to Wujie', () => {
  for (const [bookmark, expectedPath] of [
    ['/market?image=%2Fdashboard%23tasks', '/apps/image-mcp/'],
    ['/market?image=%2Fdashboard%2Ftasks%2Fimgtask-test', '/apps/image-mcp/'],
    [`/market?image=%2Fdashboard%23models&legacyCard=${encodeURIComponent(key)}`, '/apps/image-mcp/'],
    ['/market?video=%2Fdashboard%23tasks', '/apps/video-mcp/'],
    ['/market?video=%2Fdashboard%2Ftasks%2Fvideo_task_1', '/apps/video-mcp/'],
    [`/market?video=%2Fdashboard%23mcp&legacyCard=${encodeURIComponent(key)}`, '/apps/video-mcp/'],
  ] as const) {
    assert.deepEqual(legacyMediaBookmarkRedirect(bookmark), {
      path: expectedPath,
      query: {},
      replace: true,
    })
  }
  assert.equal(legacyMediaBookmarkRedirect('/market?blender=instances'), null)
  assert.equal(legacyMediaBookmarkRedirect('/market?comfyui=instances'), null)
  assert.equal(legacyMediaBookmarkRedirect('/market?image=%2Fdashboard&video=%2Fdashboard'), null)
  assert.equal(legacyMediaBookmarkRedirect('/market?view=installed'), null)
  assert.equal(legacyMediaBookmarkRedirect('/apps/image-mcp/'), null)
  assert.equal(legacyMediaBookmarkRedirect('/apps/video-mcp/'), null)

  // /apps/image-mcp/* and /apps/video-mcp/* must never be hijacked by legacyTarget.
  for (const pureRoute of [
    '/apps/image-mcp/',
    '/apps/image-mcp/tasks',
    '/apps/image-mcp/models',
    '/apps/image-mcp/mcp',
    '/apps/video-mcp/',
    '/apps/video-mcp/tasks',
    '/apps/video-mcp/models',
    '/apps/video-mcp/mcp',
  ]) {
    assert.equal(legacyTarget(pureRoute), null, pureRoute)
  }
})

test('desktop Blender binds management and MCP origin to the original workspace while retired media entries are rejected', async () => {
  const handle = '01980000-0000-4000-8000-000000000001', resourceBase = '/studio/legacy-blender/' + handle
  for (const origin of ['https://studio.invalid', 'http://127.0.0.1:9000', null, 'https://studio.invalid/', 'https://user@studio.invalid', 'http://untrusted.invalid', 'https://studio.invalid/path']) {
    let closed = 0
    const client = createLegacyClient(async (url, init) => {
      if (init!.method === 'DELETE') { assert.equal(url, resourceBase); closed++; return new Response(null, { status: 204 }) }
      assert.equal(url, '/studio/legacy-blender')
      return Response.json(opened, { headers: { 'X-Studio-Legacy-Workspace': handle, ...(origin ? { 'X-Studio-Legacy-Origin': origin } : {}) } })
    }, true)
    if (validStudioOrigin(origin)) {
      assert.deepEqual(await client.open(view, blenderCard), { ...opened, resourceBase, mcpOrigin: origin })
      assert.equal(blenderMCPAddress(origin, 'blenderA', '/mcp/blenderA'), origin + '/mcp/blenderA')
    } else {
      await assert.rejects(client.open(view, blenderCard), /APPCENTER_INVALID_OPEN/)
      assert.equal(closed, 1)
    }
  }

  for (const retiredEntryId of ['image-iframe-v1', 'video-iframe-v1']) {
    const retiredCard = { ...blenderCard, appId: 'image-mcp', entry: { transport: 'legacy', entryId: retiredEntryId } } as unknown as AppCenterCard
    await assert.rejects(createLegacyClient(async () => { throw new Error('must not fetch') }, false).open(view, retiredCard), /APPCENTER_BINDING_CHANGED/)
    await assert.rejects(createLegacyClient(async () => { throw new Error('must not fetch') }, true).open(view, retiredCard), /HOST_UNSUPPORTED/)
  }

  const controller = new AbortController(), raw = '{ "id": "original", "method": "tools/call" }'
  const calls: string[] = []
  const fetcher = createBlenderFetcher(resourceBase, async (url, init) => {
    assert.equal(url, resourceBase + '/requests'); assert.equal(init!.signal, controller.signal); assert.equal(init!.credentials, 'omit')
    calls.push(init!.body as string); return Response.json({ ok: true })
  })
  await fetcher('/mcp/blenderA', { method: 'POST', body: raw, signal: controller.signal })
  await fetcher('/studio/apps/blender/instances', { signal: controller.signal })
  assert.deepEqual(calls.map(value => JSON.parse(value)), [{ method: 'POST', path: '/mcp/blenderA', body: raw }, { method: 'GET', path: '/studio/apps/blender/instances', body: '' }])
  for (const path of ['https://other.invalid/mcp/blenderA', '/api/commands', '/mcp/blenderA?secret=x', '/mcp/%62lenderA']) await assert.rejects(fetcher(path))
  assert.throws(() => blenderMCPAddress('https://studio.invalid', 'blenderA', '/mcp/blenderB'))
  assert.equal(calls.length, 2)
})

test('desktop rejects missing handles and closes a lease whose reply is stale or invalid', async () => {
  await assert.rejects(createLegacyClient(async () => Response.json(opened), true).open(view, blenderCard), /HOST_UNSUPPORTED/)
  const controller = new AbortController(), handle = '01980000-0000-4000-8000-000000000001'
  let closed = 0
  const client = createLegacyClient(async (_url, options) => {
    if (options!.method === 'DELETE') { closed++; return new Response(null, { status: 204 }) }
    controller.abort()
    return Response.json(opened, { headers: { 'X-Studio-Legacy-Workspace': handle, 'X-Studio-Legacy-Origin': 'https://studio.invalid' } })
  }, true)
  await assert.rejects(client.open(view, blenderCard, controller.signal), /REQUEST_CANCELLED/)
  assert.equal(closed, 1)
})

test('finite Blender legacy bookmarks preserve explicit card context and reject retired media or mixed routes', () => {
  for (const route of ['/market?blender=instances', '/market?blender=blender123&panel=overview']) {
    const target = legacyTarget(route)!
    assert.equal(target.route, route)
    assert.equal(target.adapterId, 'blender-host-v1')
    const withCard = legacyLocation(target, key)
    assert.equal(legacyTarget(withCard)?.cardKey, key)
    assert.equal(legacyTarget(withCard)?.route, route)
  }
  assert.equal(legacyAppLocation({ adapterId: 'blender-host-v1', route: '/market?blender=instances' }), '/apps/blender/')
  assert.equal(legacyAppLocation({ adapterId: 'blender-host-v1', route: '/market?blender=blender123&panel=overview' }), '/apps/blender/?blender=blender123&panel=overview')
  assert.equal(legacyTarget('/apps/blender/?blender=blender123&panel=overview')?.adapterId, 'blender-host-v1')
  assert.equal(legacyTarget('/apps/music-mcp/'), null)
  assert.equal(legacyTarget('/apps/installation/dashboard?path=/'), null)
  assert.equal(legacyTarget('/market?card=sample'), null)
  for (const route of [
    '/market?image=%2Fdashboard%23tasks',
    '/market?video=%2Fdashboard%23tasks',
    '/market?image=%2Fdashboard&video=%2Fdashboard',
    '/market?blender=instances&panel=overview',
    '/market?blender=blender123&panel=invalid',
    '/market?blender=blender123&operation=invalid',
    '/market?comfyui=instances#invalid',
    '/market?blender=instances#invalid',
    '/market?blender=inst\tances',
  ]) {
    assert.throws(() => legacyTarget(route), undefined, route)
  }
})

test('bookmark resolution never guesses among same-adapter objects or requires an installation', () => {
  const target = legacyTarget(opened.route)!
  assert.equal(selectLegacyCard(view, target).cardKey, key)
  const other = { ...blenderCard, cardKey: `obs:${'c'.repeat(64)}` }
  const many = { ...view, items: [blenderCard, other] }
  assert.throws(() => selectLegacyCard(many, target), /LEGACY_ENTRY_AMBIGUOUS/)
  assert.equal(selectLegacyCard(many, { ...target, cardKey: other.cardKey }).cardKey, other.cardKey)
  assert.throws(() => selectLegacyCard({ ...view, items: [] }, target), /APPCENTER_OPEN_UNAVAILABLE/)
})

test('legacy open pins the exact Blender input and rejects alternate adapters, routes, extra fields and stale replies', async () => {
  let calls = 0
  const client = createLegacyClient(async (url, options) => {
    calls++; assert.equal(url, '/studio/appcenter/v1/open'); assert.equal(options!.method, 'POST'); assert.equal(options!.redirect, 'error')
    assert.deepEqual(JSON.parse(options!.body as string), { schemaVersion: 1, cardKey: key, entryId: 'blender-host-v1', expectedViewRevision: digest, expectedBindingRevision: digest })
    return Response.json(opened)
  })
  assert.deepEqual(await client.open(view, blenderCard), opened)
  assert.equal(calls, 1)
  for (const change of [
    { adapterId: 'image-iframe-v1' },
    { adapterId: 'video-iframe-v1' },
    { bindingRevision: `sha256:${'c'.repeat(64)}` },
    { route: 'https://other.invalid' },
    { route: '/market?video=%2Fdashboard' },
    { endpoint: 'http://other.invalid' },
    { bindingId: '../other' },
    { route: opened.route + '&legacyCard=' + key },
  ]) {
    const invalid = createLegacyClient(async () => Response.json({ ...opened, ...change }))
    await assert.rejects(invalid.open(view, blenderCard))
  }
  await assert.rejects(createLegacyClient(async () => Response.json({ code: 'APPCENTER_BINDING_CHANGED' }, { status: 409 })).open(view, blenderCard), /APPCENTER_BINDING_CHANGED/)
  await assert.rejects(createLegacyClient(async () => new Response('x'.repeat(17000), { headers: { 'Content-Type': 'application/json' } })).open(view, blenderCard), /APPCENTER_INVALID_OPEN/)
  const controller = new AbortController()
  await assert.rejects(createLegacyClient(async () => { controller.abort(); return Response.json(opened) }).open(view, blenderCard, controller.signal), /REQUEST_CANCELLED/)
})

test('open binding supports pinning and taking revision with opened payload', () => {
  const map = new Map<string, { revision: string; payload?: unknown }>()
  const pinOpen = (id: string, binding: string, payload?: unknown) => { map.set(id, { revision: binding, payload }) }
  const takeOpenBinding = (id: string) => { const item = map.get(id); map.delete(id); return item?.revision }
  const takeOpenEntry = <T = unknown>(id: string) => { const item = map.get(id); map.delete(id); return item as { revision: string; payload?: T } | undefined }

  pinOpen('card-1', 'rev-1', opened)
  const entry = takeOpenEntry<typeof opened>('card-1')
  assert.equal(entry?.revision, 'rev-1')
  assert.deepEqual(entry?.payload, opened)
  assert.equal(takeOpenBinding('card-1'), undefined)

  pinOpen('card-2', 'rev-2')
  assert.equal(takeOpenBinding('card-2'), 'rev-2')
  assert.equal(takeOpenBinding('card-2'), undefined)
})
