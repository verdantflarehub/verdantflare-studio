import { reasonLabel } from './labels.ts'
import { forceReasonCodes, forceReasonText } from './force-upgrade.ts'

type Scope = { stationId: string; organizationId: string; userId: string }
import type { Activity } from './upgrade'
export interface UpdateEntry {
  preview?: Activity
  execution?: Activity
  finishedAt: string
  sourceVersion: string
  targetVersion: string
  result: 'succeeded' | 'failed'
  reasonCode: string
  inFlight?: number
}

export function updateReason(entry: UpdateEntry): string {
  if (entry.result === 'succeeded') return ''
  if (entry.reasonCode === 'INSTALLATION_BUSY') {
    const n = entry.inFlight
    return n ? `有 ${n} 条调用未确认结束，未执行更新。` : '有调用未确认结束，未执行更新。'
  }
  const force = forceReasonCodes.find(code => code === entry.reasonCode)
  if (force) return forceReasonText(force)
  switch (entry.reasonCode) {
    case 'NOT_FOUND': return '未找到应用或目标版本。'
    case 'INVALID_ARGUMENT': return '目标版本或更新参数无效。'
    case 'UPGRADE_FAILED': return '更新未完成，未提供具体原因。'
    default: return reasonLabel(entry.reasonCode)
  }
}

export async function readUpdateLog(appId: string, scope: Scope, signal: AbortSignal, request = fetch): Promise<UpdateEntry[]> {
  if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(appId)) throw new Error('Invalid application')
  const response = await request('/studio/appcenter/v2/logs/' + appId, {
    credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal,
  })
  if (!response.ok) throw new Error('Update log unavailable')
  const data = await response.json()
  if (data?.appId !== appId || data.stationId !== scope.stationId || data.organizationId !== scope.organizationId ||
      data.userId !== scope.userId || !Array.isArray(data.items) || data.items.length > 20 ||
      !data.items.every((e: UpdateEntry) => e && typeof e.finishedAt === 'string' && Number.isFinite(Date.parse(e.finishedAt)) &&
        typeof e.sourceVersion === 'string' && typeof e.targetVersion === 'string' && typeof e.reasonCode === 'string' &&
        (e.result === 'succeeded' || e.result === 'failed') &&
        (e.inFlight === undefined || (Number.isSafeInteger(e.inFlight) && e.inFlight >= 0)))) {
    throw new Error('Invalid update log')
  }
  return data.items
}
