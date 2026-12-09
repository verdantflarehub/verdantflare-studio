<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import type { AppCenterCard } from './schema.generated'
import { actionButtonLabel, displayStatusLabel, factLabel, reasonLabel } from './labels'
import AppIcon from './AppIcon.vue'
import { publisherLabel, resourceLabel } from './presentation'
import { managementActions, versionLabel } from './card-actions'
import { blockedStatus, upgradeBlocked } from './force-upgrade'
import { openIntentV2 } from './v2-client'

const props = defineProps<{ card: AppCenterCard; stale: boolean; menuOpen: boolean }>()
const emit = defineEmits<{ action: [card: AppCenterCard, actionKind: string]; menu: [key: string] }>()
const menuId = useId(), root = ref<HTMLElement>(), trigger = ref<HTMLButtonElement>(), menu = ref<HTMLElement>()
const management = computed(() => managementActions(props.card, props.stale))
const blocked = computed(() => upgradeBlocked(props.card, props.stale))

function close(restore = false) { emit('menu', ''); if (restore) trigger.value?.focus() }
async function open(last = false) {
  emit('menu', props.card.cardKey)
  await nextTick()
  const items = menu.value?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')
  items?.[last ? items.length - 1 : 0]?.focus()
}
function menuKey(event: KeyboardEvent) {
  const items = Array.from(menu.value?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') ?? [])
  const index = items.indexOf(document.activeElement as HTMLButtonElement)
  if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); close(true) }
  else if (['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) {
    event.preventDefault()
    items[event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1 : (index + (event.key === 'ArrowUp' ? -1 : 1) + items.length) % items.length]?.focus()
  } else if (event.key === 'Tab') close()
}
function outside(event: Event) { if (props.menuOpen && !root.value?.contains(event.target as Node)) close() }
document.addEventListener('pointerdown', outside)
document.addEventListener('focusin', outside)
onBeforeUnmount(() => { document.removeEventListener('pointerdown', outside); document.removeEventListener('focusin', outside) })
watch(() => management.value.length, length => { if (!length && props.menuOpen) close() })

function manage(item: ReturnType<typeof managementActions>[number]) {
  if (!item.enabled || !item.id) return
  close(true); emit('action', props.card, item.id)
}

const primary = computed(() => props.card.actions.find(action => action.placement === 'primary'))
const inlineActions = computed(() => props.card.actions.filter(action => action.placement === 'inline'))
const upgradeAction = computed(() => props.card.actions.find(action => action.kind === 'upgrade'))
const primaryOpenIntent = computed(() => primary.value?.kind === 'open' ? openIntentV2(props.card, props.stale) : null)

const statusText = computed(() => {
  if (props.stale) return '待刷新'
  if (props.card.state === 'processing' && props.card.progress) {
    return `${factLabel(props.card.progress.verb)} · ${factLabel(props.card.progress.step)} (${props.card.progress.stepIndex}/3)`
  }
  return displayStatusLabel(props.card.state)
})

const disabled = computed(() => {
  if (!primary.value || props.stale || !primary.value.enabled) return true
  if (primary.value.kind === 'open') return primaryOpenIntent.value === 'unavailable'
  return false
})

const hint = computed(() => {
  if (props.stale) return '当前信息已过期，请刷新'
  if (primary.value?.kind === 'open' && primary.value.enabled && primaryOpenIntent.value === 'unavailable') {
    return reasonLabel(props.card.stateReason ?? 'APPCENTER_OPEN_UNAVAILABLE')
  }
  return reasonLabel(primary.value?.reasonCode ?? null)
})

const installRestriction = computed(() => props.card.state === 'not_installed' && primary.value?.kind === 'install' && disabled.value ? hint.value : '')
</script>

<template>
  <article class="app-card">
    <div class="card-top">
      <button class="appcenter-icon-button" :aria-label="`查看 ${card.display.name} 详情`" @click="emit('action', card, 'detail')"><AppIcon :icon-ref="card.display.iconRef" /></button>
      <div><button class="app-title" @click="emit('action', card, 'detail')">{{ card.display.name }}</button>
        <div class="brand-version"><span>{{ publisherLabel(card.display.publisherId) }}</span><span>{{ versionLabel(card) }}</span><span v-if="(card.updateAvailable || upgradeAction) && card.candidateVersion" class="upgrade-badge">→ {{ card.candidateVersion }}</span></div>
      </div>
    </div>
    <p class="card-desc">{{ card.display.description || '暂无应用说明' }}</p>
    <p v-if="card.state === 'abnormal' && card.stateMessage" class="card-disabled-reason">{{ card.stateMessage }}</p>
    <p v-if="card.state === 'not_installed' && card.display.disabledReason" class="card-disabled-reason">{{ card.display.disabledReason }}</p>
    <p v-if="installRestriction && installRestriction !== card.display.disabledReason" class="card-disabled-reason" role="status">{{ installRestriction }}</p>
    <div v-if="card.display.resourceTags.length || card.display.models?.length" class="tags appcenter-tags"><span v-for="tag in card.display.resourceTags" :key="tag.kind" class="tag">{{ resourceLabel(tag.kind) }} {{ tag.value }} {{ tag.unit }}</span><span v-if="card.display.models?.length" class="tag">{{ card.display.models.length }} 项声明模型</span></div>
    <div class="card-foot">
      <span v-if="blocked" class="status blocked" :title="`目标版本 ${blocked.appVersion}`"><i class="dot" />{{ blockedStatus(blocked) }}</span>
      <span v-else class="status" :class="{ running: card.state === 'running' && !stale }"><i class="dot" :class="{ on: card.state === 'running' && !stale }" />{{ statusText }}</span>
      <div ref="root" class="card-actions">
        <button v-for="inline in inlineActions" :key="inline.kind" class="btn upgrade-btn" :disabled="!inline.enabled || stale" :title="stale ? '当前信息已过期，请刷新' : reasonLabel(inline.reasonCode)" @click="emit('action', card, inline.kind)">{{ actionButtonLabel(inline, Boolean(blocked)) }}</button>
        <button v-if="primary" class="btn" :disabled="disabled" :title="hint" @click="emit('action', card, primary.kind)">{{ actionButtonLabel(primary, Boolean(blocked)) }}</button>
        <button v-if="management.length" ref="trigger" class="btn menu-trigger" :aria-label="`${card.display.name} 管理操作`" aria-haspopup="menu" :aria-expanded="menuOpen" :aria-controls="menuId" @click="menuOpen ? close(true) : open()" @keydown.down.prevent="open()" @keydown.up.prevent="open(true)" @keydown.esc.prevent="close(true)">▾</button>
        <div v-if="menuOpen && management.length" :id="menuId" ref="menu" class="management-menu" role="menu" :aria-label="`${card.display.name} 管理操作`" @keydown="menuKey">
          <button v-for="item in management" :key="item.kind" role="menuitem" :class="{ danger: item.kind === 'force_upgrade' || item.kind === 'remove' }" :aria-disabled="!item.enabled" :title="item.reason" @click="manage(item)"><span>{{ item.label }}</span><small v-if="!item.enabled">{{ item.reason }}</small></button>
        </div>
      </div>
    </div>
  </article>
</template>

<style scoped>
.appcenter-icon-button { padding: 0; border: 0; background: none; cursor: pointer; }
.card-desc { flex: 1; }
.card-disabled-reason { margin: 6px 0 0; font-size: 11px; color: var(--muted); line-height: 1.45; }
.appcenter-tags { display: flex; flex-wrap: wrap; gap: 8px; color: var(--muted); font-size: 11px; }
.app-card { overflow: visible; }
.app-card:has(.management-menu) { z-index: 21; }
.card-actions { position: relative; display: flex; align-items: stretch; gap: 0; }
.upgrade-badge { color: var(--accent); font-weight: 600; }
.status.blocked { color: var(--amber); font-weight: 550; }
.status.blocked .dot { background: var(--amber); box-shadow: 0 0 0 2px var(--amber-soft); }
.upgrade-btn { margin-right: 6px; border-radius: 10px !important; }
.card-actions:has(.menu-trigger) > .btn:not(.upgrade-btn):not(.menu-trigger) { border-radius: 10px 0 0 10px; }
.menu-trigger { border-radius: 0 10px 10px 0; padding-inline: 10px; margin-left: -1px; }
.management-menu { position: absolute; right: 0; top: calc(100% + 6px); z-index: 20; min-width: 180px; max-width: 260px; padding: 6px; border: 0.5px solid var(--vf-hairline-outer); border-radius: 12px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-inner), var(--shadow); }
.management-menu button { display: block; width: 100%; text-align: left; padding: 10px 12px; border: 0; border-radius: 8px; background: transparent; color: var(--ink); cursor: pointer; }
.management-menu button:hover, .management-menu button:focus-visible { background: var(--subtle); }
.management-menu button.danger { color: var(--danger); }
.management-menu button[aria-disabled="true"] { color: var(--muted); cursor: default; }
.management-menu small { display: block; margin-top: 4px; line-height: 1.5; }
</style>
