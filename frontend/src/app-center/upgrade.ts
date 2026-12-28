import type { AppCenterCard } from './schema.generated'

export interface Activity {
  state: 'idle' | 'busy' | 'unknown'
  count: number | null
  checkedAt: string
  reason?: string
  admission?: string
}
export interface UpgradePreview {
  installationId: string
  previewToken: string
  expiresAt: string
  activity: Activity
}
export function activityText(a: Activity): string {
  if (a.state === 'idle' && a.count === 0) return '当前没有在途任务。'
  if (a.state === 'busy' && Number.isSafeInteger(a.count) && Number(a.count) > 0)
    return '有 ' + a.count + ' 个在途任务，更新可能中断这些任务。任务记录将保留，请勿重复提交。'
  const causes: Record<string,string> = {
    probe_timeout: '任务查询超时', no_ready_replica: '没有就绪副本', activity_not_declared: '当前版本未提供只读任务统计',
    token_not_configured: '任务查询未配置', endpoint_unreachable: '任务服务不可达', endpoint_http_error: '查询接口返回错误',
  }
  return (causes[a.reason ?? ''] ?? '无法核实在途任务') + '，更新可能中断正在执行的任务。'
}

async function query(phase: 'preview' | 'status', body: object) {
  const res = await fetch('/studio/appcenter/v2/upgrade-' + phase, {
    method: 'POST', credentials: 'same-origin', redirect: 'error', cache: 'no-store',
    headers: { 'Content-Type': 'application/json' }, signal: AbortSignal.timeout(12000), body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error('UPGRADE_UNAVAILABLE')
  return res.json()
}
export async function previewUpgrade(card: AppCenterCard): Promise<UpgradePreview> {
  const data = await query('preview', { cardKey: card.cardKey, expectedRevision: card.revision, targetVersion: card.candidateVersion })
  if (data?.cardKey !== card.cardKey || data.expectedRevision !== card.revision || data.targetVersion !== card.candidateVersion
    || data.currentVersion !== card.installedVersion || !data.installationId || typeof data.previewToken !== 'string'
    || !Number.isFinite(Date.parse(data.expiresAt)) || !Number.isFinite(Date.parse(data.activity?.checkedAt)))
    throw new Error('STALE_REVISION')
  return data
}

export async function upgradeStatus(idempotencyKey: string, app: string, target: string) {
  const { operation } = await query('status', { idempotencyKey })
  if (!operation?.operation_id || operation.app_id !== app || operation.app_version !== target) throw new Error('UPGRADE_UNAVAILABLE')
  return operation
}
