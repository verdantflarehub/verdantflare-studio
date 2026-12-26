import { digest, uploadReference } from './creation-reference.ts'
import { fixedID } from './creation-receipt.ts'

const endpoint = '/studio/artifacts/video-reference'
type Options = {
  uuid: () => string
  storage: Pick<Storage, 'getItem' | 'setItem'>
  lock: <T>(key: string, op: () => Promise<T>) => Promise<T>
  current: () => boolean
  fetcher: typeof fetch
  identity: { station_id: string; organization_id: string; user_id: string }
}

export async function memberReference(options: Options, project: string, file: File) {
  const { station_id: stationId, organization_id: organizationId, user_id: userId } = options.identity
  const mime = file?.type
  const video = mime === 'video/mp4'
  if (!(file instanceof File) || ![stationId, organizationId, userId, project].every(id => fixedID.test('vfa1_' + id)) ||
      (!video && !['image/png', 'image/jpeg', 'image/webp'].includes(mime)) ||
      !file.size || file.size > (video ? 128 : 10) * 1024 * 1024) throw Error('INVALID_REFERENCE')
  const bytes = await file.arrayBuffer()
  const sha256 = await digest(bytes)
  const request = async (metadata: string, body?: ArrayBuffer) => {
    if (!options.current()) throw Error('CONTEXT_CHANGED')
    const headers: Record<string, string> = {
      'X-VF-Actor': [stationId, organizationId, userId].join(':'),
      'Content-Type': body ? 'application/octet-stream' : 'application/json'
    }
    if (body) headers['X-Artifact-Metadata'] = metadata
    const { fetcher } = options
    const response = await fetcher(endpoint, { method: body ? 'PUT' : 'POST', headers,
      body: body ?? metadata, cache: 'no-store', credentials: 'same-origin', redirect: 'error',
      signal: AbortSignal.timeout(90000) })
    if (response.status !== 200 || !options.current()) throw Error('REFERENCE_UNAVAILABLE')
    return response.json()
  }
  return uploadReference({ ...options, context: { stationId, organizationId, userId },
    async writeReference(intent, data) {
      const metadata = JSON.stringify(intent)
      const receipt = await request(metadata)
      if (receipt?.status !== 'prepared') return receipt
      if (Object.keys(receipt).length !== 2 || receipt.content_path !== endpoint) throw Error('REFERENCE_MISMATCH')
      return request(metadata, data)
    }
  }, project, { bytes, mime, sha256 })
}
