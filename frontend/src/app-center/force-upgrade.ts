import type { AppCenterCard, CommandOperation } from './schema.generated'

/** Force-upgrade design 4.3: Runtime reports reasons as `CONFLICT` with a `CODE: detail` message. */
export const forceReasonCodes = ['FORCE_IN_PROCESS', 'FORCE_UNVERIFIABLE', 'FORCE_UNSUPPORTED', 'FORCE_BASIS_STALE', 'INSTALLATION_BUSY'] as const
export type ForceReasonCode = typeof forceReasonCodes[number]
export interface OperationFailure { code: string; reason: ForceReasonCode | null; text: string }
export interface BlockedUpgradeInfo {
  forceBasisOperationId: string
  failedAt: string
  appVersion: string
  inFlight: number | null
}

const count = (detail: string) => { const match = /(\d+)/.exec(detail); return match ? Number(match[1]) : null }
const stage = (detail: string) => /stages?[\s:=]+([A-Za-z0-9_.-]+)/i.exec(detail)?.[1] ?? null
const quantity = (n: number | null) => n === null ? '' : ` ${n} 笔`

export function forceReasonText(reason: ForceReasonCode, detail = ''): string {
  const n = count(detail)
  switch (reason) {
    case 'FORCE_IN_PROCESS': return `仍有${quantity(n)}进程内工作（正在提交或写入结果），请等待完成后重试升级。`
    case 'FORCE_UNVERIFIABLE': { const s = stage(detail); return `存在${quantity(n)}无法判明状态的记录${s ? `（阶段 ${s}）` : ''}，不可强制升级。` }
    case 'FORCE_UNSUPPORTED': return '当前渠道版本既不提供交接接口，Runtime 也没有对应版本的受信账本读取，不可强制升级。'
    case 'FORCE_BASIS_STALE': return '引用的失败操作已不是最近一次、版本已变或已被另一次强制升级使用，请刷新后重新判断。'
    case 'INSTALLATION_BUSY': return `升级被在途任务阻止${n === null ? '' : `（${n} 笔）`}。进程内工作必须等待完成；只在已持久化、可按原任务号恢复的记录阻塞时使用强制升级。`
  }
}

/** Derives the force-upgrade reason from an operation error; other errors keep the code label. */
export function operationFailure(error: CommandOperation['error'], label: (code: string) => string): OperationFailure | null {
  if (!error) return null
  if (error.code === 'CONFLICT') {
    const reason = forceReasonCodes.find(code => error.message === code || error.message.startsWith(`${code}:`) || error.message.startsWith(`${code} `))
    if (reason) return { code: error.code, reason, text: forceReasonText(reason, error.message.slice(reason.length)) }
  }
  return { code: error.code, reason: null, text: label(error.code) }
}

/** The card shows the blocked upgrade only while no operation is processing. */
export function upgradeBlocked(card: AppCenterCard, stale: boolean): BlockedUpgradeInfo | null {
  if (stale || card.state === 'processing') return null
  const upgradeAction = card.actions.find(item => item.kind === 'upgrade')
  const lastBusy = card.lastOperation?.action === 'upgrade'
    && card.lastOperation.result === 'failed'
    && card.lastOperation.reasonCode === 'INSTALLATION_BUSY'
  if (!upgradeAction?.options?.forceConfirmation && !lastBusy) return null
  return {
    forceBasisOperationId: card.lastOperation?.operationId ?? card.cardKey,
    failedAt: card.lastOperation?.finishedAt ?? '',
    appVersion: card.candidateVersion ?? card.installedVersion ?? '版本待确认',
    inFlight: card.lastOperation?.message ? count(card.lastOperation.message) : null,
  }
}

export const inFlightLabel = (value: number | null) => value === null ? '数量待确认' : `${value} 笔`
export const blockedStatus = (value: { inFlight: number | null }) => `升级被在途任务阻止${value.inFlight === null ? '' : `（${value.inFlight} 笔）`}`
