import { AppCenterError } from './controller.ts'
import { validStudioOrigin } from './legacy-blender.ts'
import { comfyuiBookmark } from './comfyui-bookmark.ts'
import type { AppCenterCard, AppCenterView } from './schema.generated'

export type LegacyAdapterID = 'blender-host-v1'
export interface LegacyTarget { adapterId: LegacyAdapterID; route: string; cardKey?: string; appId?: string }
export interface LegacyOpened { schemaVersion: 1; transport: 'legacy'; adapterId: LegacyAdapterID; bindingId: string; bindingRevision: string; route: string; resourceBase?: string; mcpOrigin?: string }
type LegacyCompatCard = AppCenterCard & {
  bindingRevision?: string
  entry?: { transport: string; entryId: string; availability?: string } | null
}
const adapterAppIds: Record<LegacyAdapterID, readonly string[]> = {
  'blender-host-v1': ['blender'],
}
function cardMatchesAdapter(card: LegacyCompatCard, adapterId: LegacyAdapterID): boolean {
  if (card.entry) return card.entry.transport === 'legacy' && card.entry.entryId === adapterId
  return adapterAppIds[adapterId]?.includes(card.appId) === true
}
export function legacyCardRevision(card: LegacyCompatCard): string {
  return card.bindingRevision ?? card.revision
}
const id = /^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$/
const invalid = (): never => { throw new AppCenterError(400, 'INVALID_LEGACY_ROUTE') }

const legacyAppRoutes: Record<string, { key: 'blender'; defaultValue: string }> = {
  'blender': { key: 'blender', defaultValue: 'instances' },
}

/**
 * Normalizes retired `/market?image=...` and `/market?video=...` bookmarks into
 * pure Wujie AppDashboard routes via a one-way `replace` navigation.
 */
export function legacyMediaBookmarkRedirect(route: string): {
  path: '/apps/image-mcp/' | '/apps/video-mcp/'
  query: Record<string, never>
  replace: true
} | null {
  if (!route || route.length > 2048 || /[\\\u0000-\u001f\u007f]/.test(route) || route.includes('#')) return null
  let u: URL
  try { u = new URL(route, 'https://studio.invalid') }
  catch { return null }
  if (u.origin !== 'https://studio.invalid' || u.pathname !== '/market' || u.hash) return null
  const q = u.searchParams
  if (q.has('comfyui') || q.has('blender')) return null
  const hasImage = q.has('image')
  const hasVideo = q.has('video')
  if ((hasImage && hasVideo) || (!hasImage && !hasVideo)) return null
  let allowedKeys = true
  q.forEach((_val, key) => {
    if (key !== 'image' && key !== 'video' && key !== 'legacyCard') allowedKeys = false
    if (q.getAll(key).length !== 1) allowedKeys = false
  })
  if (!allowedKeys) return null
  const cardKey = q.get('legacyCard')
  if (cardKey !== null && !id.test(cardKey)) return null
  const value = (hasImage ? q.get('image') : q.get('video')) ?? ''
  if (!value.startsWith('/')) return null
  return {
    path: hasImage ? '/apps/image-mcp/' : '/apps/video-mcp/',
    query: {},
    replace: true,
  }
}

/** Historical Blender query names and unified /apps/blender/ routes live in this finite compatibility adapter. */
export function legacyTarget(route: string): LegacyTarget | null {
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
      q.set(legacyApp.key, legacyApp.defaultValue)
    }
    route = '/market?' + q.toString()
  } else if (rawPath !== '/market') return null
  if (route.length > 2048 || /[\\\u0000-\u001f\u007f]/.test(route)) return invalid()
  const u = new URL(route, 'https://studio.invalid')
  if (u.origin !== 'https://studio.invalid' || u.pathname !== '/market') return invalid()
  const q = u.searchParams
  if (comfyuiBookmark(route)) return null
  if (q.has('image') || q.has('video')) return invalid()
  if (!q.has('blender')) return null
  if (u.hash || route.includes('#')) return invalid()
  q.forEach((_value, key) => { if (q.getAll(key).length !== 1) invalid() })
  const cardKey = q.get('legacyCard') ?? undefined
  if (cardKey !== undefined && !id.test(cardKey)) return invalid()
  q.delete('legacyCard')
  const finish = (adapterId: LegacyAdapterID): LegacyTarget => { q.sort(); return { adapterId, route: '/market?' + q.toString(), cardKey } }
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
  if (q.get('blender') === 'instances' && q.size === 1) q.delete('blender')
  if (cardKey) q.set('legacyCard', cardKey)
  const qs = q.toString()
  return `/apps/blender/` + (qs ? '?' + qs : '')
}

export function selectLegacyCard(view: AppCenterView, target: LegacyTarget): AppCenterCard {
  let matches = (view.items as LegacyCompatCard[]).filter(card => cardMatchesAdapter(card, target.adapterId)
    && (!target.cardKey || target.cardKey === card.cardKey))
  if (matches.length > 1 && target.appId) {
    const byApp = matches.filter(card => card.appId === target.appId)
    if (byApp.length) matches = byApp
  }
  if (!matches.length) throw new AppCenterError(409, 'APPCENTER_OPEN_UNAVAILABLE')
  if (matches.length !== 1) throw new AppCenterError(409, 'LEGACY_ENTRY_AMBIGUOUS')
  return matches[0]
}

export function legacyAdapterCardCount(items: readonly AppCenterCard[], adapterId: LegacyAdapterID): number {
  return (items as readonly LegacyCompatCard[]).filter(c => cardMatchesAdapter(c, adapterId)).length
}

const desktopWorkspace = /^\/studio\/legacy-blender\/[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
export function createLegacyClient(fetcher: typeof fetch = fetch, desktop = typeof location !== 'undefined' && new URLSearchParams(location.search).get('host') === 'desktop') {
  async function close(opened: Pick<LegacyOpened, 'resourceBase'>): Promise<void> {
    if (!desktop || !opened.resourceBase || !desktopWorkspace.test(opened.resourceBase)) return
    await fetcher(opened.resourceBase, { method: 'DELETE', credentials: 'omit', cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(5000) }).catch(() => undefined)
  }
  return { close, async open(view: AppCenterView, card: AppCenterCard, signal?: AbortSignal): Promise<LegacyOpened> {
    const compat = card as LegacyCompatCard
    const inferredAdapter = (Object.entries(adapterAppIds) as [LegacyAdapterID, readonly string[]][])
      .find(([, ids]) => ids.includes(card.appId))?.[0]
    const entry = compat.entry ?? (card.state !== 'not_installed' && card.installedVersion !== null && inferredAdapter
      ? { transport: 'legacy', entryId: inferredAdapter }
      : null)
    const rev = legacyCardRevision(compat)
    if (!entry || entry.transport !== 'legacy') throw new AppCenterError(409, 'APPCENTER_OPEN_UNAVAILABLE')
    if (entry.entryId !== 'blender-host-v1') throw new AppCenterError(409, desktop ? 'HOST_UNSUPPORTED' : 'APPCENTER_BINDING_CHANGED')
    const localPrefix = '/studio/legacy-blender'
    const response = await fetcher(desktop ? localPrefix : '/studio/appcenter/v1/open', { method: 'POST', credentials: desktop ? 'omit' : 'same-origin', cache: 'no-store', redirect: 'error', signal,
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ schemaVersion: 1, cardKey: card.cardKey, entryId: entry.entryId,
        expectedViewRevision: view.revision, expectedBindingRevision: rev }) })
    const resourceBase = desktop ? localPrefix + '/' + response.headers.get('X-Studio-Legacy-Workspace') : undefined
    const mcpOrigin = desktop ? response.headers.get('X-Studio-Legacy-Origin') : undefined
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
      const validBindingRev = compat.bindingRevision !== undefined
        ? value.bindingRevision === rev
        : typeof value.bindingRevision === 'string' && /^sha256:[a-f0-9]{64}$/.test(value.bindingRevision)
      if (!value || Object.keys(value).sort().join(',') !== 'adapterId,bindingId,bindingRevision,route,schemaVersion,transport'
        || value.schemaVersion !== 1 || value.transport !== 'legacy' || value.adapterId !== entry.entryId
        || typeof value.bindingId !== 'string' || !id.test(value.bindingId) || !validBindingRev
        || typeof value.route !== 'string') throw new AppCenterError(502, 'APPCENTER_INVALID_OPEN')
      const target = legacyTarget(value.route)
      if (!target || target.adapterId !== value.adapterId || target.cardKey || target.route !== value.route) throw new AppCenterError(502, 'APPCENTER_INVALID_OPEN')
      return desktop ? { ...value, resourceBase, ...(mcpOrigin ? { mcpOrigin } : {}) } : value as LegacyOpened
    } catch (error) { await reader.cancel().catch(() => undefined); await close({ resourceBase }); throw error }
    finally { reader.releaseLock() }
  } }
}
