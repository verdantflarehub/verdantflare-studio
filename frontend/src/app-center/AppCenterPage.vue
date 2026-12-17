<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import { useAppCenterStore } from './store'
import { selectCards } from './controller'
import { directoryLocation, directoryView } from './directory-route'
import { actionButtonLabel, actionLabels, reasonLabel } from './labels'
import type { AppCenterCard } from './schema.generated'
import AppCard from './AppCard.vue'
import DatabasePermissions from './DatabasePermissions.vue'
import { readAccess } from './database-access'
import AppCommandConfirm from './AppCommandConfirm.vue'
import AppForceUpgradeConfirm from './AppForceUpgradeConfirm.vue'
import StoppedAppInterstitial from './StoppedAppInterstitial.vue'
import { versionLabel } from './card-actions'
import { forceUpgradeTarget, upgradeBlocked } from './force-upgrade'
import { openIntentV2 } from './v2-client'
import AppDashboardWorkspace from '../app-dashboard/AppDashboardWorkspace.vue'
import { createDashboardWebClient } from '../app-dashboard/web-client'
import { dashboardLocation } from '../app-dashboard/routes'
import AppInstallDetail from './AppInstallDetail.vue'
import LegacyWorkspace from './LegacyWorkspace.vue'
import AppRuntimeNotice from './AppRuntimeNotice.vue'
import ComfyUIBookmarkWorkspace from './ComfyUIBookmarkWorkspace.vue'
import { comfyuiBookmark } from './comfyui-bookmark'
import { legacyTarget, selectLegacyCard } from './legacy'
import {
  createScopedNoticeController,
  matchesRuntimeTarget,
  openDashboardWithSingleBindingRetry,
} from './open-ux'
import type { NoticeOriginView, RuntimeNoticeMessage } from './open-ux'

const host = useHostStore(), store = useAppCenterStore(), route = useRoute(), router = useRouter()
store.setVisible('directory', true)
const query = ref(typeof route.query.q === 'string' ? route.query.q : ''), group = ref('all'), filter = ref(directoryView(route.query.view)), menuKey = ref('')
const directoryMessage = ref('')
const runtimeMessage = ref<RuntimeNoticeMessage | null>(null)
const noticeScope = createScopedNoticeController({
  viewMode: 'directory',
  appId: '',
  selectedKey: typeof route.query.card === 'string' ? route.query.card : '',
  filter: filter.value,
  group: group.value,
})
function syncNoticesFromController() {
  directoryMessage.value = noticeScope.directoryMessage
  runtimeMessage.value = noticeScope.runtimeMessage ? { ...noticeScope.runtimeMessage } : null
}
function setDirectoryNotice(text: string) {
  noticeScope.setDirectoryMessage(text)
  syncNoticesFromController()
}
function clearDirectoryNotice() {
  noticeScope.clearDirectoryMessage()
  syncNoticesFromController()
}
function setRuntimeNotice(appId: string, text: string) {
  noticeScope.setRuntimeMessage(appId, text)
  syncNoticesFromController()
}
function clearRuntimeNotice() {
  noticeScope.clearRuntimeMessage()
  syncNoticesFromController()
}
watch(() => [route.path, route.query.view, route.query.q] as const, ([path, view, q]) => {
  if (path === '/market') {
    filter.value = directoryView(view)
    if (typeof q === 'string') query.value = q
  }
}, { immediate: true })
const returnLocation = computed(() => directoryLocation(filter.value))

const permissionsOpen = ref(false)
watch(() => route.fullPath, () => { permissionsOpen.value = false })
const confirmation = ref<{
  databaseAccess?: boolean
  card: AppCenterCard
  kind: string
  title: string
  scope: string
  impact: string
  originView: NoticeOriginView
  originAppId: string
  purgeDataAvailable?: boolean
} | null>(null)
const confirmationForceTarget = computed(() =>
  confirmation.value?.kind === 'force_upgrade' ? forceUpgradeTarget(confirmation.value.card, false) : null,
)
const submitting = ref(false)
async function confirmCommand(options?: { purgeData?: boolean }) {
  const pending = confirmation.value
  if (!pending || submitting.value) return
  const originToken = noticeScope.captureOrigin(pending.originView, pending.originAppId)
  if (pending.scope !== JSON.stringify(store.state.value?.scope) || !store.canExecute(pending.card.cardKey, pending.kind, pending.card.revision)) {
    confirmation.value = null
    noticeScope.applyAsyncOutcome(originToken, reasonLabel('STALE_REVISION'))
    syncNoticesFromController()
    return
  }
  submitting.value = true
  try {
    await store.execute(pending.card, pending.kind, pending.databaseAccess ? { ...options, databaseAccess: true } : options)
    noticeScope.applyAsyncOutcome(originToken, null)
    syncNoticesFromController()
  } catch (error) {
    noticeScope.applyAsyncOutcome(originToken, reasonLabel(error instanceof Error ? error.message : 'APPCENTER_SUBMISSION_UNKNOWN'))
    syncNoticesFromController()
  } finally {
    submitting.value = false
    confirmation.value = null
  }
}

const manualRefreshing = ref(false)
const syncSummary = computed(() => {
  const raw = store.state.value?.syncedAt ?? store.state.value?.generatedAt
  if (!raw) return ''
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return ''
  const hhmmss = d.toLocaleTimeString('zh-CN', { hour12: false })
  return store.state.stale ? `同步于 ${hhmmss} · 数据已过期` : `同步于 ${hhmmss}`
})
async function refreshPage() {
  if (manualRefreshing.value) return
  manualRefreshing.value = true
  try {
    if (!host.connected) await host.init()
    else await store.refresh(true)
  } finally {
    manualRefreshing.value = false
  }
}

const selectedKey = computed(() => typeof route.query.card === 'string' ? route.query.card : '')
const selected = computed(() => store.state.value?.items.find(card => card.cardKey === selectedKey.value))
const legacy = computed(() => {
  try { return { target: legacyTarget(route.fullPath), comfyui: comfyuiBookmark(route.fullPath), error: '' } }
  catch (error) { return { target: null, comfyui: null, error: error instanceof Error ? error.message : 'INVALID_LEGACY_ROUTE' } }
})
const businessRoute = computed(() => ['app-dashboard', 'app-dashboard-legacy', 'app-instance'].includes(String(route.name)) && !legacy.value.target && !legacy.value.error)
const installationId = computed(() => typeof route.params.appId === 'string' ? route.params.appId : typeof route.params.installationId === 'string' ? route.params.installationId : '')

const runtimeCard = computed(() => {
  const view = store.state.value
  if (!view || store.state.status === 'error') return null
  if (legacy.value.target) { try { return selectLegacyCard(view, legacy.value.target) } catch { return null } }
  if (!businessRoute.value) return null
  return view.items.find(card => matchesRuntimeTarget(card, installationId.value)) ?? null
})

// Stopped-app host interstitial: never opens a Dashboard session while stopped;
// authorized managers can start the app and automatically enter once running.
const pendingStartOpenAppId = ref('')
const startingStoppedApp = ref(false)
const stoppedInterstitialVisible = computed(() => {
  if (!businessRoute.value) return false
  const card = runtimeCard.value
  if (!card) return false
  if (card.state === 'stopped') return true
  if (pendingStartOpenAppId.value === card.appId && card.state === 'processing') return true
  return false
})
const dashboardActive = computed(() =>
  businessRoute.value
  && (store.state.status === 'error' || (store.state.value !== null && !stoppedInterstitialVisible.value)),
)

watch([businessRoute, () => host.connected], ([active, connected]) => {
  if (active && connected && !store.state.value && store.state.status !== 'loading') {
    void store.ensureView()
  }
  if (!active) {
    pendingStartOpenAppId.value = ''
    startingStoppedApp.value = false
  }
}, { immediate: true })

watch(() => runtimeCard.value?.state, nextState => {
  if (pendingStartOpenAppId.value && nextState && nextState !== 'stopped' && nextState !== 'processing') {
    pendingStartOpenAppId.value = ''
    startingStoppedApp.value = false
  }
})

const runtimeTargetAppId = computed(() => runtimeCard.value?.appId ?? (businessRoute.value ? installationId.value : ''))
const activeRuntimeMessage = computed(() => {
  if (!businessRoute.value || !runtimeCard.value || !runtimeMessage.value) return ''
  return runtimeMessage.value.appId === runtimeCard.value.appId ? runtimeMessage.value.text : ''
})

watch(
  () => [route.path, businessRoute.value, legacy.value.target, legacy.value.comfyui, legacy.value.error, runtimeTargetAppId.value, selectedKey.value, filter.value, group.value] as const,
  ([path, inBusiness, legTarget, legComfy, legError, appId, selKey, curFilter, curGroup]) => {
    const inDirectory = path === '/market' && !inBusiness && !legTarget && !legComfy && !legError
    noticeScope.syncScope({
      viewMode: inDirectory ? 'directory' : 'runtime',
      appId: inBusiness ? appId : '',
      selectedKey: selKey,
      filter: curFilter,
      group: curGroup,
    })
    syncNoticesFromController()
  },
  { immediate: true },
)

async function startAndOpenStoppedApp() {
  const card = runtimeCard.value
  if (!card || startingStoppedApp.value) return
  const originToken = noticeScope.captureOrigin('runtime', card.appId)
  pendingStartOpenAppId.value = card.appId
  startingStoppedApp.value = true
  clearRuntimeNotice()
  try {
    await store.execute(card, 'start')
    noticeScope.applyAsyncOutcome(originToken, null)
    syncNoticesFromController()
  } catch (error) {
    pendingStartOpenAppId.value = ''
    noticeScope.applyAsyncOutcome(originToken, reasonLabel(error instanceof Error ? error.message : 'APPCENTER_SUBMISSION_UNKNOWN'))
    syncNoticesFromController()
  } finally {
    startingStoppedApp.value = false
  }
}

const titles = computed(() => Object.fromEntries((store.state.value?.items ?? []).map(card => [card.appId, card.display.name])))
const dashboardClient = createDashboardWebClient(location.origin)

async function authorizeDashboard(target: string, signal: AbortSignal): Promise<string> {
  await store.ensureView()
  if (signal.aborted) throw new Error('REQUEST_CANCELLED')
  const matches = (store.state.value?.items ?? []).filter(item => matchesRuntimeTarget(item, target))
  if (matches.length !== 1) throw new Error('APPCENTER_OPEN_UNAVAILABLE')
  const card = matches[0]
  if (openIntentV2(card, store.state.stale) !== 'open') {
    throw new Error('APPCENTER_OPEN_UNAVAILABLE')
  }
  if (!card.openBinding) {
    throw new Error('DASHBOARD_UNAVAILABLE')
  }
  if (!store.canExecute(card.cardKey, 'open', card.openBinding.bindingRevision)) {
    throw new Error('APPCENTER_OPEN_UNAVAILABLE')
  }
  return card.openBinding.installationId
}

async function openDashboard(id: string, signal?: AbortSignal) {
  return openDashboardWithSingleBindingRetry(id, {
    getView: () => store.state.value,
    isStale: () => store.state.stale,
    canExecute: (cardKey, kind, expectedRevision) => store.canExecute(cardKey, kind, expectedRevision),
    refreshForce: () => store.refresh(true),
    openAppCenterV2: (input, targetInstallationId, reqSignal) =>
      dashboardClient.openAppCenterV2(input, targetInstallationId, reqSignal),
    closeSession: sessionId => dashboardClient.close(sessionId, AbortSignal.timeout(5000)),
  }, signal)
}

const result = computed(() => selectCards(store.state.value, query.value, group.value, filter.value))
const groups = computed(() => {
  const names = new Map((store.state.value?.groups ?? []).map(item => [item.id, item.label]))
  for (const card of store.state.value?.items ?? []) if (!names.has(card.display.groupId)) names.set(card.display.groupId, '未分类')
  return Array.from(names, ([id, label]) => ({ id, label }))
})
const groupMeta: Record<string, { title: string; subtitle: string }> = {
  image: { title: '图像应用', subtitle: 'Image' },
  video: { title: '视频制作', subtitle: 'Video' },
  music: { title: '音频制作', subtitle: 'Music' },
  channel: { title: '渠道管理', subtitle: 'Channel' },
  desktop: { title: '创作工具', subtitle: 'Desktop Tools' },
  system: { title: '系统应用', subtitle: 'System' },
}
const visibleSections = computed(() => {
  const items = result.value.items
  const groupOrder = new Map((store.state.value?.groups ?? []).map((g, idx) => [g.id, g.order ?? idx]))
  const map = new Map<string, AppCenterCard[]>()
  for (const card of items) {
    const gid = card.display.groupId || 'uncategorized'
    let list = map.get(gid)
    if (!list) {
      list = []
      map.set(gid, list)
    }
    list.push(card)
  }
  const sections: { id: string; title: string; subtitle: string; order: number; items: AppCenterCard[] }[] = []
  for (const [gid, cardList] of map.entries()) {
    if (!cardList.length) continue
    const meta = groupMeta[gid]
    const label = groups.value.find(g => g.id === gid)?.label ?? gid
    const order = groupOrder.get(gid) ?? 999
    sections.push({
      id: gid,
      title: meta?.title ?? label,
      subtitle: meta?.subtitle ?? gid.toUpperCase(),
      order,
      items: cardList,
    })
  }
  sections.sort((a, b) => a.order - b.order)
  return sections
})

let listScroll = 0
function back() { void router.replace(returnLocation.value) }

async function perform(card: AppCenterCard, actionKind: string, originView: NoticeOriginView = 'directory') {
  const reportNotice = (text: string) => {
    if (originView === 'runtime') setRuntimeNotice(card.appId, text)
    else setDirectoryNotice(text)
  }
  if (actionKind === 'detail') {
    await router.push({ query: { ...route.query, card: card.cardKey } }); return
  }
  if (actionKind === 'refresh') { await store.refresh(true); return }
  const normalizedKind = actionKind === 'force_upgrade' ? 'upgrade' : actionKind === 'delete' ? 'remove' : actionKind
  const action = card.actions.find(item => item.kind === normalizedKind)
  if (!action) return

  if (normalizedKind === 'open') {
    let targetCard = card
    if (store.state.stale) {
      await store.refresh(true)
      const freshCard = store.state.value?.items.find(item => item.cardKey === card.cardKey)
      if (!freshCard) { reportNotice(reasonLabel('APPCENTER_OPEN_UNAVAILABLE')); return }
      targetCard = freshCard
    }
    const intent = openIntentV2(targetCard, store.state.stale)
    if (intent === 'unavailable') {
      const openAction = targetCard.actions.find(item => item.kind === 'open')
      reportNotice(reasonLabel(openAction?.reasonCode ?? targetCard.stateReason ?? 'APPCENTER_OPEN_UNAVAILABLE'))
      return
    }
    if (targetCard.openBinding) {
      store.pinOpen(targetCard.openBinding.installationId, targetCard.openBinding.bindingRevision)
    }
    const failed = await router.push(dashboardLocation(targetCard.appId))
    if (failed && targetCard.openBinding) store.takeOpenBinding(targetCard.openBinding.installationId)
    return
  }

  if (!store.canExecute(card.cardKey, normalizedKind, card.revision)) {
    if (store.state.stale) {
      await store.refresh(true)
      const freshCard = store.state.value?.items.find(item => item.cardKey === card.cardKey)
      if (!freshCard) { reportNotice(reasonLabel('APPCENTER_OPEN_UNAVAILABLE')); return }
      card = freshCard
      const freshAction = card.actions.find(item => item.kind === normalizedKind)
      if (!freshAction || !store.canExecute(card.cardKey, normalizedKind, card.revision)) {
        reportNotice(reasonLabel(freshAction?.reasonCode ?? 'STALE_REVISION'))
        return
      }
    } else {
      if (action.reasonCode) reportNotice(reasonLabel(action.reasonCode))
      return
    }
  }

  if (['install', 'upgrade', 'start', 'stop', 'restart', 'remove'].includes(normalizedKind)) {
    const impacts: Record<string, string> = {
      install: action.variant === 'adopt'
        ? '将接管现有部署并登记为受管安装。'
        : action.variant === 'retry'
          ? '将重试安装此版本的应用管理服务。'
          : '将安装此版本的应用管理服务。',
      upgrade: '将使用 Market 发布的候选版本更新此应用管理服务，保留已有安装标识与持久化数据。',
      start: '将启动应用管理服务。',
      stop: '将停止应用管理服务，相关业务可能暂时无法访问。此操作与关闭页面独立，不会批量停止工作实例；活动任务和依赖保护由服务端检查。',
      restart: '将重启应用管理服务，相关业务可能暂时中断。',
      remove: '将移除此应用安装。项目资料、历史任务和产物保留，模型清理独立进行。请先保存当前工作；活动任务和依赖保护由服务端检查。',
      force_upgrade: '',
    }
    const kind = actionKind === 'force_upgrade' ? 'force_upgrade' : normalizedKind
    if (kind === 'force_upgrade' && !forceUpgradeTarget(card, store.state.stale)) return
    if (confirmation.value || submitting.value) return
    let databaseAccess = false
    let databaseNotice = ''
    if (normalizedKind === 'install' || normalizedKind === 'upgrade') {
      const scope = JSON.stringify(store.state.value?.scope)
      submitting.value = true
      try {
        const access = (await readAccess()).find(row => row.appId === card.appId)
        if (scope !== JSON.stringify(store.state.value?.scope)) return
        if (access?.requested && !access.granted) {
          if (access.version !== card.candidateVersion) throw new Error('版本已变化')
          databaseAccess = true
          databaseNotice = `必需权限 · 读写本应用的数据库空间，用于${access.purpose}。取消后将终止本次操作。`
        }
      } catch {
        setDirectoryNotice('无法核对应用权限，请刷新后重试')
        return
      } finally {
        submitting.value = false
      }
    }
    confirmation.value = {
      databaseAccess,
      card: structuredClone(card),
      kind,
      title: kind === 'force_upgrade' ? actionLabels.force_upgrade : actionButtonLabel(action, Boolean(upgradeBlocked(card, store.state.stale))),
      scope: JSON.stringify(store.state.value?.scope),
      impact: databaseNotice || impacts[kind] || '',
      originView,
      originAppId: card.appId,
      purgeDataAvailable: normalizedKind === 'remove' ? Boolean(action.options?.purgeDataAvailable) : false,
    }
    return
  }

  reportNotice('此操作暂不可用，请稍后重试。')
}

const directoryVisible = computed(() => !selectedKey.value && !businessRoute.value && !legacy.value.target && !legacy.value.comfyui && !legacy.value.error)
watch(directoryVisible, async (visible, previous) => {
  if (!visible && previous) listScroll = window.scrollY
  await nextTick()
  window.scrollTo({ top: visible ? listScroll : 0 })
})
watch(() => JSON.stringify([host.identity.user_id, host.identity.organization_id, host.identity.station_id]), () => {
  query.value = ''; group.value = 'all'; clearDirectoryNotice(); clearRuntimeNotice(); menuKey.value = ''; confirmation.value = null; listScroll = 0
  pendingStartOpenAppId.value = ''; startingStoppedApp.value = false
})
watch(() => JSON.stringify(store.state.value?.scope), () => { confirmation.value = null; menuKey.value = '' })
watch([filter, group, query, selectedKey, businessRoute], () => { menuKey.value = '' })
watch(selectedKey, key => store.setDetail(key), { immediate: true })
watch(() => !businessRoute.value && !legacy.value.target && !legacy.value.comfyui && !legacy.value.error, active => store.setProgressVisible(active), { immediate: true })
onBeforeUnmount(() => { store.setDetail(''); store.setVisible('directory', false) })
</script>

<template>
  <DatabasePermissions v-if="permissionsOpen" @back="permissionsOpen = false" />
  <main v-show="!permissionsOpen && !businessRoute && !legacy.target && !legacy.comfyui && !legacy.error" class="main appcenter-page"><div class="workspace">
    <header class="heading"><div class="heading-left"><h1>{{ filter === 'installed' ? '我的应用' : '所有应用' }}</h1><p>管理 Station 应用、安装与运行状态。</p></div><div class="heading-actions"><button class="btn ghost" @click="permissionsOpen = true">应用权限</button><span v-if="syncSummary" class="sync-meta" :class="{ stale: store.state.stale }" role="status">{{ syncSummary }}</span><button class="btn" :disabled="manualRefreshing || host.sessionStatus === 'loading'" @click="refreshPage">{{ manualRefreshing ? '刷新中…' : '刷新' }}</button></div></header>
    <div v-if="!host.connected" class="panel appcenter-message" role="status">
      <p v-if="host.sessionStatus === 'loading'">正在恢复登录状态…</p>
      <template v-else-if="host.sessionStatus === 'error'"><p>暂时无法连接 Station，请重试。</p><button class="btn" @click="host.init()">重试连接</button></template>
      <template v-else><p>请登录以查看应用。</p><button class="btn primary" @click="host.loginOpen = true">登录 Station</button></template>
    </div>
    <template v-else>
      <p v-if="store.state.error" class="panel appcenter-message" role="alert">{{ reasonLabel(store.state.error) }}<span v-if="store.state.value"> 当前保留上次读取的信息，操作已暂停。</span></p>
      <div v-if="directoryMessage" class="panel appcenter-message appcenter-message-dismissible" role="status">
        <span>{{ directoryMessage }}</span>
        <button type="button" class="btn appcenter-message-close" aria-label="关闭提示" @click="clearDirectoryNotice">关闭</button>
      </div>
      <template v-if="selectedKey">
        <AppInstallDetail v-if="selected" :card="selected" :stale="store.state.stale" @refresh-operation="store.refresh(true)" :group-label="groups.find(item => item.id === selected?.display.groupId)?.label ?? '未分类'" @back="back" @action="perform" />
        <div v-else class="panel appcenter-message"><p>此应用已不在当前列表中，请返回后刷新。</p><button class="btn" @click="back">返回应用中心</button></div>
      </template>
      <section v-else class="catalog-section">
        <div class="appcenter-toolbar">
          <div class="filters-bar"><button class="chip" :class="{ active: group === 'all' }" :aria-pressed="group === 'all'" @click="group = 'all'">全部</button><button v-for="item in groups" :key="item.id" class="chip" :class="{ active: group === item.id }" :aria-pressed="group === item.id" @click="group = item.id">{{ item.label }}</button><span class="result-count">{{ store.state.value ? `${result.items.length} 个应用` : '等待读取' }}</span></div>
          <label class="search-box"><input v-model="query" type="search" aria-label="搜索应用、模型或能力" placeholder="搜索应用、模型或能力" @keydown.enter="e => { if (e.isComposing || (e as KeyboardEvent).keyCode === 229) e.preventDefault() }" /></label>
        </div>
        <div v-if="store.state.status === 'loading' || store.state.status === 'idle'" class="appcenter-loading-wrap">
          <p class="panel appcenter-message" role="status">正在读取应用信息…</p>
          <div class="vf-skeleton-grid" aria-hidden="true">
            <div v-for="idx in 6" :key="idx" class="vf-skeleton-card">
              <div style="display:flex;gap:13px;align-items:center"><div class="vf-shimmer-block"></div><div style="flex:1;display:grid;gap:8px"><div class="vf-shimmer-line medium"></div><div class="vf-shimmer-line short"></div></div></div>
              <div class="vf-shimmer-line"></div>
              <div class="vf-shimmer-line medium"></div>
              <div style="margin-top:auto;display:flex;justify-content:space-between;align-items:center"><div class="vf-shimmer-line short" style="width:32%"></div><div class="vf-shimmer-line short" style="width:24%;height:28px"></div></div>
            </div>
          </div>
        </div>
        <p v-else-if="store.state.status === 'empty'" class="panel appcenter-message">当前没有可见应用。</p>
        <p v-else-if="store.state.value && !result.items.length" class="panel appcenter-message">没有符合筛选条件的应用。</p>
        <div v-else class="catalog-groups">
          <section v-for="sec in visibleSections" :key="sec.id" class="group-section">
            <div class="section-title">
              <h2>{{ sec.title }}</h2>
              <small>{{ sec.subtitle }} · {{ sec.items.length }}</small>
              <span class="line" aria-hidden="true"></span>
            </div>
            <div class="appcenter-grid">
              <AppCard v-for="card in sec.items" :key="card.cardKey" :card="card" :stale="store.state.stale" :menu-open="menuKey === card.cardKey" @menu="menuKey = $event" @action="perform" />
            </div>
          </section>
        </div>
      </section>
    </template>
  </div></main>
  <main v-if="stoppedInterstitialVisible && runtimeCard" class="main appcenter-page"><div class="workspace">
    <p v-if="activeRuntimeMessage" class="panel appcenter-message" role="alert">{{ activeRuntimeMessage }}</p>
    <StoppedAppInterstitial
      :app-name="runtimeCard.display.name"
      :can-manage="Boolean(runtimeCard.actions.find(item => item.kind === 'start' && item.enabled))"
      :starting="startingStoppedApp || runtimeCard.state === 'processing'"
      @start="startAndOpenStoppedApp"
      @back="back"
    />
  </div></main>
  <AppDashboardWorkspace :active="dashboardActive" :installation-id="installationId" :titles="titles"
    :authorization-epoch="store.state.value?.scope.authorizationEpoch ?? ''"
    :open-dashboard="openDashboard" :authorize-dashboard="authorizeDashboard" :return-location="returnLocation">
    <template #notice>
      <p v-if="activeRuntimeMessage" class="panel appcenter-message" role="alert">{{ activeRuntimeMessage }}</p>
      <AppRuntimeNotice :card="runtimeCard" @start="kind => runtimeCard && perform(runtimeCard, kind, 'runtime')" />
    </template>
  </AppDashboardWorkspace>
  <LegacyWorkspace :target="legacy.target" :route-error="legacy.error" :return-location="returnLocation">
    <template #notice><AppRuntimeNotice :card="runtimeCard" @start="kind => runtimeCard && perform(runtimeCard, kind, 'runtime')" /></template>
  </LegacyWorkspace>
  <ComfyUIBookmarkWorkspace :target="legacy.comfyui" :return-location="returnLocation" />
  <AppForceUpgradeConfirm :permission="confirmation?.databaseAccess ? confirmation.impact : undefined" v-if="confirmation?.kind === 'force_upgrade' && confirmationForceTarget" :name="confirmation.card.display.name" :current-version="confirmationForceTarget.currentVersion" :target-version="confirmationForceTarget.targetVersion" :busy="submitting" @confirm="confirmCommand()" @cancel="confirmation = null" />
  <AppCommandConfirm v-else-if="confirmation" :title="confirmation.title" :name="confirmation.card.display.name" :version="confirmation.kind === 'install' ? confirmation.card.candidateVersion ?? '版本待确认' : confirmation.kind === 'upgrade' ? `${confirmation.card.installedVersion ?? '版本待确认'} → ${confirmation.card.candidateVersion ?? '版本待确认'}` : versionLabel(confirmation.card)" :installation-id="confirmation.card.openBinding?.installationId ?? null" :helm="null" :database-access="confirmation.databaseAccess" :impact="confirmation.impact" :purge-data-available="confirmation.purgeDataAvailable" :busy="submitting" @confirm="confirmCommand" @cancel="confirmation = null" />
</template>

<style scoped>
.group-section { margin-bottom: 28px; }
.section-title { display: flex; align-items: center; gap: 10px; margin: 22px 0 14px; }
.section-title h2 { font-size: 15px; font-weight: 650; letter-spacing: -0.2px; color: var(--ink); margin: 0; }
.section-title small { color: var(--muted-2); font-size: 11px; }
.section-title .line { height: 1px; background: var(--line); flex: 1; margin-left: 6px; }
.appcenter-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 18px; }
.appcenter-message { padding: 20px; margin: 16px 0; color: var(--muted); }
.appcenter-message-dismissible { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.appcenter-message-close { flex: none; }
.appcenter-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; margin-bottom: 12px; }
.appcenter-toolbar .filters-bar { flex: 1 1 auto; margin-bottom: 0; }
.appcenter-toolbar .search-box { flex: 0 1 260px; max-width: 100%; margin: 0 0 0 auto; }
.appcenter-toolbar .result-count { white-space: nowrap; }
.heading-actions { display: flex; align-items: center; gap: 12px; }
.sync-meta { font-size: 12px; color: var(--muted); }
.sync-meta.stale { color: var(--amber); font-weight: 550; }
.search-box input { min-width: 160px; }
.appcenter-icon-button { padding: 0; border: 0; background: none; cursor: pointer; }
@media (max-width: 640px) { .appcenter-grid { grid-template-columns: 1fr; } }
</style>
