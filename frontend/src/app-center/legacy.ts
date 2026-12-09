import { AppCenterError } from './controller.ts'
import { validStudioOrigin } from './legacy-blender.ts'
import { comfyuiBookmark } from './comfyui-bookmark.ts'
import type { AppCenterCard, AppCenterView } from './schema.generated'

export type LegacyAdapterID = 'image-iframe-v1' | 'video-iframe-v1' | 'blender-host-v1'
export interface LegacyTarget { adapterId: LegacyAdapterID; route: string; cardKey?: string; appId?: string }
export interface LegacyOpened { schemaVersion: 1; transport: 'legacy'; adapterId: LegacyAdapterID; bindingId: string; bindingRevision: string; route: string; resourceBase?: string; mcpOrigin?: string }
type LegacyCompatCard = AppCenterCard & {
  bindingRevision?: string
  entry?: { transport: string; entryId: string; availability?: string } | null
}
const adapterAppIds: Record<LegacyAdapterID, readonly string[]> = {
  'image-iframe-v1': ['image-mcp', 'image-mcp-server', 'image-sr'],
  'video-iframe-v1': ['video-mcp', 'video-mcp-server'],
  'blender-host-v1': ['blender'],
}
function cardMatchesAdapter(card: LegacyCompatCard, adapterId: LegacyAdapterID): boolean {
  if (card.entry) return card.entry.transport === 'legacy' && card.entry.entryId === adapterId
  return adapterAppIds[adapterId].includes(card.appId)
}
export function legacyCardRevision(card: LegacyCompatCard): string {
  return card.bindingRevision ?? card.revision
}
const id = /^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$/
const mediaPath = /^\/dashboard(?:\/tasks\/[a-zA-Z0-9_-]+)?(?:#(?:tasks|models|mcp))?$/
export const srPath = /^\/sr(?:\/new|\/tasks\/[a-zA-Z0-9_-]+)?$/
export const videoPath = /^\/dashboard(?:\/tasks\/[a-zA-Z0-9_-]+)?(?:#(?:tasks|models|mcp|create|higgsfield|higgsfield-task-[a-zA-Z0-9_-]+))?$/
const invalid = (): never => { throw new AppCenterError(400, 'INVALID_LEGACY_ROUTE') }

const legacyAppRoutes: Record<string, { key: 'image' | 'video' | 'blender'; defaultValue: string }> = {
  'image-mcp': { key: 'image', defaultValue: '/dashboard#tasks' },
  'image-mcp-server': { key: 'image', defaultValue: '/dashboard#tasks' },
  'image-sr': { key: 'image', defaultValue: '/sr' },
  'video-mcp': { key: 'video', defaultValue: '/dashboard#tasks' },
  'video-mcp-server': { key: 'video', defaultValue: '/dashboard#tasks' },
  'blender': { key: 'blender', defaultValue: 'instances' },
}

/** Historical query names and unified /apps/:appId/ routes live in this finite compatibility adapter. */
export function legacyTarget(route: string): LegacyTarget | null {
  const imagePath = /^\/apps\/image-mcp\/(tasks\/[a-zA-Z0-9_-]+|models|mcp)\/?$/.exec(route.split('?')[0])
  if (imagePath) route = '/market?image=' + encodeURIComponent(imagePath[1].startsWith('tasks/') ? '/dashboard/' + imagePath[1] : '/dashboard#' + imagePath[1]) + (route.includes('?') ? '&' + route.slice(route.indexOf('?') + 1) : '')
  const srSubPath = /^\/apps\/image-sr\/(new|tasks\/[a-zA-Z0-9_-]+)\/?$/.exec(route.split('?')[0])
  if (srSubPath) route = '/market?image=' + encodeURIComponent('/sr/' + srSubPath[1]) + (route.includes('?') ? '&' + route.slice(route.indexOf('?') + 1) : '')
  const rawPath = route.split(/[?#]/)[0]
  const appMatch = /^\/apps\/([a-z0-9][a-z0-9-]{0,63})\/?$/.exec(rawPath)
  if (appMatch) {
    const legacyApp = legacyAppRoutes[appMatch[1]]
    if (!legacyApp) return null
    if (route.length > 2048 || /[\\\u0000-\u001f\u007f]/.test(route) || route.includes('#')) return invalid()
    const u = new URL(route, 'https://studio.invalid')
    if (u.origin !== 'https://studio.invalid') return invalid()
    const q = u.searchParams
    if (!q.has(legacyApp.key)) {
      const pathParam = q.get('path')
      if (pathParam !== null && (legacyApp.key === 'image' || legacyApp.key === 'video')) {
        q.delete('path')
        q.set(legacyApp.key, pathParam)
      } else {
        q.set(legacyApp.key, legacyApp.defaultValue)
      }
    }
    route = '/market?' + q.toString()
  } else if (rawPath !== '/market') return null
  if (route.length > 2048 || /[\\\u0000-\u001f\u007f]/.test(route)) return invalid()
  const u = new URL(route, 'https://studio.invalid')
  if (u.origin !== 'https://studio.invalid' || u.pathname !== '/market') return invalid()
  const q = u.searchParams
  if (comfyuiBookmark(route)) return null
  if (!['image', 'video', 'blender'].some(key => q.has(key))) return null
  if (u.hash || route.includes('#')) return invalid()
  q.forEach((_value, key) => { if (q.getAll(key).length !== 1) invalid() })
  const cardKey = q.get('legacyCard') ?? undefined
  if (cardKey !== undefined && !id.test(cardKey)) return invalid()
  q.delete('legacyCard')
  const finish = (adapterId: LegacyAdapterID): LegacyTarget => { q.sort(); return { adapterId, route: '/market?' + q.toString(), cardKey } }
  for (const [key, adapter] of [['image', 'image-iframe-v1'], ['video', 'video-iframe-v1']] as const) {
    if (q.has(key)) {
      const value = q.get(key)!
      const ok = key === 'video' ? videoPath.test(value) : (mediaPath.test(value) || srPath.test(value))
      if (q.size !== 1 || !ok) return invalid()
      const target = finish(adapter)
      if (key === 'image') target.appId = srPath.test(value) ? 'image-sr' : 'image-mcp'
      return target
    }
  }
  const alias = q.get('blender') ?? ''
  if (!['instances', 'create'].includes(alias) && !/^blender[A-Za-z0-9_-]{1,57}$/.test(alias)) return invalid()
  const pairs: [string, string][] = []; q.forEach((value, key) => pairs.push([key, value]))
  for (const [key, value] of pairs) {
    if (key === 'blender') continue
    if (key === 'panel' && !['instances', 'create'].includes(alias) && ['overview', 'resources', 'activity'].includes(value)) continue
    if (key === 'operation' && q.has('panel') && /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(value)) continue
    return invalid()
  }
  return finish('blender-host-v1')
}

export function legacyLocation(opened: Pick<LegacyOpened, 'adapterId' | 'route'>, cardKey: string): string {
  const target = legacyTarget(opened.route)
  if (!target || target.adapterId !== opened.adapterId || !id.test(cardKey)) return invalid()
  return target.route + '&legacyCard=' + encodeURIComponent(cardKey)
}

export function legacyAppLocation(opened: Pick<LegacyOpened, 'adapterId' | 'route'>, cardKey?: string): string {
  const target = legacyTarget(opened.route)
  if (!target || target.adapterId !== opened.adapterId || (cardKey !== undefined && !id.test(cardKey))) return invalid()
  const u = new URL(target.route, 'https://studio.invalid')
  const q = u.searchParams
  const appSlug = opened.adapterId === 'image-iframe-v1' ? 'image-mcp' : opened.adapterId === 'video-iframe-v1' ? 'video-mcp' : 'blender'
  if (opened.adapterId === 'image-iframe-v1') {
    const path = q.get('image')!
    if (srPath.test(path)) {
      const sub = path === '/sr' ? '' : path.slice('/sr/'.length)
      return '/apps/image-sr/' + sub + (cardKey ? '?legacyCard=' + encodeURIComponent(cardKey) : '')
    }
    return '/apps/image-mcp/' + (path.startsWith('/dashboard/tasks/') ? path.slice('/dashboard/'.length).split('#')[0] : ['models', 'mcp'].includes(path.split('#')[1]) ? path.split('#')[1] : '') + (cardKey ? '?legacyCard=' + encodeURIComponent(cardKey) : '')
  }
  if (opened.adapterId === 'video-iframe-v1' && q.get('video') === '/dashboard#tasks') q.delete('video')
  else if (opened.adapterId === 'blender-host-v1' && q.get('blender') === 'instances' && q.size === 1) q.delete('blender')
  if (cardKey) q.set('legacyCard', cardKey)
  const qs = q.toString()
  return `/apps/${appSlug}/` + (qs ? '?' + qs : '')
}

export function selectLegacyCard(view: AppCenterView, target: LegacyTarget): AppCenterCard {
  let matches = (view.items as LegacyCompatCard[]).filter(card => cardMatchesAdapter(card, target.adapterId)
    && (!target.cardKey || target.cardKey === card.cardKey))
  if (matches.length > 1 && target.appId) {
    const byApp = matches.filter(card => card.appId === target.appId || (target.appId === 'image-mcp' && card.appId === 'image-mcp-server'))
    if (byApp.length) matches = byApp
  }
  if (!matches.length) throw new AppCenterError(409, 'APPCENTER_OPEN_UNAVAILABLE')
  if (matches.length !== 1) throw new AppCenterError(409, 'LEGACY_ENTRY_AMBIGUOUS')
  return matches[0]
}

export function legacyAdapterCardCount(items: readonly AppCenterCard[], adapterId: LegacyAdapterID, appId?: string): number {
  return (items as readonly LegacyCompatCard[]).filter(c => cardMatchesAdapter(c, adapterId)
    && (adapterId !== 'image-iframe-v1' || !appId || c.appId === appId)).length
}

const desktopWorkspace = /^\/studio\/legacy-(?:media|blender)\/[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
export function createLegacyClient(fetcher: typeof fetch = fetch, desktop = typeof location !== 'undefined' && new URLSearchParams(location.search).get('host') === 'desktop') {
  async function close(opened: Pick<LegacyOpened, 'resourceBase'>): Promise<void> {
    if (!desktop || !opened.resourceBase || !desktopWorkspace.test(opened.resourceBase)) return
    await fetcher(opened.resourceBase, { method: 'DELETE', credentials: 'omit', cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(5000) }).catch(() => undefined)
  }
  return { close, async open(view: AppCenterView, card: AppCenterCard, signal?: AbortSignal): Promise<LegacyOpened> {
    const compat = card as LegacyCompatCard
    const entry = compat.entry
    const rev = legacyCardRevision(compat)
    if (!entry || entry.transport !== 'legacy') throw new AppCenterError(409, 'APPCENTER_OPEN_UNAVAILABLE')
    if (desktop && !['image-iframe-v1', 'video-iframe-v1', 'blender-host-v1'].includes(entry.entryId)) throw new AppCenterError(409, 'HOST_UNSUPPORTED')
    const localPrefix = entry.entryId === 'blender-host-v1' ? '/studio/legacy-blender' : '/studio/legacy-media'
    const response = await fetcher(desktop ? localPrefix : '/studio/appcenter/v1/open', { method: 'POST', credentials: desktop ? 'omit' : 'same-origin', cache: 'no-store', redirect: 'error', signal,
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ schemaVersion: 1, cardKey: card.cardKey, entryId: entry.entryId,
        expectedViewRevision: view.revision, expectedBindingRevision: rev }) })
    const resourceBase = desktop ? localPrefix + '/' + response.headers.get('X-Studio-Legacy-Workspace') : undefined
    const mcpOrigin = desktop && entry.entryId === 'blender-host-v1' ? response.headers.get('X-Studio-Legacy-Origin') : undefined
    if (!response.body || response.headers.get('Content-Type')?.split(';')[0].trim() !== 'application/json') {
      await close({ resourceBase }); throw new AppCenterError(502, 'APPCENTER_INVALID_OPEN')
    }
    const reader = response.body.getReader(), decoder = new TextDecoder('utf-8', { fatal: true })
    let length = 0, text = ''
    try {
      for (;;) { const chunk = await reader.read(); if (chunk.done) break; length += chunk.value.byteLength
        if (length > 16384) throw new AppCenterError(502, 'APPCENTER_INVALID_OPEN')
        text += decoder.decode(chunk.value, { stream: true }) }
      text += decoder.decode()
      const value = JSON.parse(text)
      if (signal?.aborted) throw new AppCenterError(408, 'REQUEST_CANCELLED')
      if (!response.ok) throw new AppCenterError(response.status, typeof value?.code === 'string' && /^[A-Z][A-Z0-9_]{0,127}$/.test(value.code) ? value.code : 'APPCENTER_OPEN_UNAVAILABLE')
      if (desktop && (!resourceBase || !desktopWorkspace.test(resourceBase))) throw new AppCenterError(409, 'HOST_UNSUPPORTED')
      if (mcpOrigin !== undefined && !validStudioOrigin(mcpOrigin)) throw new AppCenterError(502, 'APPCENTER_INVALID_OPEN')
      if (!value || Object.keys(value).sort().join(',') !== 'adapterId,bindingId,bindingRevision,route,schemaVersion,transport'
        || value.schemaVersion !== 1 || value.transport !== 'legacy' || value.adapterId !== entry.entryId
        || typeof value.bindingId !== 'string' || !id.test(value.bindingId) || value.bindingRevision !== rev
        || typeof value.route !== 'string') throw new AppCenterError(502, 'APPCENTER_INVALID_OPEN')
      const target = legacyTarget(value.route)
      if (!target || target.adapterId !== value.adapterId || target.cardKey || target.route !== value.route) throw new AppCenterError(502, 'APPCENTER_INVALID_OPEN')
      return desktop ? { ...value, resourceBase, ...(mcpOrigin ? { mcpOrigin } : {}) } : value as LegacyOpened
    } catch (error) { await reader.cancel().catch(() => undefined); await close({ resourceBase }); throw error }
    finally { reader.releaseLock() }
  } }
}
