<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { RouteLocationRaw } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import { useAppCenterStore } from './store'
import { createLegacyClient, legacyAdapterCardCount, legacyAppLocation, legacyCardRevision, legacyTarget, selectLegacyCard, srPath } from './legacy'
import type { LegacyOpened, LegacyTarget } from './legacy'
import type { AppCenterCard } from './schema.generated'
import { reasonLabel } from './labels'
import { videoPage, videoTasksLocation } from './legacy-video-navigation'
import LegacyMediaHost from './LegacyMediaHost.vue'
import LegacyBlenderHost from './LegacyBlenderHost.vue'

const props = defineProps<{ returnLocation?: RouteLocationRaw; target: LegacyTarget | null; routeError: string }>()
const router = useRouter(), host = useHostStore(), store = useAppCenterStore(), client = createLegacyClient()
const selection = shallowRef<{ card: AppCenterCard; opened: LegacyOpened; route: string; scope: string; identity: string } | null>(null)
const error = ref(''), loading = ref(false), retry = ref(0)
const taskLabel = ref<{ route: string; label: string } | null>(null)
const video = computed(() => props.target?.adapterId === 'video-iframe-v1' ? videoPage(props.target.route) : null)
const videoSection = computed(() => ({ tasks: '任务', models: '模型', mcp: 'MCP', create: '新建视频', higgsfield: 'Higgsfield 任务' })[video.value?.section as 'tasks' | 'models' | 'mcp' | 'create' | 'higgsfield'] || '任务')
const image = computed(() => {
  if (props.target?.adapterId !== 'image-iframe-v1') return null
  const path = new URL(props.target.route, 'https://studio.invalid').searchParams.get('image') ?? ''
  if (srPath.test(path)) {
    const srTask = /^\/sr\/tasks\/([a-zA-Z0-9_-]+)$/.exec(path)
    return { path, isSr: true, isNew: path === '/sr/new', taskId: srTask?.[1] ?? '', section: 'tasks' }
  }
  const task = /^\/dashboard\/tasks\/([a-zA-Z0-9_-]+)(?:#(?:tasks|models|mcp))?$/.exec(path)
  return { path, isSr: false, isNew: false, taskId: task?.[1] ?? '', section: task ? 'tasks' : path.split('#')[1] || 'tasks' }
})
const imageSection = computed(() => ({ tasks: '任务', models: '模型', mcp: 'MCP' })[image.value?.section as 'tasks' | 'models' | 'mcp'] || '任务')
const imageTasksRoute = computed(() => {
  const cardKey = props.target?.cardKey
  return '/market?image=' + encodeURIComponent('/dashboard#tasks') + (cardKey ? '&legacyCard=' + encodeURIComponent(cardKey) : '')
})
const imageSrRoute = computed(() => {
  const cardKey = props.target?.cardKey
  return '/market?image=' + encodeURIComponent('/sr') + (cardKey ? '&legacyCard=' + encodeURIComponent(cardKey) : '')
})
const currentTaskLabel = computed(() => error.value ? '任务不可用' : taskLabel.value && taskLabel.value.route === props.target?.route ? taskLabel.value.label : '加载中')
const videoTasksRoute = computed(() => {
  const cardKey = props.target?.cardKey
  return cardKey ? videoTasksLocation(cardKey) : '/apps/video-mcp/'
})
function setTaskLabel(value: { route: string; label: string }) { if (value.route === props.target?.route) taskLabel.value = value }
let generation = 0, pending: AbortController | undefined
const identity = computed(() => JSON.stringify([host.connected, host.identity.user_id, host.identity.organization_id, host.identity.station_id,
  host.identity.session_id, host.identity.policy_version, host.identity.revocation_version, host.identity.roles, host.identity.scopes]))
const active = computed(() => !!props.target || !!props.routeError)
function clearSelection() { taskLabel.value = null; if (selection.value) void client.close(selection.value.opened); selection.value = null }
function fail(errorValue: unknown) { error.value = errorValue instanceof Error ? errorValue.message : 'APPCENTER_OPEN_UNAVAILABLE'; clearSelection() }
async function authorize() {
  const selected = selection.value
  if (!selected) throw new Error('APPCENTER_OPEN_UNAVAILABLE')
  // Binding changes arrive as server hints, so forwarding no longer re-reads
  // the view whenever its validity window passes.
  if (!store.state.value || store.state.status === 'error') await store.ensureView()
  const current = store.state.value
  const selectedRev = legacyCardRevision(selected.card)
  const currentCard = current?.items.find(card => card.cardKey === selected.card.cardKey)
  if (selection.value !== selected || selected.identity !== identity.value || current && (JSON.stringify(current.scope) !== selected.scope
    || (currentCard ? legacyCardRevision(currentCard) : undefined) !== selectedRev)) {
    const changed = new Error('APPCENTER_BINDING_CHANGED')
    if (selection.value === selected) fail(changed)
    throw changed
  }
  // A hidden page or failed read must block forwarding without erasing the
  // still-bound workspace or claiming that its identity changed.
  if (!current || store.state.status === 'error' || document.hidden) throw new Error('APPCENTER_DEPENDENCY_UNAVAILABLE')
  if (!store.canExecute(selected.card.cardKey, 'open', selectedRev)) {
    const denied = new Error(current.items.find(card => card.cardKey === selected.card.cardKey)?.actions.find(action => action.kind === 'open')?.reasonCode ?? 'APPCENTER_OPEN_UNAVAILABLE')
    fail(denied); throw denied
  }
}
async function navigate(route: string) {
  if (route === '/market') { await router.push(props.returnLocation ?? route); return }
  const selected = selection.value
  if (!selected) {
    if (props.target?.adapterId === 'video-iframe-v1' && route === videoTasksRoute.value) await router.push(route)
    return
  }
  try {
    const next = legacyTarget(route)
    if (!next || next.adapterId !== selected.opened.adapterId) throw new Error('INVALID_LEGACY_ROUTE')
    await authorize()
    store.pinOpen(selected.card.cardKey, legacyCardRevision(selected.card))
    const sameAdapterCount = legacyAdapterCardCount(store.state.value?.items ?? [], selected.opened.adapterId, selected.card.appId)
    const failed = await router.push(legacyAppLocation({ ...selected.opened, route: next.route }, sameAdapterCount > 1 ? selected.card.cardKey : undefined))
    if (failed) store.takeOpenBinding(selected.card.cardKey)
  } catch (e) { fail(e) }
}
watch(() => [props.target?.route, props.target?.cardKey, props.routeError, identity.value, retry.value], async () => {
  taskLabel.value = null
  const epoch = ++generation, target = props.target
  pending?.abort(); pending = new AbortController()
  const previous = selection.value
  if (previous && (previous.identity !== identity.value || target?.adapterId !== previous.opened.adapterId
    || target.cardKey && target.cardKey !== previous.card.cardKey || props.routeError)) clearSelection()
  const controller = pending
  if (!active.value) { clearSelection(); error.value = ''; loading.value = false; return }
  error.value = ''; loading.value = true
  let opened: LegacyOpened | undefined, adopted = false
  try {
    if (props.routeError) throw new Error(props.routeError)
    if (!target || !host.connected) throw new Error('UNAUTHENTICATED')
    if (!store.state.value || store.state.stale) {
      await store.ensureView()
    }
    if (epoch !== generation || controller.signal.aborted) return
    const view = store.state.value
    if (!view) throw new Error('APPCENTER_OPEN_UNAVAILABLE')
    const card = selectLegacyCard(view, target), pinned = store.takeOpenEntry<LegacyOpened>(card.cardKey)
    const cardRev = legacyCardRevision(card)
    const expected = pinned?.revision
    if (expected && expected !== cardRev) throw new Error('APPCENTER_BINDING_CHANGED')
    if (!store.canExecute(card.cardKey, 'open', cardRev)) {
      if (store.state.stale) {
        await store.ensureView()
        const refreshedView = store.state.value
        if (!refreshedView) throw new Error('APPCENTER_OPEN_UNAVAILABLE')
        const refreshedCard = selectLegacyCard(refreshedView, target)
        if (!store.canExecute(refreshedCard.cardKey, 'open', legacyCardRevision(refreshedCard))) {
          throw new Error(refreshedCard.actions.find(action => action.kind === 'open')?.reasonCode ?? 'APPCENTER_OPEN_UNAVAILABLE')
        }
      } else {
        throw new Error(card.actions.find(action => action.kind === 'open')?.reasonCode ?? 'APPCENTER_OPEN_UNAVAILABLE')
      }
    }
    if (pinned?.payload && pinned.payload.bindingRevision === cardRev && pinned.payload.adapterId === target.adapterId) {
      opened = pinned.payload
    } else {
      opened = await client.open(view, card, AbortSignal.any([controller.signal, AbortSignal.timeout(30000)]))
    }
    if (epoch !== generation || controller.signal.aborted) return
    const current = store.state.value
    if (!current || JSON.stringify(current.scope) !== JSON.stringify(view.scope) || !store.canExecute(card.cardKey, 'open', cardRev)) throw new Error('APPCENTER_BINDING_CHANGED')
    clearSelection()
    selection.value = { card, opened, route: target.route, scope: JSON.stringify(view.scope), identity: identity.value }; adopted = true
  } catch (e) { if (epoch === generation) fail(e) }
  finally { if (opened && !adopted) void client.close(opened); if (epoch === generation) loading.value = false }
}, { immediate: true, flush: 'sync' })
watch(() => store.state.value, view => {
  const selected = selection.value
  const currentCard = view?.items.find(card => card.cardKey === selected?.card.cardKey)
  if (selected && (!view || JSON.stringify(view.scope) !== selected.scope || (currentCard ? legacyCardRevision(currentCard) : undefined) !== legacyCardRevision(selected.card))) {
    pending?.abort(); generation++; loading.value = false; fail(new Error('APPCENTER_BINDING_CHANGED'))
  }
})
onBeforeUnmount(() => { generation++; pending?.abort(); clearSelection() })
</script>

<template>
  <main v-if="active" class="main embed-active legacy-workspace"><div class="workspace">
    <slot name="notice" />
    <nav v-if="selection?.opened.adapterId !== 'blender-host-v1' && !(image?.isSr && !image.isNew && !image.taskId)" class="dashboard-breadcrumb" aria-label="面包屑">
      <template v-if="video">
        <a :href="router.resolve(videoTasksRoute).href" @click.prevent="navigate(videoTasksRoute)">{{ selection?.card.display.name || 'Video MCP' }}</a>
        <span class="breadcrumb-sep" aria-hidden="true"> / </span>
        <template v-if="video.taskId">
          <a :href="router.resolve(videoTasksRoute).href" @click.prevent="navigate(videoTasksRoute)">任务</a>
          <span class="breadcrumb-sep" aria-hidden="true"> / </span>
          <span class="breadcrumb-current" aria-current="page" :title="currentTaskLabel">{{ currentTaskLabel }}</span>
        </template>
        <span v-else class="breadcrumb-current" aria-current="page">{{ videoSection }}</span>
      </template>
      <template v-else-if="image?.isSr">
        <a :href="router.resolve(imageSrRoute).href" @click.prevent="navigate(imageSrRoute)">ImageSR 2.0</a>
        <span class="breadcrumb-sep" aria-hidden="true"> / </span>
        <template v-if="image.taskId">
          <a :href="router.resolve(imageSrRoute).href" @click.prevent="navigate(imageSrRoute)">任务</a>
          <span class="breadcrumb-sep" aria-hidden="true"> / </span>
          <span class="breadcrumb-current" aria-current="page">{{ image.taskId }}</span>
        </template>
        <span v-else-if="image.isNew" class="breadcrumb-current" aria-current="page">新建任务</span>
      </template>
      <template v-else-if="image">
        <a :href="router.resolve(imageTasksRoute).href" @click.prevent="navigate(imageTasksRoute)">{{ selection?.card.display.name || 'Image MCP' }}</a>
        <span class="breadcrumb-sep" aria-hidden="true"> / </span>
        <template v-if="image.taskId">
          <a :href="router.resolve(imageTasksRoute).href" @click.prevent="navigate(imageTasksRoute)">任务</a>
          <span class="breadcrumb-sep" aria-hidden="true"> / </span>
          <span class="breadcrumb-current" aria-current="page">{{ image.taskId }}</span>
        </template>
        <span v-else class="breadcrumb-current" aria-current="page">{{ imageSection }}</span>
      </template>
      <template v-else-if="selection">
        <span class="breadcrumb-current" aria-current="page">{{ selection.card.display.name }}</span>
      </template>
    </nav>
    <header v-if="selection?.opened.adapterId !== 'blender-host-v1' && !image?.isSr" class="heading">
      <div class="heading-left">
        <h1>{{ selection?.card.display.name || '应用入口' }}</h1>
        <p>{{ selection?.card.display.description }}</p>
      </div>
    </header>
    <p v-if="loading && !selection" role="status">正在确认应用入口…</p>
    <div v-if="error" class="panel legacy-error" role="alert"><p>{{ reasonLabel(error) }}</p><button class="btn" @click="retry++">重试</button><button class="btn" @click="router.push(props.returnLocation ?? '/market')">返回应用中心</button></div>
    <template v-if="selection">
      <LegacyBlenderHost v-if="selection.opened.adapterId === 'blender-host-v1'" :key="legacyCardRevision(selection.card) + (selection.opened.resourceBase ?? '')" :route="selection.route" :resource-base="selection.opened.resourceBase" :mcp-origin="selection.opened.mcpOrigin" :authorize="authorize" @navigate="navigate" />
      <LegacyMediaHost v-else :key="legacyCardRevision(selection.card) + (selection.opened.resourceBase ?? '')" :adapter-id="selection.opened.adapterId" :resource-base="selection.opened.resourceBase" :route="selection.route" :title="selection.card.display.name" :authorize="authorize" @navigate="navigate" @task-label="setTaskLabel" @error="fail" @reconnect="retry++" />
    </template>
  </div></main>
</template>

<style scoped>
.legacy-error { margin: 20px 0; padding: 20px; color: var(--muted); }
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
</style>
