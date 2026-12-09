<script setup lang="ts">
import { computed } from 'vue'
import { actionLabels, displayStatusLabel } from './labels'
import type { AppCenterCard } from './schema.generated'

// Explains an abnormal or transitional runtime state inside an open App workspace
// and offers restart/start when authorized.
const props = defineProps<{ card: AppCenterCard | null }>()
const emit = defineEmits<{ start: [actionKind: string] }>()
const visible = computed(() => {
  const card = props.card
  return Boolean(card && card.state !== 'running' && card.state !== 'not_installed')
})
const recoveryAction = computed(() =>
  props.card?.actions.find(action => (action.kind === 'restart' || action.kind === 'start') && action.enabled) ?? null,
)
const text = computed(() => {
  const card = props.card
  if (!card) return ''
  if (card.state === 'abnormal' && card.stateMessage) return card.stateMessage
  return `应用当前未运行（${displayStatusLabel(card.state)}），部分功能暂时不可用。`
})
</script>

<template>
  <div v-if="visible" class="runtime-notice" role="status">
    <span>{{ text }}</span>
    <button v-if="recoveryAction" class="btn" type="button" @click="emit('start', recoveryAction.kind)">{{ actionLabels[recoveryAction.kind] ?? recoveryAction.kind }}</button>
    <span v-else-if="card?.state === 'abnormal'" class="runtime-notice-hint">请联系管理员处理</span>
  </div>
</template>

<style scoped>
.runtime-notice { display:flex; align-items:center; justify-content:space-between; gap:12px; margin:0 0 12px; padding:10px 14px; border:1px solid var(--line); border-radius:8px; background:var(--panel); color:var(--muted); font-size:14px; }
.runtime-notice-hint { flex-shrink:0; font-size:12px; color:var(--muted); }
</style>
