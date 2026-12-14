import test from 'node:test'
import assert from 'node:assert/strict'
import {
  effectiveServerDisplayName,
  isSettingsPath,
  resolveSettingsDomain,
  visibleSettingsTabs,
} from '../src/platform/settingsRoutes.ts'

test('isSettingsPath enforces exact /settings or /settings/ segment boundary', () => {
  for (const p of [
    '/settings',
    '/settings/',
    '/settings/account',
    '/settings/preferences',
    '/settings/server',
    '/settings/clients',
    '/settings/members',
  ]) {
    assert.equal(isSettingsPath(p), true, p)
  }
  for (const p of ['/', '/market', '/settings-other', '/settings_legacy', '/apps/settings']) {
    assert.equal(isSettingsPath(p), false, p)
  }
})

test('visibleSettingsTabs hides members tab for non-admin sessions', () => {
  assert.deepEqual(
    visibleSettingsTabs(true).map(t => t.domain),
    ['account', 'preferences', 'server', 'clients', 'members', 'organizations'],
  )
  assert.deepEqual(
    visibleSettingsTabs(false).map(t => t.domain),
    ['account', 'preferences', 'server', 'clients', 'organizations'],
  )
})

test('resolveSettingsDomain normalizes root, unknown subpaths, and unauthorized members access', () => {
  assert.deepEqual(resolveSettingsDomain('/settings', true), {
    domain: 'account',
    redirect: '/settings/account',
  })
  assert.deepEqual(resolveSettingsDomain('/settings/', false), {
    domain: 'account',
    redirect: '/settings/account',
  })
  assert.deepEqual(resolveSettingsDomain('/settings/unknown', true), {
    domain: 'account',
    redirect: '/settings/account',
  })
  assert.deepEqual(resolveSettingsDomain('/settings/clients/extra', true), {
    domain: 'account',
    redirect: '/settings/account',
  })
  for (const d of ['account', 'preferences', 'server', 'clients'] as const) {
    assert.deepEqual(resolveSettingsDomain(`/settings/${d}`, false), { domain: d })
  }
  assert.deepEqual(resolveSettingsDomain('/settings/members', true, true), { domain: 'members' })
  assert.deepEqual(resolveSettingsDomain('/settings/members', false, true), {
    domain: 'account',
    redirect: '/settings/account',
  })
  // During initial session hydration, wait before kicking out a deep-linked admin.
  assert.deepEqual(resolveSettingsDomain('/settings/members', false, false), { domain: 'members' })
})

test('effectiveServerDisplayName resolves configured name, org fallback, and anonymous default without unready text', () => {
  assert.equal(
    effectiveServerDisplayName({ station_name: '青焰 5090 主站', organization_name: 'VerdantFlare' }, true),
    '青焰 5090 主站',
  )
  assert.equal(
    effectiveServerDisplayName({ station_name: '   ', organization_name: 'VerdantFlare' }, true),
    'VerdantFlare 服务器',
  )
  assert.equal(effectiveServerDisplayName({}, false), 'Studio 服务器')
  assert.equal(effectiveServerDisplayName(null, false), 'Studio 服务器')
})
