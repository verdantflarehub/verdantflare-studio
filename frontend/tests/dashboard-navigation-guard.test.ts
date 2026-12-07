import test from 'node:test'
import assert from 'node:assert/strict'
import { inspectNavigation, inspectNavigationOrReopen } from '../src/app-dashboard/navigation-guard.ts'

test('browser back while permission inspection is pending cancels late navigation', async () => {
  let location = '/list?filter=unassessed', resolve!: () => void, committed = false
  const inspection = new Promise<void>(r => { resolve = r })
  const pending = inspectNavigation(new AbortController().signal, () => location, () => inspection).then(() => { committed = true })
  location = '/list?filter=excluded'
  resolve()
  await assert.rejects(pending, /NAVIGATION_SUPERSEDED/)
  assert.equal(committed, false)
})

test('stable navigation still requires successful permission inspection', async () => {
  let checked = false
  await inspectNavigation(new AbortController().signal, () => '/list', async () => { checked = true })
  assert.equal(checked, true)
  await assert.rejects(inspectNavigation(new AbortController().signal, () => '/list', async () => { throw Error('DENIED') }), /DENIED/)
})

test('cancelled inspection cannot complete a pending navigation', async () => {
  const controller = new AbortController()
  await assert.rejects(inspectNavigation(controller.signal, () => '/list', async () => { controller.abort() }), { name: 'AbortError' })
  await assert.rejects(inspectNavigation(controller.signal, () => '/list', async () => assert.fail('must not inspect')), { name: 'AbortError' })
})

test('expired dashboard session requests host reopen unless cancelled or superseded', async () => {
  const expired = async () => { throw new Error('DASHBOARD_SESSION_EXPIRED') }
  assert.equal(await inspectNavigationOrReopen(new AbortController().signal, () => '/apps/project/character?tab=extensions&item=ext003', async () => {}), 'ok')
  assert.equal(await inspectNavigationOrReopen(new AbortController().signal, () => '/apps/project/character?tab=extensions&item=ext003', expired), 'reopen')

  let location = '/apps/project/character?tab=extensions&item=ext003', reject!: (err: Error) => void
  const pending = inspectNavigationOrReopen(new AbortController().signal, () => location, () => new Promise((_, r) => { reject = r }))
  location = '/apps/project/character?tab=extensions'
  reject(new Error('DASHBOARD_SESSION_EXPIRED'))
  await assert.rejects(pending, /NAVIGATION_SUPERSEDED/)

  const controller = new AbortController()
  await assert.rejects(inspectNavigationOrReopen(controller.signal, () => '/apps/project/character', async () => {
    controller.abort()
    throw new Error('DASHBOARD_SESSION_EXPIRED')
  }), { name: 'AbortError' })

  await assert.rejects(inspectNavigationOrReopen(new AbortController().signal, () => '/apps/project/character', async () => {
    throw new Error('DASHBOARD_DENIED')
  }), /DASHBOARD_DENIED/)
})
