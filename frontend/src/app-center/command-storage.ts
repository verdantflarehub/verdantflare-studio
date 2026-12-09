import { validAppCommand, validCommandSubmit } from './schema.generated.ts'
import type { Identity } from './controller'
import type { AppCommand, CommandCore } from './schema.generated'

export interface PendingCommand { key: string; body: string; operationId: string | null; protocol?: 'legacy' }
export interface CommandLease { scope: string; epoch: number }
export interface CommandStorage {
  load(scope: string): Promise<{ lease: CommandLease; records: PendingCommand[] }>
  put(lease: CommandLease, record: PendingCommand): Promise<void>
  remove(lease: CommandLease, key: string): Promise<void>
  clear(scope: string): Promise<void>
  importLegacy(lease: CommandLease, records: PendingCommand[]): Promise<void>
}
export const commandScope = (identity: Identity) => JSON.stringify([identity.userId, identity.organizationId, identity.stationId])
export const storageError = () => new Error('APPCENTER_RECOVERY_STORAGE_UNAVAILABLE')
export function parsePending(record: PendingCommand, scope: string): CommandCore | { command: AppCommand } {
  if (!record || Object.keys(record).sort().join(',') !== (record.protocol === 'legacy' ? 'body,key,operationId,protocol' : 'body,key,operationId') || typeof record.body !== 'string'
    || new TextEncoder().encode(JSON.stringify(record)).length > 16 << 10) throw storageError()
  const value: unknown = JSON.parse(record.body)
  const input = record.protocol === 'legacy' ? validAppCommand(value) ? { command: value } : null : validCommandSubmit(value) ? value.prepared : null
  if (!input || JSON.stringify(value) !== record.body || input.command.idempotency_key !== record.key) throw storageError()
  const who: unknown = JSON.parse(scope)
  if (!Array.isArray(who) || who.length !== 3 || who[1] !== input.command.organization_id || who[2] !== input.command.station_id
    || record.operationId !== null && !/^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(record.operationId)) throw storageError()
  return input
}

/**
 * In-memory command storage (AppCenter v2 §7.2: IndexedDB recovery queue removed).
 * Preserves the CommandStorage interface for scope isolation and retry within the
 * current tab session without persisting pending queues to IndexedDB.
 */
export function createCommandStorage(_factory?: IDBFactory): CommandStorage {
  interface Bucket { epoch: number; records: PendingCommand[] }
  const buckets = new Map<string, Bucket>()
  const getBucket = (scope: string): Bucket => {
    let bucket = buckets.get(scope)
    if (!bucket) {
      bucket = { epoch: 0, records: [] }
      buckets.set(scope, bucket)
    }
    return bucket
  }
  const check = (bucket: Bucket, lease: CommandLease) => {
    if (bucket.epoch !== lease.epoch) throw new Error('APPCENTER_RECOVERY_SCOPE_CHANGED')
  }
  return {
    load: async scope => {
      const bucket = getBucket(scope)
      return { lease: { scope, epoch: bucket.epoch }, records: [...bucket.records] }
    },
    put: async (lease, record) => {
      const bucket = getBucket(lease.scope)
      check(bucket, lease)
      const prepared = parsePending(record, lease.scope)
      const index = bucket.records.findIndex(item => item.key === record.key)
      if (index >= 0) {
        const old = bucket.records[index]
        if (old.body !== record.body || old.operationId && old.operationId !== record.operationId) throw storageError()
        bucket.records[index] = record
      } else {
        if (bucket.records.length >= 100) throw new Error('APPCENTER_RECOVERY_LIMIT')
        if (bucket.records.some(item => parsePending(item, lease.scope).command.app_id === prepared.command.app_id)) throw new Error('APPCENTER_RECOVERY_PENDING')
        bucket.records.push(record)
      }
    },
    remove: async (lease, key) => {
      const bucket = getBucket(lease.scope)
      check(bucket, lease)
      bucket.records = bucket.records.filter(item => item.key !== key)
    },
    clear: async scope => {
      const bucket = getBucket(scope)
      bucket.records = []
      bucket.epoch++
    },
    importLegacy: async (lease, records) => {
      const bucket = getBucket(lease.scope)
      check(bucket, lease)
      for (const record of records) {
        if (record.protocol !== 'legacy') throw storageError()
        parsePending(record, lease.scope)
        const index = bucket.records.findIndex(item => item.key === record.key)
        if (index < 0) { bucket.records.push(record); continue }
        const old = bucket.records[index]
        if (old.protocol !== 'legacy' || old.body !== record.body || old.operationId && record.operationId && old.operationId !== record.operationId) throw new Error('APPCENTER_LEGACY_CONFLICT')
        if (!old.operationId && record.operationId) bucket.records[index] = record
      }
      if (bucket.records.length > 100) throw new Error('APPCENTER_RECOVERY_LIMIT')
    },
  }
}
