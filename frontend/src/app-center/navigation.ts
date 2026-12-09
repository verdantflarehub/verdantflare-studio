import type { AppCenterState } from './controller'
import type { NavigationEnvelope, NavigationEntry } from '../navigation/controller'
import { openIntentV2 } from './v2-client.ts'

export type AppCenterNavigationEntry = NavigationEntry & { cardKey?: string; bindingRevision?: string; openReason?: string }

/** The menu contributes title/order; the shared v2 snapshot and openBinding permit opening. */
export function appCenterNavigationEntries(navigation: NavigationEnvelope, state: AppCenterState, _now?: number): AppCenterNavigationEntry[] {
  const view = state.value
  const sameScope = view && (['userId', 'organizationId', 'stationId', 'authorizationEpoch'] as const)
    .every(key => view.scope[key] === navigation.projection.scope[key])
  const fresh = Boolean(sameScope && state.status === 'ready')
  return navigation.projection.entries.map(entry => {
    const card = sameScope ? view.items.find(card => card.openBinding?.installationId === entry.installationId
      && card.appId === entry.appId && card.installedVersion === entry.appVersion) : undefined
    const open = card?.actions.find(action => action.kind === 'open')
    // The badge shows the observed v2 state; clicking a stopped App opens the
    // host StoppedAppInterstitial without creating a Dashboard session.
    const offline = Boolean(fresh && card && ['stopped', 'abnormal'].includes(card.state))
    const intent = card ? openIntentV2(card, false) : 'unavailable'
    if (fresh && card?.openBinding?.transport === 'dashboard' && (intent === 'open' || intent === 'start')) {
      const ready = card.state === 'running'
      return {
        ...entry,
        availability: ready ? 'ready' : offline ? 'offline' : 'unknown',
        cardKey: card.cardKey,
        bindingRevision: card.openBinding.bindingRevision,
      }
    }
    return {
      ...entry,
      availability: offline ? 'offline' : 'unknown',
      openReason: !fresh ? 'FACTS_UNAVAILABLE' : !card ? 'APPCENTER_BINDING_CHANGED' : open?.reasonCode ?? 'ENTRY_UNAVAILABLE',
    }
  })
}
