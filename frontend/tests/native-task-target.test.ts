import test from 'node:test'
import assert from 'node:assert/strict'
import { nativeTaskLocation, nativeTaskTarget } from '../src/navigation/native-task-target.ts'
import type { AppCenterView } from '../src/app-center/schema.generated'

const now = Date.parse('2026-10-15T12:00:00Z')
const digest = `sha256:${'a'.repeat(64)}`
const target = { appId: 'video-mcp', path: '/dashboard/tasks/video_task_original' }
const card = {
  appId: 'video-mcp',
  cardKey: 'installation:01a130a5-2000-7000-8000-000000000003',
  state: 'running',
  installedVersion: '1.0.0',
  openBinding: {
    installationId: '01a130a5-2000-7000-8000-000000000003',
    appVersion: '1.0.0',
    entryId: 'dashboard',
    transport: 'dashboard',
    bindingRevision: digest,
    installationRevision: 1,
    releaseRevision: digest,
    artifactDigest: digest,
  },
  actions: [{ kind: 'open', enabled: true, placement: 'primary', variant: 'default', reasonCode: null }],
}
const snapshot = () => ({
  schemaVersion: 2,
  generatedAt: new Date(now - 1000).toISOString(),
  syncedAt: new Date(now - 1000).toISOString(),
  stale: false,
  scope: { authorizationEpoch: 'epoch' },
  items: [structuredClone(card)],
}) as unknown as AppCenterView

test('native task navigation maps historical media task paths onto pure Wujie AppDashboard locations', () => {
  assert.deepEqual(nativeTaskLocation(target, snapshot(), now, 'epoch'), {
    path: '/apps/video-mcp/tasks/video_task_original',
    query: {},
  })
  assert.equal(nativeTaskTarget({ appId: 'project', path: '/' }), null)
  assert.equal(nativeTaskTarget({ appId: 'image-mcp', path: '/' }), null)
  assert.equal(nativeTaskTarget({ appId: 'video-mcp', path: '/models' }), null)
  assert.deepEqual(nativeTaskTarget({ appId: 'image-mcp', path: '/dashboard/tasks/imgtask_original' }), {
    appId: 'image-mcp',
    path: '/tasks/imgtask_original',
  })
  assert.deepEqual(nativeTaskTarget({ appId: 'image-mcp-server', path: '/dashboard/tasks/imgtask_original' }), {
    appId: 'image-mcp',
    path: '/tasks/imgtask_original',
  })
  assert.deepEqual(nativeTaskTarget({ appId: 'video-mcp-server', path: '/' }), {
    appId: 'video-mcp',
    path: '/',
  })
  for (const path of ['/dashboard', '/dashboard/tasks/id?retry=true', '/dashboard/tasks/id#tasks', '/dashboard/tasks/../models', '/dashboard/tasks/%69d', '/dashboard/tasks/id/other']) {
    assert.throws(() => nativeTaskTarget({ ...target, path }), /INVALID_NAVIGATION/)
  }
})

test('stale, revoked, unavailable, wrong-product and ambiguous targets fail before navigation', () => {
  assert.throws(() => nativeTaskLocation(target, snapshot(), now + 180_000, 'epoch'), /VIEW_EXPIRED/)
  assert.throws(() => nativeTaskLocation(target, snapshot(), now, 'other'), /CONTEXT_CHANGED/)
  for (const mutate of [
    (v: AppCenterView) => { v.items = [] },
    (v: AppCenterView) => { v.items[0].openBinding = null },
    (v: AppCenterView) => { v.items[0].appId = 'other' },
    (v: AppCenterView) => { v.items.push(structuredClone(v.items[0])) },
    (v: AppCenterView) => { v.items[0].state = 'not_installed' },
  ]) { const view = snapshot(); mutate(view); assert.throws(() => nativeTaskLocation(target, view, now, 'epoch')) }
})
