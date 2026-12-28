import type { AppCenterCard } from './schema.generated'
import { actionButtonLabel, reasonLabel } from './labels.ts'

export interface ManagementActionItem {
  kind: string
  id: string | null
  enabled: boolean
  label: string
  reason: string
  purgeDataAvailable?: boolean
}

/** UI consumes v2 permission & placement facts; absent actions remain unavailable. */
export function managementActions(card: AppCenterCard, stale: boolean): ManagementActionItem[] {
  if (card.state === 'not_installed') return []
  const menuItems = card.actions.filter(item => item.placement === 'menu')
  const out: ManagementActionItem[] = []
  for (const action of menuItems) {
    out.push({
      kind: action.kind,
      id: action.kind,
      enabled: !stale && action.enabled,
      label: actionButtonLabel(action),
      reason: stale ? '当前信息已过期，请刷新' : reasonLabel(action.reasonCode),
      purgeDataAvailable: action.options?.purgeDataAvailable,
    })
  }
  return out
}

export function versionLabel(card: AppCenterCard): string {
  return ((card.state !== 'not_installed' ? card.installedVersion : null) ?? card.candidateVersion) ?? '版本待确认'
}
