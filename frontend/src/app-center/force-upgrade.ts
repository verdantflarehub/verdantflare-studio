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
    case 'FORCE_UNSUPPORTED': return '强制升级不适用于恢复或接管中的安装，升级未执行。'
    case 'FORCE_BASIS_STALE': return '应用状态已变化或已有另一次强制升级，请刷新后重试。'
    case 'INSTALLATION_BUSY': return `升级被在途任务阻止${n === null ? '' : `（${n} 笔）`}。可等待任务完成后重试升级；管理员也可强制升级，正在执行的任务可能中断。`
  }
}

function conflictReason(message: string) {
  return forceReasonCodes.find(code => message === code || message.startsWith(`${code}:`) || message.startsWith(`${code} `))
}

/** Derives the force-upgrade reason from an operation error; other errors keep the code label. */
export function operationFailure(error: CommandOperation['error'], label: (code: string) => string): OperationFailure | null {
  if (!error) return null
  if (error.code === 'CONFLICT') {
    const reason = conflictReason(error.message)
    if (reason) return { code: error.code, reason, text: forceReasonText(reason, error.message.slice(reason.length)) }
  }
  return { code: error.code, reason: null, text: label(error.code) }
}

/** The card shows the blocked upgrade only after an ordinary upgrade failed with INSTALLATION_BUSY and no operation is processing. */
export function upgradeBlocked(card: AppCenterCard, stale: boolean): BlockedUpgradeInfo | null {
  if (stale || card.state === 'processing') return null
  const lastBusy = card.lastOperation?.action === 'upgrade'
    && card.lastOperation.result === 'failed'
    && (card.lastOperation.reasonCode === 'INSTALLATION_BUSY'
      || (card.lastOperation.reasonCode === 'CONFLICT' && conflictReason(card.lastOperation.message ?? '') === 'INSTALLATION_BUSY'))
  if (!lastBusy) return null
  return {
    forceBasisOperationId: card.lastOperation?.operationId ?? card.cardKey,
    failedAt: card.lastOperation?.finishedAt ?? '',
    appVersion: card.candidateVersion ?? card.installedVersion ?? '版本待确认',
    inFlight: card.lastOperation?.message ? count(card.lastOperation.message) : null,
  }
}

export interface ForceUpgradeTarget { currentVersion: string; targetVersion: string }

/** Core offers force upgrade on the upgrade action of any installed app with a released newer version (design 1.1, 2026-12-12). */
export function forceUpgradeTarget(card: AppCenterCard, stale: boolean): ForceUpgradeTarget | null {
  if (stale || card.state === 'processing' || !card.candidateVersion) return null
  const upgradeAction = card.actions.find(item => item.kind === 'upgrade')
  if (!upgradeAction?.options?.forceConfirmation) return null
  return { currentVersion: card.installedVersion ?? '版本待确认', targetVersion: card.candidateVersion }
}

export const inFlightLabel = (value: number | null) => value === null ? '数量待确认' : `${value} 笔`
export const blockedStatus = (value: { inFlight: number | null }) => `升级被在途任务阻止${value.inFlight === null ? '' : `（${value.inFlight} 笔）`}`
