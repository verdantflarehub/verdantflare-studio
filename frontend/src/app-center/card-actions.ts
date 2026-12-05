import type { AppCenterCard } from './schema.generated'
import { actionLabels, reasonLabel } from './labels.ts'

/** UI consumes permission facts; absent actions remain unavailable. */
export function managementActions(card: AppCenterCard, stale: boolean) {
  if (!card.installation || card.installation.state === 'removed') return []
  const has = (kind: string) => card.actions.some(item => item.kind === kind)
  // A blocked upgrade offers a retry and, for app managers, the forced upgrade.
  const kinds = [...(has('upgrade') ? ['upgrade'] as const : []), ...(has('force_upgrade') ? ['force_upgrade'] as const : []), 'stop', 'delete'] as const
  return kinds.map(kind => {
    const action = card.actions.find(item => item.kind === kind)
    return { kind, id: action?.id ?? null, enabled: !stale && action?.enabled === true,
      label: kind === 'upgrade' && card.upgradeBlocked ? '重试升级' : actionLabels[kind],
      reason: stale ? '当前信息已过期，请刷新' : reasonLabel(action?.reasonCode ?? (action ? null : 'ACTION_UNSUPPORTED')) }
  })
}

export function versionLabel(card: AppCenterCard): string {
  return (card.installation ? card.installedVersion : card.candidateVersion) ?? '版本待确认'
}
