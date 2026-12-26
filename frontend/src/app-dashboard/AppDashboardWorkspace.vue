<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import type { RouteLocationNormalized, RouteLocationRaw } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import AppDashboardHost from './AppDashboardHost.vue'
import AppInstanceHost from './AppInstanceHost.vue'
import DashboardLoadingSkeleton from './DashboardLoadingSkeleton.vue'
import { createDashboardWebClient } from './web-client'
import { dashboardCacheKey, validateLaunch } from './launch'
import { inspectNavigationOrReopen } from './navigation-guard'
import { createSessionRecovery } from './session-recovery'
import type { OpenedDashboard } from './web-client'
import { createOnceReleaseSession, DashboardSessions, HOT_SWITCH_SKELETON_DELAY_MS } from './sessions'
import { appIdPattern, browserDashboardPath, dashboardAppId, dashboardLocation, dashboardOwnsBreadcrumb, dashboardSdkRoute, dashboardSubrouteBreadcrumb, installationPattern, instanceWorkspaceLocation } from './routes'
import type { SDKAdapters } from './types'
import { openMediaPreview, closeMediaPreview } from '../platform/media-preview'
import { createNavigationTransport } from '../navigation/transport'
import { decodeNavigation, selectedNavigationChild } from '../navigation/controller'
import { navigationRouteNode } from './navigation-routes'
import { useNavigationStore } from '../platform/navigationStore'
import { appCenterReturnLocation, appCenterTargetLocation, appTargetLocation, decodeAppTarget } from '../navigation/app-target'
import { nativeTaskLocation, nativeTaskTarget } from '../navigation/native-task-target'
import { createAppCenterTransport } from '../app-center/transport'
import { decodeView } from '../app-center/controller'
import { createFileAccess, pickCreationImages, pickCreationReference } from './files'
import { callDashboardCreation, callTool, listWebMCPTools, uuidv7 } from '../platform/mcp'
import { projectCreation } from '../platform/project-creation'

const props = defineProps<{
  returnLocation?: RouteLocationRaw;
  active: boolean; installationId: string; titles: Record<string, string>;
  authorizationEpoch?: string;
  openDashboard?: (installationId: string, signal?: AbortSignal) => Promise<OpenedDashboard>;
  authorizeDashboard?: (installationId: string, signal: AbortSignal) => Promise<string | void>;
}>()
const route = useRoute(), router = useRouter(), identity = useHostStore()
const navigation = useNavigationStore()
const currentAppId = computed(() => dashboardAppId(props.installationId, selection.value ? {
  appId: selection.value.context.appId, installationId: selection.value.launch.installationId,
} : undefined))
const currentAppPath = computed(() => { try { return browserDashboardPath(route, currentAppId.value) } catch { return '/' } })
const navigationEntry = computed(() =>
  navigation.entries.find(entry => entry.installationId === props.installationId || entry.appId === props.installationId),
)
const navigationChild = computed(() =>
  selectedNavigationChild(navigationEntry.value ? navigationRouteNode(navigationEntry.value).children : undefined, currentAppPath.value),
)
const client = ['http:', 'https:'].includes(location.protocol) ? createDashboardWebClient(location.origin) : undefined
const sessions = client ? new DashboardSessions({ ...client, open: (id, signal) => props.openDashboard ? props.openDashboard(id, signal) : client.open(id, signal) }) : undefined
const host = ref<InstanceType<typeof AppDashboardHost>>()
const instanceHost = ref<InstanceType<typeof AppInstanceHost>>()
const workspaceId = computed(() => route.name === 'app-instance' && typeof route.params.workspaceSessionId === 'string' ? route.params.workspaceSessionId : '')
type Selection = OpenedDashboard & {
  authorizationEpoch: string
  adapters: SDKAdapters
  route: string
  adopted: boolean
  releaseSession(): Promise<void>
  subscribeExpiry(listener: (expiresAt: string) => void): () => void
}
const selection = shallowRef<Selection | null>(null)
let previousSelection: Selection | null = null
const state = ref<'idle' | 'resolving' | 'resolved' | 'ready' | 'error'>('idle')
const skeletonVisible = ref(false)
let skeletonTimer: ReturnType<typeof setTimeout> | undefined
function clearSkeletonTimer() {
  if (skeletonTimer !== undefined) {
    clearTimeout(skeletonTimer)
    skeletonTimer = undefined
  }
}
function releaseUnadoptedSelection(candidate: Selection | null) {
  if (!candidate || candidate.adopted) return
  if (candidate.launch.dashboardSessionId === previousSelection?.launch.dashboardSessionId) return
  void candidate.releaseSession()
}
function isHotCachedTarget(targetId: string): boolean {
  if (!sessions || !targetId) return false
  const cached = sessions.peek(targetId)
  if (!cached || !host.value) return false
  try {
    const launch = validateLaunch(cached.launch, cached.policy)
    const key = dashboardCacheKey(launch, cached.context, cached.context.contextRevision)
    return host.value.hasCachedKey(key)
  } catch {
    return false
  }
}
const error = ref(''), retry = ref(0)
let revision = 0, scope = '', pending: AbortController | undefined
const actorScope = computed(() => !identity.connected ? '' : JSON.stringify([identity.identity.user_id,
  identity.identity.organization_id, identity.identity.station_id,
  identity.identity.session_id, identity.identity.policy_version, identity.identity.revocation_version,
  props.authorizationEpoch ?? '',
  [...(identity.identity.roles ?? [])].sort(), [...(identity.identity.scopes ?? [])].sort()]))
const visible = computed(() => props.active && !workspaceId.value && ['resolved', 'ready'].includes(state.value))
const ownsBreadcrumb = computed(() => visible.value && (Boolean(selection.value?.launch.ownsBreadcrumb) || dashboardOwnsBreadcrumb(currentAppId.value, currentAppPath.value)))
const mediaCreator = computed(() => visible.value && currentAppPath.value.split('?')[0] === '/studio'
  && ['image-mcp', 'video-mcp', 'speech-mcp', 'music-mcp'].includes(currentAppId.value ?? ''))
const workspaceIdentity = shallowRef<{ sessionId: string; installationId: string; appId: string; name: string }>()
const currentWorkspace = computed(() => workspaceId.value && workspaceIdentity.value?.sessionId === workspaceId.value
  && workspaceIdentity.value.installationId === props.installationId ? workspaceIdentity.value : undefined)
const workspaceInstanceName = computed(() => currentWorkspace.value?.name ?? '')
const breadcrumbAppId = computed(() => currentAppId.value ?? dashboardAppId(props.installationId, currentWorkspace.value))
const breadcrumbLocation = computed(() => breadcrumbAppId.value ? dashboardLocation(breadcrumbAppId.value) : undefined)
const title = computed(() => breadcrumbAppId.value ? (props.titles[breadcrumbAppId.value] ?? breadcrumbAppId.value) : '应用控制台')
const subrouteBreadcrumb = computed(() =>
  !workspaceId.value && !navigationChild.value && !ownsBreadcrumb.value
    ? dashboardSubrouteBreadcrumb(breadcrumbAppId.value, currentAppPath.value)
    : [],
)
const showHostBreadcrumb = computed(() =>
  Boolean(workspaceId.value)
  || (!ownsBreadcrumb.value && (Boolean(navigationChild.value) || subrouteBreadcrumb.value.length > 0 || (visible.value && !navigationEntry.value))),
)
const rootBreadcrumbIsCurrent = computed(() =>
  !workspaceId.value && !navigationChild.value && subrouteBreadcrumb.value.length === 0,
)
function workspaceLoaded(info: { appId: string; instanceName: string }) {
  workspaceIdentity.value = { sessionId: workspaceId.value, installationId: props.installationId, appId: info.appId, name: info.instanceName }
}
const confirmDiscard = async () => window.confirm('控制台有未保存的修改，确定放弃并关闭吗？')
const messages: Record<string, string> = {
  UNAUTHENTICATED: '请先登录，再打开应用控制台。',
  DASHBOARD_DENIED: '当前账号无权打开此控制台，或安装授权已改变。',
  DASHBOARD_UNAVAILABLE: '应用控制台暂时不可用，请稍后重试。',
  DASHBOARD_UNSUPPORTED: '此应用控制台需要尚未提供的接入能力。',
  INVALID_DASHBOARD_BINDING: '应用控制台版本校验失败，请联系管理员核对安装。',
  DASHBOARD_SESSION_EXPIRED: '控制台会话已过期，请重新打开。',
  SESSION_REVOKED: '控制台会话已失效，请重新打开。',
  DESKTOP_DASHBOARD_UNAVAILABLE: '桌面客户端的应用控制台接入尚未完成。',
  INVALID_PATH: '控制台地址无效，请从应用中心重新打开。',
  APPCENTER_BINDING_CHANGED: '应用刚完成更新，请重新点击打开。',
  APPCENTER_OPEN_UNAVAILABLE: '此应用当前不可打开，请返回应用中心查看状态。',
  APP_STOPPED: '该应用当前处于已停止状态，请先启动后再访问。',
}
function showError(value: unknown) {
  clearSkeletonTimer()
  skeletonVisible.value = false
  const code = value instanceof Error ? value.message : String(value)
  error.value = messages[code] ?? '应用控制台加载失败，请检查连接后重试。'
  state.value = 'error'
}

async function reopenDashboardAfterExpiry() {
  selection.value = null; previousSelection = null
  await Promise.allSettled([host.value?.revoke(), sessions?.revoke()])
  retry.value++
}
async function failDashboardAfterSessionError(cause: unknown) {
  selection.value = null; previousSelection = null
  await Promise.allSettled([host.value?.revoke(), sessions?.revoke()])
  showError(cause)
}

// File objects never travel in dashboard JSON. Issue single-use tickets only
// for a browser drop inside the currently visible app's picker.
const drops = new Map<string, File>()
function captureDrop(event: DragEvent) {
  if (!mediaCreator.value) return
  event.preventDefault()
  if (!event.isTrusted) return
  const zone = event.composedPath().find((node): node is HTMLElement =>
    (node as HTMLElement).classList?.contains('vf-drop') === true)
  if (!zone || !event.dataTransfer) return
  const files = Array.from(event.dataTransfer.files)
  if (!files.length || files.length > 12) return
  drops.clear()
  const tickets = files.map(file => {
    const ticket = crypto.randomUUID()
    drops.set(ticket, file)
    return ticket
  })
  zone.dataset.dropTickets = tickets.join(',')
  setTimeout(() => {
    tickets.forEach(ticket => drops.delete(ticket))
    if (zone.dataset.dropTickets === tickets.join(',')) delete zone.dataset.dropTickets
  }, 1000)
}

function createDashboardBinding(opened: OpenedDashboard) {
  const mediaOwner = {}, mediaState = { revision: 0 }
  const expiryListeners = new Set<(expiresAt: string) => void>()
  const recovery = createSessionRecovery({
    initial: opened,
    async renew(staleSessionId, signal) {
      await sessions!.release(opened.launch.installationId, staleSessionId)
      return sessions!.select(opened.launch.installationId, signal ?? new AbortController().signal)
    },
    onRenewed(fresh) {
      for (const listener of [...expiryListeners]) {
        try { listener(fresh.launch.expiresAt) } catch { /* ignore listener error */ }
      }
    },
    onIncompatible: () => reopenDashboardAfterExpiry(),
    onFatalError: cause => failDashboardAfterSessionError(cause),
  })
  const now = () => Math.max(opened.policy.now?.() ?? -Infinity, Number.isFinite(client!.now()) ? client!.now() : -Infinity)
  async function inspectCapability(capability: string, signal: AbortSignal) {
    const current = await recovery.runOperation(sid => client!.inspect(sid, opened.launch.installationId, signal), signal)
    if (['userId', 'organizationId', 'stationId', 'appId', 'installationId', 'contextRevision'].some(key =>
      current.context[key as keyof typeof current.context] !== opened.context[key as keyof typeof opened.context])) throw new Error('CONTEXT_CHANGED')
    if (!current.launch.grantedCapabilities.includes(capability)) throw new Error('CAPABILITY_DENIED')
    return current.launch.dashboardSessionId
  }
  async function authorizeCapability(capability: string, signal: AbortSignal) {
    await inspectCapability(capability, signal)
  }
  const pickedImages = new Map<string, File>()
  const files = createFileAccess({ now, get expiresAt() { return recovery.expiresAt() }, authorize: authorizeCapability })
  const adapters: SDKAdapters = {
    now,
    refreshSession: signal => recovery.refresh(sid => client!.inspect(sid, opened.launch.installationId, signal), signal),
    closeMedia() { mediaState.revision++; closeMediaPreview(mediaOwner) },
    async previewMedia(input, signal, navigate) {
      const revision = ++mediaState.revision
      const current = await recovery.runOperation(sid => client!.inspect(sid, opened.launch.installationId, signal), signal)
      if (signal.aborted || revision !== mediaState.revision || current.context.contextRevision !== opened.context.contextRevision) throw new Error('CONTEXT_CHANGED')
      openMediaPreview(mediaOwner, input, () => { mediaState.revision++; void navigate?.(-1).catch(() => {}) }, navigate)
    },
    async navigate(input, signal) {
      const outcome = await inspectNavigationOrReopen(
        signal,
        () => `${location.href}\n${router.currentRoute.value.fullPath}`,
        () => client!.inspect(recovery.sessionId(), opened.launch.installationId, signal),
      )
      const destination = input.target === 'appcenter'
        ? appCenterReturnLocation(input.path, props.returnLocation ?? '/market')
        : dashboardLocation(opened.context.appId, input.path)
      if (outcome === 'reopen') {
        const before = router.currentRoute.value.fullPath
        selection.value = null; previousSelection = null
        await Promise.allSettled([host.value?.revoke(), sessions?.revoke()])
        await router.push(destination)
        if (router.currentRoute.value.fullPath === before) retry.value++
        return
      }
      await router.push(destination)
    },
    requestApp: (input, signal) => recovery.runRequest(sid => client!.request(sid, input, signal), signal),
    async callCapability(name, input, signal) {
      if (name === 'files.read') return files.read(input, signal)
      if(name==='project.creation'){
        if(new URLSearchParams(location.search).get('host')==='desktop') throw Error('WEB_REQUIRED')
        return projectCreation(input,opened.context,{
          authorize:()=>authorizeCapability(name,signal), list:listWebMCPTools, uuid:uuidv7,
          call:(tool,args,project)=>callTool(tool,args,project,signal),storage:localStorage,
          async lock<T>(key:string,run:()=>Promise<T>):Promise<T>{return navigator.locks.request(key,async()=>run())}
        })
      }
      if (name === 'image.creation' || name === 'video.creation' || name === 'speech.creation' || name === 'music.creation') {
        if (input && typeof input === 'object' && !Array.isArray(input) && input.action === 'drop') {
          const ticket = String(input.ticket)
          const file = drops.get(ticket)
          drops.delete(ticket)
          if (!file || !mediaCreator.value || name === 'music.creation') throw new Error('INVALID_DROP')
          const authorize = () => authorizeCapability(name, signal)
          if (name === 'speech.creation') {
            return callDashboardCreation(name, { action: 'pick' }, opened.context, signal, authorize, async () => file, pickedImages)
          }
          const result = await callDashboardCreation(name, { action: 'pick', multiple: true }, opened.context,
            signal, authorize, async () => file, pickedImages, async () => [file])
          if (!Array.isArray(result) || result.length !== 1) throw new Error('INVALID_DROP')
          return result[0]
        }
        return callDashboardCreation(name, input, opened.context, signal,
          () => authorizeCapability(name, signal), () => pickCreationReference(signal, name === 'speech.creation'), pickedImages,
          () => pickCreationImages(signal),
          (intent, bytes) => client!.writeReference(() => inspectCapability(name, signal), intent, bytes, signal),
          async (project, task, fixed, sha, index, speech) => client!.referencePreview(await inspectCapability(name, signal),
            project, task, fixed, sha, signal, index, speech))
      }
      if (name === 'workspace.local' && new URLSearchParams(location.search).get('host') !== 'desktop') throw new Error('DESKTOP_REQUIRED')
      if (name !== 'navigation.openApp') return recovery.runOperation(sid => client!.capability(sid, name, input, signal), signal)
      const target = decodeAppTarget(input)
      const current = await recovery.runOperation(sid => client!.inspect(sid, opened.launch.installationId, signal), signal)
      if (!current.launch.grantedCapabilities.includes(name)) throw new Error('CAPABILITY_DENIED')
      let destination: RouteLocationRaw
      if (nativeTaskTarget(target)) {
        const transport = createAppCenterTransport(), raw = await transport.read(signal)
        const clock = transport.clock?.(raw)
        if (!clock) throw new Error('APPCENTER_VIEW_EXPIRED')
        const view = decodeView(raw, current.context, clock())
        destination = nativeTaskLocation(target, view, clock(), current.context.contextRevision)
      } else {
        const navigation = decodeNavigation(await createNavigationTransport().read(signal), current.context)
        if (navigation.projection.scope.authorizationEpoch !== current.context.contextRevision) throw new Error('CONTEXT_CHANGED')
        if (navigation.mode === 'preinstalled' && navigation.projection.entries.some(entry => entry.appId === target.appId)) {
          destination = appTargetLocation(target, navigation)
        } else {
          const transport = createAppCenterTransport(), raw = await transport.read(signal)
          const clock = transport.clock?.(raw)
          if (!clock) throw new Error('APPCENTER_VIEW_EXPIRED')
          const view = decodeView(raw, current.context, clock())
          destination = appCenterTargetLocation(target, view, clock(), current.context.contextRevision)
        }
      }
      if (signal.aborted) throw new Error('REQUEST_CANCELLED')
      const authorized = await recovery.runOperation(sid => client!.inspect(sid, opened.launch.installationId, signal), signal)
      if (authorized.context.contextRevision !== current.context.contextRevision || !authorized.launch.grantedCapabilities.includes(name)) throw new Error('CONTEXT_CHANGED')
      const failed = await router.push(destination)
      if (failed) throw new Error('NAVIGATION_CANCELLED')
      return null
    },
    selectFiles: files.select,
    releaseFiles: () => { drops.clear(); pickedImages.clear(); files.clear() },
    async openInstance(input, signal) {
      const launch = await recovery.runOperation(sid => client!.openInstance(sid, opened.launch.installationId, input, signal), signal)
      try {
        if (signal.aborted || opened.context.contextRevision !== selection.value?.context.contextRevision) throw new Error('REQUEST_CANCELLED')
        workspaceIdentity.value = { sessionId: launch.workspaceSessionId, installationId: launch.installationId,
          appId: launch.appId, name: launch.instanceName || launch.instanceId }
        const failed = await router.push(instanceWorkspaceLocation(launch.installationId, launch.workspaceSessionId))
        if (failed) throw new Error('NAVIGATION_CANCELLED')
      } catch (cause) {
        await client!.closeWorkspace(launch.workspaceSessionId, AbortSignal.timeout(5000)).catch(()=>undefined)
        throw cause
      }
    },
    hasUserActivation: () => navigator.userActivation?.isActive === true,
    reportListenerError: () => { console.warn('APP_DASHBOARD_LISTENER_FAILED') },
  }
  return {
    adapters,
    sessionId: recovery.sessionId,
    subscribeExpiry(listener: (expiresAt: string) => void) {
      expiryListeners.add(listener)
      return () => { expiryListeners.delete(listener) }
    },
  }
}

watch([() => props.active, () => props.installationId, () => route.fullPath, workspaceId, actorScope, retry], async () => {
  const current = ++revision
  pending?.abort()
  clearSkeletonTimer()
  if (scope !== actorScope.value) {
    scope = actorScope.value
    skeletonVisible.value = false
    selection.value = null; previousSelection = null
    await Promise.allSettled([host.value?.revoke(), sessions?.revoke()])
  } else if (selection.value && !selection.value.adopted && selection.value.launch.installationId !== props.installationId && selection.value.context.appId !== props.installationId) {
    const stale = selection.value
    selection.value = previousSelection
    releaseUnadoptedSelection(stale)
  }
  if (current !== revision) return
  if (!props.active) { skeletonVisible.value = false; state.value = 'idle'; return }
  if (!scope) { showError(new Error('UNAUTHENTICATED')); return }
  if (workspaceId.value) { skeletonVisible.value = false; state.value = 'idle'; error.value = ''; return }
  workspaceIdentity.value = undefined
  // Rechecking a route in the same authorized session must not hide its surface:
  // hiding clamps the outer scroll and makes the app save that zero as its return position.
  const sameSession = selection.value?.launch.installationId === props.installationId || selection.value?.context.appId === props.installationId
  const hotTarget = !sameSession && isHotCachedTarget(props.installationId)
  if (!sameSession || !['ready', 'resolved'].includes(state.value)) {
    state.value = 'resolving'
    if (hotTarget) {
      skeletonVisible.value = false
      skeletonTimer = setTimeout(() => {
        if (current === revision && (state.value === 'resolving' || state.value === 'resolved')) {
          skeletonVisible.value = true
        }
      }, HOT_SWITCH_SKELETON_DELAY_MS)
    } else {
      skeletonVisible.value = true
    }
  }
  error.value = ''
  const controller = new AbortController(); pending = controller
  try {
    if (!sessions) throw new Error('DESKTOP_DASHBOARD_UNAVAILABLE')
    if (!installationPattern.test(props.installationId) && !appIdPattern.test(props.installationId)) throw new Error('INVALID_PATH')
    const initialPath = browserDashboardPath(route, currentAppId.value)
    const resolvedId = (await props.authorizeDashboard?.(props.installationId, controller.signal)) || props.installationId
    if (current !== revision || controller.signal.aborted) return
    if (!installationPattern.test(resolvedId)) throw new Error('INVALID_PATH')
    const hadSessionBeforeSelect = Boolean(sessions.peek(resolvedId))
    let opened: OpenedDashboard
    try {
      opened = await sessions.select(resolvedId, controller.signal)
    } catch (cause) {
      if (current !== revision || controller.signal.aborted) return
      if (!(cause instanceof Error) || cause.message !== 'DASHBOARD_SESSION_EXPIRED') throw cause
      selection.value = null; previousSelection = null
      skeletonVisible.value = true
      await Promise.allSettled([host.value?.revoke(), sessions?.revoke()])
      if (current !== revision || controller.signal.aborted) return
      opened = await sessions.select(resolvedId, controller.signal)
    }
    const binding = createDashboardBinding(opened)
    const onceReleaseSession = createOnceReleaseSession(() =>
      sessions.release(opened.launch.installationId, binding.sessionId()),
    )
    if (current !== revision || controller.signal.aborted) {
      if (!hadSessionBeforeSelect) await onceReleaseSession()
      return
    }
    const appRoute = dashboardSdkRoute(opened.context.appId, browserDashboardPath(route, opened.context.appId) || initialPath)
    releaseUnadoptedSelection(selection.value)
    selection.value = { ...opened, authorizationEpoch: opened.context.contextRevision, route: appRoute,
      adopted: hadSessionBeforeSelect && isHotCachedTarget(resolvedId),
      adapters: binding.adapters, releaseSession: onceReleaseSession, subscribeExpiry: binding.subscribeExpiry }
    state.value = 'resolved'
    if (route.name === 'app-dashboard-legacy' || route.query.path !== undefined) {
      void router.replace(dashboardLocation(opened.context.appId, appRoute))
    }
  } catch (cause) {
    if (current !== revision || controller.signal.aborted) return
    if (cause instanceof Error && ['DASHBOARD_DENIED', 'DASHBOARD_SESSION_EXPIRED', 'SESSION_EXPIRED', 'UNAUTHENTICATED'].includes(cause.message)) {
      selection.value = null; previousSelection = null
      await Promise.allSettled([host.value?.revoke(), sessions?.revoke()])
      if (current !== revision) return
    }
    showError(cause)
  }
}, { immediate: true })

async function cancelled() {
  clearSkeletonTimer()
  skeletonVisible.value = false
  const unused = selection.value
  selection.value = previousSelection
  if (unused && unused.launch.dashboardSessionId !== previousSelection?.launch.dashboardSessionId) await unused.releaseSession()
  await router.replace(previousSelection ? dashboardLocation(previousSelection.context.appId, previousSelection.route) : props.returnLocation ?? '/market')
}
function ready() {
  clearSkeletonTimer()
  skeletonVisible.value = false
  if (selection.value) selection.value.adopted = true
  previousSelection = selection.value
  state.value = 'ready'
}
function dashboardError(code: string) { if (!workspaceId.value) showError(code) }
async function prepareNavigation(to: RouteLocationNormalized) {
  const staysInAppCenter = to.path === '/market' || to.name === 'app-dashboard' || to.name === 'app-dashboard-legacy' || to.name === 'app-instance'
  if (!staysInAppCenter && !await (host.value?.prepareLeave() ?? true)) return false
  if (workspaceId.value && to.params.workspaceSessionId !== workspaceId.value) return await instanceHost.value?.prepareClose() ?? true
  return true
}
onBeforeRouteLeave(prepareNavigation)
onBeforeRouteUpdate(prepareNavigation)
onBeforeUnmount(() => { clearSkeletonTimer(); revision++; pending?.abort(); void sessions?.revoke() })
</script>

<template>
  <main v-show="active" @drop.capture="captureDrop" class="main embed-active" :class="{ 'workspace-active': Boolean(workspaceId), 'media-creator': mediaCreator }">
    <div class="workspace">
      <slot name="notice" />
      <div v-if="showHostBreadcrumb" class="dashboard-context"><nav class="dashboard-breadcrumb" aria-label="面包屑">
        <a v-if="breadcrumbLocation && !rootBreadcrumbIsCurrent" :href="router.resolve(breadcrumbLocation).href" @click.prevent="router.push(breadcrumbLocation)">{{ title }}</a>
        <span v-else class="breadcrumb-current" :aria-current="rootBreadcrumbIsCurrent ? 'page' : undefined">{{ title }}</span>
        <template v-if="!workspaceId && navigationChild"><span aria-hidden="true" class="breadcrumb-sep"> / </span><span class="breadcrumb-current" aria-current="page">{{ navigationChild.title }}</span></template>
        <template v-else-if="!workspaceId && subrouteBreadcrumb.length > 0">
          <template v-for="(item, idx) in subrouteBreadcrumb" :key="idx">
            <span aria-hidden="true" class="breadcrumb-sep"> / </span>
            <a v-if="item.location" :href="router.resolve(item.location).href" @click.prevent="router.push(item.location)">{{ item.label }}</a>
            <span v-else class="breadcrumb-current" aria-current="page">{{ item.label }}</span>
          </template>
        </template>
        <template v-if="workspaceId && workspaceInstanceName">
          <span aria-hidden="true" class="breadcrumb-sep"> / </span>
          <span class="breadcrumb-current">{{ workspaceInstanceName }}</span>
        </template>
      </nav></div>
      <DashboardLoadingSkeleton
        v-if="!workspaceId && skeletonVisible && (state === 'resolving' || state === 'resolved')"
        :title="navigationChild?.title ?? title"
      />
      <div v-if="state === 'error'" class="dashboard-error" role="alert"><p>{{ error }}</p><button class="btn" @click="retry++">重试</button></div>
      <AppDashboardHost ref="host" v-show="visible && !skeletonVisible" :selection="selection" :visible="visible"
        :hide-loading-skeleton="true" :title="navigationChild?.title ?? title"
        :confirm-discard="confirmDiscard"
        @ready="ready" @error="dashboardError" @cancelled="cancelled" @retry="retry++" />
      <AppInstanceHost v-if="workspaceId && actorScope" :key="actorScope + workspaceId" ref="instanceHost"
        :workspace-session-id="workspaceId" :installation-id="installationId"
        @loaded="workspaceLoaded" />
    </div>
  </main>
</template>

<style scoped>
.dashboard-context{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:6px}.dashboard-context .dashboard-breadcrumb{margin:0}
.main.embed-active.workspace-active {
  padding: 16px 24px 16px 24px;
}
@media (min-width: 921px) {
  .main.embed-active.media-creator {
    /* The dashboard lays out its own header inside the remaining height. */
    --creator-top: 24px;
    --creator-bottom: 12px;
    --vf-creator-height: calc(100dvh - var(--creator-top) - var(--creator-bottom));
    padding-block: var(--creator-top) var(--creator-bottom);
  }
}
.dashboard-breadcrumb {
  display: flex;
  flex-wrap: wrap;
  min-width: 0;
  overflow-wrap: anywhere;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: var(--muted);
  margin-bottom: 6px;
}
.workspace-active .dashboard-breadcrumb {
  margin-bottom: 10px;
}
.dashboard-breadcrumb a {
  color: var(--muted);
  text-decoration: none;
  transition: color 0.15s ease;
}
.dashboard-breadcrumb a:hover {
  color: var(--ink);
}
.dashboard-breadcrumb .breadcrumb-sep {
  color: var(--muted-2);
  font-size: 12px;
}
.dashboard-breadcrumb .breadcrumb-current {
  color: var(--ink);
  font-weight: 500;
}
.heading {
  margin-bottom: 12px;
}
.heading-left h1 {
  font-size: 26px;
  font-weight: 650;
  letter-spacing: -0.4px;
  line-height: 1.25;
  color: var(--ink);
  margin: 0;
}
.heading-left p {
  margin: 4px 0 0 0;
  font-size: 13px;
  color: var(--muted);
}
.dashboard-error { padding: 20px; border: 1px solid var(--line); border-radius: 12px; background: var(--card); }
@media(max-width:700px) {
  .main.embed-active:not(.workspace-active) { padding:24px 18px 36px; }
}
</style>
