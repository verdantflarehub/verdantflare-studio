type Call = (tool: string, args: Record<string, unknown>, project: string) => Promise<unknown>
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

function encode(bytes: ArrayBuffer) {
  const view = new Uint8Array(bytes)
  let text = ''
  for (let i = 0; i < view.length; i += 8192) text += String.fromCharCode(...view.subarray(i, i + 8192))
  return btoa(text)
}

// The file comes from the host picker, never a path, URL or artifact ID supplied by the app.
export async function readReference(file: File) {
  const ext = file.name.split('.').pop()?.toLowerCase()
  if (!ext || !['png', 'jpg', 'jpeg', 'webp'].includes(ext) || file.size < 1 || file.size > 20 * 1024 * 1024) {
    throw new Error('INVALID_REFERENCE_IMAGE')
  }
  const bytes = await file.arrayBuffer()
  return { bytes, filename: 'reference.' + ext, sha256: await digest(bytes) }
}

export async function uploadReference(medium: 'image' | 'video', call: Call, project: string,
  file: Awaited<ReturnType<typeof readReference>>) {
  const { bytes, filename, sha256 } = file
  const size = bytes.byteLength
  function check(value: unknown, id?: string) {
    const row = value as Row
    if (!row || row.isError || row.error || typeof row.import_id !== 'string' ||
      !/^imp_[0-9a-f]{32}$/.test(row.import_id) || (id && row.import_id !== id) ||
      row.project_id !== project || row.sha256 !== sha256 || row.size !== size || row.filename !== filename ||
      row.purpose !== 'reference' || row.source_verification !== 'local_bytes' ||
      !['uploading', 'committed'].includes(String(row.status)) ||
      !Number.isSafeInteger(row.offset) || Number(row.offset) < 0 || Number(row.offset) > size) {
      throw new Error('REFERENCE_MISMATCH')
    }
    return row
  }
  const invoke = (op: string, args: Row) => call(medium + '.import_' + op, { project_id: project, ...args }, project)
  // Re-picking the same file uses the server's existing verified offset.
  let row = check(await invoke('prepare', {
    idempotency_key: 'vf-ref-' + sha256 + '-' + filename, filename, size, sha256, purpose: 'reference'
  }))
  const id = String(row.import_id)
  const step = Math.min(Number(row.chunk_max_bytes), 512 * 1024)
  if (!Number.isSafeInteger(step) || step < 1) throw new Error('INVALID_CHUNK_SIZE')
  while (row.status === 'uploading' && Number(row.offset) < size) {
    const offset = Number(row.offset)
    const chunk = bytes.slice(offset, offset + step)
    row = check(await invoke('chunk', {
      import_id: id, offset, content_base64: encode(chunk), sha256: await digest(chunk)
    }), id)
    if (row.offset !== offset + chunk.byteLength) throw new Error('REFERENCE_OFFSET_MISMATCH')
  }
  if (row.status !== 'committed') row = check(await invoke('commit', { import_id: id }), id)
  const final = check(await invoke('status', { import_id: id }), id)
  const artifact = final.artifact as Row
  const image = medium === 'image'
  const pattern = image ? /^art-[0-9a-f]{16}$/ : /^art_[0-9a-f]{32}$/
  if (row.status !== 'committed' || final.status !== 'committed' || final.offset !== size ||
      !artifact || artifact.project_id !== project || artifact.sha256 !== sha256 ||
      artifact.artifact_id !== (row.artifact as Row)?.artifact_id || artifact.filename !== filename ||
      typeof artifact.artifact_id !== 'string' || !pattern.test(artifact.artifact_id) ||
      (image ? artifact.size_bytes : artifact.size) !== size || (!image && artifact.operation !== 'video.import') ||
      !String(artifact.media_type).startsWith('image/')) throw new Error('REFERENCE_MISMATCH')
  return { artifactID: artifact.artifact_id, sha256 }
}
