import type { AppCenterView } from '../app-center/schema.generated'
import { appCenterTargetLocation } from './app-target.ts'
import type { AppTarget } from './app-target'

const mediaHubAliases: Record<string, 'image-mcp' | 'video-mcp'> = {
  'image-mcp': 'image-mcp',
  'image-mcp-server': 'image-mcp',
  'video-mcp': 'video-mcp',
  'video-mcp-server': 'video-mcp',
}

/**
 * Maps historical media `/dashboard/tasks/:taskId` openApp requests onto pure
 * Wujie AppDashboard paths (`/tasks/:taskId`). Standard pure paths return null
 * so `AppDashboardWorkspace` resolves them directly via `appCenterTargetLocation`.
 */
export function nativeTaskTarget(target: AppTarget): AppTarget | null {
  const canonicalAppId = mediaHubAliases[target.appId]
  if (!canonicalAppId) return null
  if (!target.path.startsWith('/dashboard')) {
    return target.appId === canonicalAppId ? null : { appId: canonicalAppId, path: target.path }
  }
  const match = /^\/dashboard\/tasks\/([a-zA-Z0-9_-]{1,256})$/.exec(target.path)
  if (!match) throw new Error('INVALID_NAVIGATION')
  return { appId: canonicalAppId, path: `/tasks/${match[1]}` }
}

/** Caller supplies a freshly decoded, identity-bound snapshot and its server clock. */
export function nativeTaskLocation(target: AppTarget, view: AppCenterView, now: number, authorizationEpoch: string) {
  const normalized = nativeTaskTarget(target)
  if (!normalized) throw new Error('INVALID_NAVIGATION')
  return appCenterTargetLocation(normalized, view, now, authorizationEpoch)
}
