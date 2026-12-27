import { fixedID } from './creation-receipt.ts'
type Row = Record<string, unknown>

export async function digest(bytes: ArrayBuffer): Promise<string> {
  const hash = await crypto.subtle.digest('SHA-256', bytes)
  return Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, '0')).join('')
}

// Only a reduced preview crosses into the app. The original stays in this
// dashboard session until the user explicitly submits, removes it or leaves.
export async function referenceThumbnail(file: File) {
  return (await referencePreview(file)).thumbnail
}

export async function referencePreview(file: File) {
  const { sha256 } = await readReference(file)
  const bitmap = await createImageBitmap(file)
  try {
    if (bitmap.width * bitmap.height > 50_000_000) throw Error('INVALID_REFERENCE_IMAGE')
    const scale = Math.min(1, 144 / Math.max(bitmap.width, bitmap.height))
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.round(bitmap.width * scale))
    canvas.height = Math.max(1, Math.round(bitmap.height * scale))
    const ctx = canvas.getContext('2d')
    if (!ctx) throw Error('INVALID_REFERENCE_IMAGE')
    ctx.drawImage(bitmap,0,0,canvas.width,canvas.height)
    return { thumbnail: canvas.toDataURL('image/png'), sha256 }
  } finally { bitmap.close() }
}

// The file comes from the host picker, never a path, URL or artifact ID supplied by the app.
export async function readReference(file: File) {
  const ext = file.name.split('.').pop()?.toLowerCase()
  if (!ext || !['png', 'jpg', 'jpeg', 'webp'].includes(ext) || file.size < 1 || file.size > 20 * 1024 * 1024) {
    throw new Error('INVALID_REFERENCE_IMAGE')
  }
  const bytes = await file.arrayBuffer()
  const mime = ext === 'jpg' || ext === 'jpeg' ? 'image/jpeg' : 'image/' + ext
  return { bytes, mime, sha256: await digest(bytes) }
}

type Intent = { mode: 'prepare_media'; write_id: string; source: {kind: 'user_import'; project_id: string}
  mime: string; size: number; sha256: string }
export type ReferenceWriter = (intent: Intent, bytes: ArrayBuffer) => Promise<unknown>

export async function uploadReference(deps: {
  writeReference?: ReferenceWriter
  storage: Pick<Storage, 'getItem' | 'setItem'>
  uuid: () => string
  lock: <T>(name: string, operation: () => Promise<T>) => Promise<T>
  context: { stationId: string; organizationId: string; userId: string }
}, project: string, file: Awaited<ReturnType<typeof readReference>>, verifySelection?: () => void) {
  const { bytes, mime, sha256 } = file
  const { stationId, organizationId, userId } = deps.context
  const size = bytes.byteLength
  const key = 'vf.reference.v1:' + JSON.stringify([stationId, organizationId, userId, project, sha256, size, mime])
  const write = deps.writeReference
  if (!write) throw Error('CAPABILITY_DENIED')
  return deps.lock(key, async () => {
    // The picker can release a handle while another upload holds this lock.
    verifySelection?.()
    const saved = deps.storage.getItem(key)
    const id = saved ?? deps.uuid()
    if (!fixedID.test('vfa1_' + id)) throw Error('REFERENCE_MISMATCH')
    if (!saved) deps.storage.setItem(key, id)
    if (deps.storage.getItem(key) !== id) throw Error('RECOVERY_STORAGE_UNAVAILABLE')
    const result = await write({ mode: 'prepare_media', write_id: id, source: {kind:'user_import', project_id:project},
      mime, size, sha256 }, bytes) as Row
    verifySelection?.()
    if (result?.status === 'pending' || result?.status === 'ambiguous') throw Error('REFERENCE_NOT_READY')
    if (result?.status !== 'hit' || Object.keys(result).length !== 5 || typeof result.artifact_id !== 'string' ||
      !fixedID.test(result.artifact_id) || result.sha256 !== sha256 || result.size !== size || result.mime !== mime) {
      throw Error('REFERENCE_MISMATCH')
    }
    return { artifactID: result.artifact_id, sha256 }
  })
}
