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

test('maps /apps/image-sr/* routes cleanly without ?path= or ?legacyCard=', () => {
  const listTarget = legacyTarget('/apps/image-sr/')
  assert.deepEqual(listTarget, { adapterId: 'image-iframe-v1', route: '/market?image=%2Fsr', cardKey: undefined, appId: 'image-sr' })
  assert.equal(legacyAppLocation({ adapterId: 'image-iframe-v1', route: listTarget!.route }), '/apps/image-sr/')

  const newTarget = legacyTarget('/apps/image-sr/new')
  assert.deepEqual(newTarget, { adapterId: 'image-iframe-v1', route: '/market?image=%2Fsr%2Fnew', cardKey: undefined, appId: 'image-sr' })
  assert.equal(legacyAppLocation({ adapterId: 'image-iframe-v1', route: newTarget!.route }), '/apps/image-sr/new')

  const detailTarget = legacyTarget('/apps/image-sr/tasks/imgtask-42')
  assert.deepEqual(detailTarget, { adapterId: 'image-iframe-v1', route: '/market?image=%2Fsr%2Ftasks%2Fimgtask-42', cardKey: undefined, appId: 'image-sr' })
  assert.equal(legacyAppLocation({ adapterId: 'image-iframe-v1', route: detailTarget!.route }), '/apps/image-sr/tasks/imgtask-42')
})

test('disambiguates coexisting image-mcp and image-sr cards under image-iframe-v1', () => {
  const view = {
    items: [makeCard('image-mcp', 'card-mcp'), makeCard('image-sr', 'card-sr')],
  } as unknown as AppCenterView
  assert.equal(selectLegacyCard(view, legacyTarget('/apps/image-sr/')!).cardKey, 'card-sr')
  assert.equal(selectLegacyCard(view, legacyTarget('/apps/image-mcp/')!).cardKey, 'card-mcp')
  assert.equal(legacyAdapterCardCount(view.items, 'image-iframe-v1', 'image-sr'), 1)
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
