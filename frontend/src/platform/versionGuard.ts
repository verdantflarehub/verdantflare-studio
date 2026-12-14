export const STUDIO_FRONTEND_VERSION = import.meta.env?.VITE_STUDIO_VERSION || 'dev'
const reloadGuardKey = 'vf.studio.reloadedBuild.v1'

let remoteBuildVersion: string | null = null
let probing: Promise<boolean> | null = null

function isDesktop(): boolean {
  return typeof location !== 'undefined' && new URLSearchParams(location.search).get('host') === 'desktop'
}

export function hasServerBuildSkew(localVersion = STUDIO_FRONTEND_VERSION, serverVersion = remoteBuildVersion): boolean {
  return Boolean(localVersion && serverVersion && localVersion !== 'dev' && serverVersion !== 'dev' && localVersion !== serverVersion)
}

export function consumeBuildReloadTicket(
  serverVersion: string | null = remoteBuildVersion,
  storage?: Pick<Storage, 'getItem' | 'setItem'>,
  localVersion = STUDIO_FRONTEND_VERSION,
): boolean {
  if (!hasServerBuildSkew(localVersion, serverVersion) || !serverVersion) return false
  try {
    const store = storage ?? globalThis.sessionStorage
    if (!store || store.getItem(reloadGuardKey) === serverVersion) return false
    store.setItem(reloadGuardKey, serverVersion)
    return store.getItem(reloadGuardKey) === serverVersion
  } catch {
    // Reloading without a persistent ticket can trap the user in a reload loop.
    return false
  }
}

export function probeServerBuild(fetcher: typeof fetch = fetch): Promise<boolean> {
  if (isDesktop() || typeof location === 'undefined' || !['http:', 'https:'].includes(location.protocol)) {
    return Promise.resolve(false)
  }
  if (probing) return probing
  probing = (async () => {
    try {
      const res = await fetcher('/health', { method: 'GET', credentials: 'same-origin', cache: 'no-store' })
      if (!res.ok) return false
      const data: unknown = await res.json()
      if (data && typeof data === 'object' && 'service' in data && data.service === 'verdantflare-studio'
        && 'version' in data && typeof data.version === 'string' && /^[0-9A-Za-z._+-]{1,64}$/.test(data.version)) {
        remoteBuildVersion = data.version
      }
      return hasServerBuildSkew()
    } catch {
      return false
    } finally {
      probing = null
    }
  })()
  return probing
}

export function reloadIfBuildChanged(reloader: () => void = () => location.reload()): boolean {
  if (isDesktop() || !consumeBuildReloadTicket()) return false
  reloader()
  return true
}
