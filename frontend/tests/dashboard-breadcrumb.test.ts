import { readFileSync } from 'node:fs'
import { parse } from 'vue/compiler-sfc'
import test from 'node:test'
import assert from 'node:assert/strict'
import { dashboardAppId, dashboardLocation } from '../src/app-dashboard/routes.ts'

test('World root stays in World while the prior Project dashboard is cached or its replacement fails', () => {
  const project = { appId: 'project', installationId: '00000000-0000-7000-8000-000000000001' }
  for (const previous of [undefined, project, { ...project, appId: 'resources' }]) {
    const appId = dashboardAppId('world', previous)
    assert.equal(dashboardLocation(appId!).path, '/apps/world/')
  }
  assert.equal(dashboardLocation(dashboardAppId('project', { ...project, appId: 'world' })!).path, '/apps/project/')
})

test('legacy installation links wait for their own resolved identity rather than another cached app', () => {
  const world = { appId: 'world', installationId: '00000000-0000-7000-8000-000000000002' }
  const project = { appId: 'project', installationId: '00000000-0000-7000-8000-000000000001' }
  assert.equal(dashboardAppId(world.installationId), undefined)
  assert.equal(dashboardAppId(world.installationId, project), undefined)
  assert.equal(dashboardLocation(dashboardAppId(world.installationId, world)!).path, '/apps/world/')
  for (const target of ['', '../world', 'https://outside.invalid', '/apps/world']) assert.equal(dashboardAppId(target, world), undefined)
  assert.equal(dashboardAppId(world.installationId, { ...world, appId: '../world' }), undefined)
})

test('Studio dashboard and bookmark hosts leave navigation to the application', () => {
  for (const file of ['app-dashboard/AppDashboardWorkspace.vue', 'app-center/ComfyUIBookmarkWorkspace.vue']) {
    const source = readFileSync(new URL('../src/' + file, import.meta.url), 'utf8')
    const { descriptor, errors } = parse(source)
    assert.deepEqual(errors, [])
    const template = descriptor.template!.content
    assert.doesNotMatch(template, /dashboard-context|breadcrumb|面包屑/i)
    if (file.includes('Bookmark')) {
      assert.match(template, /<h1>.*instance\?\.name/)
      assert.match(template, /router\.push\(returnLocation\)/)
    } else {
      assert.match(template, /<AppDashboardHost[\s\S]*?:title="navigationChild\?\.title \?\? title"/)
      assert.match(template, /<AppInstanceHost/)
    }
  }
})
