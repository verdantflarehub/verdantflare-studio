import test from 'node:test'
import assert from 'node:assert/strict'
import { legacyAdapterCardCount, legacyAppLocation, legacyTarget, selectLegacyCard } from '../src/app-center/legacy.ts'
import { mediaAdapter, SR_UPLOAD_MAX_BYTES, validMediaRequest, validMediaUpload } from '../src/app-center/legacy-media.ts'
import type { AppCenterCard, AppCenterView } from '../src/app-center/schema.generated'

function makeCard(appId: string, cardKey: string): AppCenterCard {
  return {
    cardKey,
    appId,
    bindingRevision: 'rev-' + appId,
    display: { name: appId, description: '', groupId: 'image' },
    entry: { transport: 'legacy', entryId: 'image-iframe-v1' },
    actions: [{ id: 'open', kind: 'open', enabled: true }],
  } as unknown as AppCenterCard
}

test('migrated operator routes (including image-sr) bypass legacy v1 intercepts and enter Wujie AppDashboard', () => {
  for (const route of [
    '/apps/image-sr/',
    '/apps/image-sr/engines',
    '/apps/image-sr/new',
    '/apps/image-sr/tasks/imgtask-42',
    '/apps/photocraft/',
    '/apps/image-moss/',
    '/apps/image-face-fusion/',
    '/apps/speech-indextts2/',
    '/apps/speech-cosyvoice3/',
    '/apps/world-mirror/',
    '/apps/world-3dgs/',
    '/apps/world-dlss5/',
    '/apps/music-3/',
    '/apps/music-acestep/',
    '/apps/music-uvr5/',
    '/apps/music-rvc/',
    '/apps/music-yue2/',
    '/apps/video-lipsync/',
    '/apps/video-h3-charswap/',
    '/apps/video-engine-cluster/',
  ]) {
    assert.equal(legacyTarget(route), null, `${route} must not be intercepted by legacy v1 router`)
  }
  assert.throws(() => legacyTarget('/market?image=%2Fsr'), /INVALID_LEGACY_ROUTE/)
  assert.equal(legacyTarget('/apps/image-mcp/')?.adapterId, 'image-iframe-v1')
  assert.equal(legacyAppLocation({ adapterId: 'image-iframe-v1', route: '/market?image=%2Fdashboard%23tasks' }), '/apps/image-mcp/')
})

test('retains image-mcp under image-iframe-v1 while ignoring dynamic image-sr cards', () => {
  const view = {
    items: [
      makeCard('image-mcp', 'card-mcp'),
      { cardKey: 'image-sr', appId: 'image-sr', display: { name: 'image-sr', description: '', groupId: 'image' }, actions: [{ kind: 'open', enabled: true }] },
    ],
  } as unknown as AppCenterView
  assert.equal(selectLegacyCard(view, legacyTarget('/apps/image-mcp/')!).cardKey, 'card-mcp')
  assert.equal(legacyAdapterCardCount(view.items, 'image-iframe-v1', 'image-sr'), 0)
  assert.equal(legacyAdapterCardCount(view.items, 'image-iframe-v1', 'image-mcp'), 1)
})

test('enforces SR API allowlist, UTF-8 1 MiB JSON cap, and 19.5 MiB upload contract', () => {
  const img = mediaAdapter('image-iframe-v1')!
  const vid = mediaAdapter('video-iframe-v1')!
  assert.equal(validMediaRequest(img, 'GET', '/api/sr/status', null), true)
  assert.equal(validMediaRequest(img, 'GET', '/api/sr/tasks?scale=2', null), true)
  assert.equal(validMediaRequest(img, 'GET', '/api/sr/tasks/imgtask-1', null), true)
  assert.equal(validMediaRequest(img, 'POST', '/api/sr/tasks', '{"scale":2}'), true)
  assert.equal(validMediaRequest(img, 'GET', '/api/sr/unknown', null), false)
  // Multi-byte CJK string: 400k chars = 1.2 MB UTF-8 > 1 MiB
  assert.equal(validMediaRequest(img, 'POST', '/api/sr/tasks', '中'.repeat(400_000)), false)

  assert.equal(validMediaUpload(img, { path: '/api/sr/upload', filename: 'a.png', mime: 'image/png', bytes: new ArrayBuffer(1024) }), true)
  assert.equal(validMediaUpload(img, { path: '/api/sr/upload', filename: 'a.svg', mime: 'image/svg+xml', bytes: new ArrayBuffer(1024) }), false)
  assert.equal(validMediaUpload(img, { path: '/api/sr/upload', filename: 'big.png', mime: 'image/png', bytes: new ArrayBuffer(SR_UPLOAD_MAX_BYTES + 1) }), false)
  assert.equal(validMediaUpload(img, { path: '/api/artifacts/upload', filename: 'a.png', mime: 'image/png', bytes: new ArrayBuffer(1024) }), false)
  assert.equal(validMediaUpload(vid, { path: '/api/sr/upload', filename: 'a.png', mime: 'image/png', bytes: new ArrayBuffer(1024) }), false)
})
