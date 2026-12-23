import type { AppContext } from '../app-dashboard/types'

type Entry = { key: string; project: string }
export type SharedOutput = { id: string; index: number; created: number }

// Keep only failed registrations in the creator's recovery queue. No media,
// prompt, or generation arguments. Retry has no access to a generation tool.
export function creationGallery(context: AppContext) {
  const medium = context.appId.replace(/-mcp$/, '')
  const path = '/studio/creation-gallery/' + medium
  const scope = 'vf.gallery.v1:' + JSON.stringify([context.stationId,context.organizationId,
    context.userId,context.installationId,medium]) + ':'
  const headers = { 'X-User-Id': context.userId, 'X-Organization-Id': context.organizationId }
  async function register(entry: Entry, signal: AbortSignal) {
    const name = scope + entry.key
    try {
      localStorage.setItem(name, JSON.stringify(entry))
      const res = await fetch(path, { method:'POST', signal, redirect:'error', credentials:'same-origin',
        headers:{...headers, 'Content-Type':'application/json'}, body:JSON.stringify(entry) })
      if (res.status !== 204) return false
      localStorage.removeItem(name)
      return true
    } catch { return false }
  }
  function failed() {
    return Object.keys(localStorage).filter(k => k.startsWith(scope))
  }
  async function retry(signal: AbortSignal) {
    for (const name of failed()) {
      const entry: Entry = JSON.parse(localStorage.getItem(name) ?? 'null')
      if (entry && name === scope + entry.key) await register(entry,signal)
    }
  }
  async function list(signal: AbortSignal) {
    const res = await fetch(path, { headers, signal, cache:'no-store', redirect:'error', credentials:'same-origin' })
    if (!res.ok) throw Error('GALLERY_UNAVAILABLE')
    const data = await res.json() as { items: SharedOutput[]; pending: boolean }
    return { ...data, failed: failed().length }
  }
  return { register, list, retry, path, medium }
}
