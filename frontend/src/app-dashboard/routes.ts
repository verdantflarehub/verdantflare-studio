import { assertAppPath } from './sdk.ts'

export const installationPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
export const appIdPattern = /^(?![0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$)[a-z0-9][a-z0-9-]{0,63}$/
const projectCategories = new Set(['script', 'image', 'character', 'music', 'video', 'creative_video', 'ai_short_drama'])

/** A cached Dashboard from another app must never supply the current root link. */
export function dashboardAppId(target: string, resolved?: { appId: string; installationId: string }): string | undefined {
  if (appIdPattern.test(target)) return target
  if (installationPattern.test(target) && resolved?.installationId === target && appIdPattern.test(resolved.appId)) return resolved.appId
  return undefined
}

export function instanceWorkspaceLocation(installationId: string, workspaceSessionId: string) {
  if (!installationPattern.test(installationId) || !/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(workspaceSessionId)) throw new Error('INVALID_WORKSPACE')
  return `/apps/${installationId}/instances/${workspaceSessionId}`
}

export function canonicalAppPath(appId: string | undefined, path = '/'): string {
  assertAppPath(path)
  const u = new URL(path, 'https://app.invalid')
  if (appId === 'project') {
    if (u.pathname === '/' || u.pathname === '/projects') {
      const cat = u.searchParams.get('category')
      if (cat && projectCategories.has(cat)) {
        u.pathname = '/' + cat
        u.searchParams.delete('category')
      } else if (u.pathname === '/projects' && !cat && !u.search) {
        u.pathname = '/ai_short_drama'
      }
    } else if (projectCategories.has(u.pathname.slice(1)) && u.searchParams.get('category') === u.pathname.slice(1)) {
      u.searchParams.delete('category')
    }
  } else if (appId === 'resources') {
    if (u.pathname === '/') {
      const view = u.searchParams.get('view')
      if (view === 'storage' || view === 'tasks') {
        u.pathname = '/' + view
        u.searchParams.delete('view')
      } else if (view === 'monitor') {
        u.searchParams.delete('view')
      }
    } else if (u.pathname === '/monitor') {
      u.pathname = '/'
    }
  }
  return u.pathname + u.search
}

export function dashboardSdkRoute(appId: string | undefined, path = '/'): string {
  assertAppPath(path)
  const u = new URL(path, 'https://app.invalid')
  if (appId === 'project') {
    if (u.pathname === '/') {
      u.pathname = '/projects'
      if (!u.searchParams.has('category')) u.searchParams.set('category', 'ai_short_drama')
    } else if (projectCategories.has(u.pathname.slice(1))) {
      const cat = u.pathname.slice(1)
      const next = new URLSearchParams({ category: cat })
      u.searchParams.forEach((v, k) => { if (k !== 'category') next.set(k, v) })
      return '/projects?' + next.toString()
    }
  } else if (appId === 'resources') {
    if (u.pathname === '/storage' || u.pathname === '/tasks') {
      const view = u.pathname.slice(1)
      u.pathname = '/'
      u.searchParams.set('view', view)
    } else if (u.pathname === '/monitor') {
      u.pathname = '/'
      u.searchParams.delete('view')
    }
  }
  return u.pathname + u.search
}

export function dashboardLocation(appId: string, path = '/') {
  if (!appIdPattern.test(appId)) throw new Error('INVALID_APP_ID')
  const canonical = canonicalAppPath(appId, path)
  const u = new URL(canonical, 'https://app.invalid')
  const query: Record<string, string> = {}
  u.searchParams.forEach((v, k) => { query[k] = v })
  return { path: u.pathname === '/' ? `/apps/${appId}/` : `/apps/${appId}${u.pathname}`, query }
}

export function dashboardRoutePath(value: unknown): string {
  if (value === undefined) return '/'
  if (typeof value !== 'string') throw new Error('INVALID_PATH')
  assertAppPath(value)
  return value
}

export function browserDashboardPath(route: { params?: Record<string, unknown>; query?: Record<string, unknown> }, appId?: string): string {
  const subpath = route.params?.subpath
  const segments = Array.isArray(subpath)
    ? subpath.filter((s): s is string => typeof s === 'string' && s.length > 0)
    : typeof subpath === 'string' && subpath ? [subpath] : []
  if (Array.isArray(subpath) && segments.length !== subpath.length) throw new Error('INVALID_PATH')
  if (segments.length === 0 && route.query?.path !== undefined) {
    return canonicalAppPath(appId, dashboardRoutePath(route.query.path))
  }
  const basePath = segments.length > 0 ? '/' + segments.join('/') : '/'
  const params = new URLSearchParams()
  for (const [k, v] of Object.entries(route.query ?? {})) {
    if (k === 'path') continue
    if (typeof v === 'string') params.set(k, v)
    else if (v !== undefined) throw new Error('INVALID_PATH')
  }
  const qs = params.toString()
  return canonicalAppPath(appId, dashboardRoutePath(basePath + (qs ? '?' + qs : '')))
}

const worldOwnedBreadcrumbPrefixes = new Set([
  'character', 'pose', 'costume', 'scene', 'sound', 'music',
  'shot', 'script', 'knowledge', 'collections', 'learn',
])

function matchesSegmentPrefix(pathname: string, prefixes: ReadonlySet<string>): boolean {
  const first = pathname.slice(1).split('/', 1)[0]
  return first.length > 0 && prefixes.has(first) && (pathname === '/' + first || pathname.startsWith('/' + first + '/'))
}

const mediaDashboards = new Set(['image-mcp', 'video-mcp', 'speech-mcp', 'music-mcp'])

const selfOwnedBreadcrumbApps = new Set(['jimeng', 'midjourney', 'apimart', 'image-sr'])

/** Only suppress the host on routes where the visible dashboard takes over navigation. */
export function dashboardOwnsBreadcrumb(appId: string | undefined, value: unknown): boolean {
  if (appId && selfOwnedBreadcrumbApps.has(appId)) return true
  if (!appId) return false
  try {
    const pathname = dashboardRoutePath(value).split('?')[0]
    if (mediaDashboards.has(appId)) {
      if (/^\/(?:tasks|models|mcp)?$/.test(pathname)) return true
      if (pathname === '/studio') return true
      // Embedded Image hides its own trail. The other task views include the task title and list link.
      if (appId === 'image-mcp') return false
      return /^\/tasks\/[^/]+$/.test(pathname)
        || (appId === 'video-mcp' && /^\/dashboard\/tasks\/[^/]+$/.test(pathname))
    }
    if (appId === 'world-mcp') return pathname === '/' || pathname === '/reconstruct-jobs'
    if (appId === 'world') {
      return pathname === '/' || pathname === '/reconstruct-jobs' || pathname === '/publish' || pathname.startsWith('/item/') || matchesSegmentPrefix(pathname, worldOwnedBreadcrumbPrefixes)
    }
    return appId === 'project' && (pathname === '/projects' || matchesSegmentPrefix(pathname, projectCategories))
  } catch { return false }
}

export interface DashboardBreadcrumbItem {
  label: string
  location?: ReturnType<typeof dashboardLocation>
}

const hostBreadcrumbLabels: Record<string, string> = {
  tasks: '任务',
  models: '模型',
  mcp: 'MCP',
  create: '新建',
  new: '新建任务',
  higgsfield: 'Higgsfield 任务',
  sr: '超分',
  storage: '存储',
  monitor: '监控',
  settings: '设置',
  history: '历史',
}

function decodeBreadcrumbSegment(segment: string): string {
  try { return decodeURIComponent(segment) } catch { return segment }
}

/** Build host breadcrumb trail items after the app root for apps that do not own their own breadcrumbs. */
export function dashboardSubrouteBreadcrumb(appId: string | undefined, value: unknown): DashboardBreadcrumbItem[] {
  if (!appId || !appIdPattern.test(appId) || dashboardOwnsBreadcrumb(appId, value)) return []
  let pathname: string
  try {
    pathname = new URL(dashboardRoutePath(value), 'https://app.invalid').pathname
  } catch { return [] }
  const segments = pathname.split('/').filter(Boolean)
  if (segments.length === 0) return []
  if ((appId === 'image-mcp' || appId === 'video-mcp') && segments.length === 1 && segments[0] === 'studio') {
    return [{ label: '创建与编辑' }]
  }
  return segments.map((segment, index) => {
    const decoded = decodeBreadcrumbSegment(segment)
    const isLast = index === segments.length - 1
    const label = index === 0
      ? (hostBreadcrumbLabels[decoded] ?? decoded)
      : (!isLast ? (hostBreadcrumbLabels[decoded] ?? decoded) : (decoded === 'new' ? hostBreadcrumbLabels.new : decoded))
    if (isLast) return { label }
    return { label, location: dashboardLocation(appId, '/' + segments.slice(0, index + 1).join('/')) }
  })
}
