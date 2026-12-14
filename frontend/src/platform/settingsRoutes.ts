import type { HostIdentity } from './session.ts'

export const settingsDomains = ['account', 'preferences', 'server', 'clients', 'members', 'organizations'] as const
export type SettingsDomain = typeof settingsDomains[number]

export interface SettingsTabMeta {
  domain: SettingsDomain
  label: string
  path: string
  adminOnly?: boolean
}

export const settingsTabs: readonly SettingsTabMeta[] = Object.freeze([
  { domain: 'account', label: '账号管理', path: '/settings/account' },
  { domain: 'preferences', label: '偏好设置', path: '/settings/preferences' },
  { domain: 'server', label: '服务器设置', path: '/settings/server' },
  { domain: 'clients', label: '客户端接入', path: '/settings/clients' },
  { domain: 'members', label: '团队成员', path: '/settings/members', adminOnly: true },
  { domain: 'organizations', label: '组织权限管理', path: '/settings/organizations' },
])

/**
 * Segment-boundary check for all Studio settings routes.
 * Matches '/settings' and '/settings/*', never '/settings-other'.
 */
export function isSettingsPath(path: string): boolean {
  return path === '/settings' || path.startsWith('/settings/')
}

export function visibleSettingsTabs(isAdmin: boolean): readonly SettingsTabMeta[] {
  return isAdmin ? settingsTabs : settingsTabs.filter(tab => !tab.adminOnly).map(tab => tab.domain === 'organizations' ? {...tab,label:'我的组织'} : tab)
}

export function resolveSettingsDomain(
  path: string,
  isAdmin: boolean,
  roleKnown = true,
): { domain: SettingsDomain; redirect?: string } {
  if (path === '/settings' || path === '/settings/') {
    return { domain: 'account', redirect: '/settings/account' }
  }
  if (!path.startsWith('/settings/')) {
    return { domain: 'account', redirect: '/settings/account' }
  }
  const rest = path.slice('/settings/'.length)
  if (!rest || rest.includes('/')) {
    return { domain: 'account', redirect: '/settings/account' }
  }
  if (!(settingsDomains as readonly string[]).includes(rest)) {
    return { domain: 'account', redirect: '/settings/account' }
  }
  const domain = rest as SettingsDomain
  if (domain === 'members' && roleKnown && !isAdmin) {
    return { domain: 'account', redirect: '/settings/account' }
  }
  return { domain }
}

export function effectiveServerDisplayName(
  identity: HostIdentity | null | undefined,
  connected: boolean,
): string {
  const configured = identity?.station_name?.trim()
  if (configured) return configured
  if (connected) {
    const org = identity?.organization_name?.trim()
    if (org) return `${org} 服务器`
  }
  return 'Studio 服务器'
}
