<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useAppCenterStore } from './store'
import { activityText } from './upgrade'
import { observedTime } from './presentation'
import { readUpdateLog, updateReason, type UpdateEntry } from './update-log'

const props = defineProps<{ appId: string; name: string }>()
const emit = defineEmits<{ close: [] }>()
const store = useAppCenterStore()
const dialog = ref<HTMLDialogElement>()
const entries = ref<UpdateEntry[]>([])
const message = ref('正在读取日志…')
const request = new AbortController()
watch([() => props.appId, () => JSON.stringify(store.state.value?.scope)], () => {
  request.abort()
  emit('close')
}, { flush: 'sync' })
onMounted(async () => {
  dialog.value?.showModal()
  const scope = store.state.value?.scope
  if (!scope) { emit('close'); return }
  const timer = setTimeout(() => request.abort(), 12000)
  try {
    entries.value = await readUpdateLog(props.appId, scope, request.signal)
    message.value = entries.value.length ? '' : '暂无日志'
  } catch {
    message.value = '暂时无法读取日志，请稍后重试。'
  } finally {
    clearTimeout(timer)
  }
})
onBeforeUnmount(() => { request.abort(); dialog.value?.close() })
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" aria-labelledby="update-log-title" @cancel.prevent="emit('close')">
      <header>
        <h2 id="update-log-title">{{ name }} · 日志</h2>
        <button autofocus aria-label="关闭日志" @click="emit('close')">×</button>
      </header>
      <p v-if="message" role="status">{{ message }}</p>
      <ol v-else>
        <li v-for="(entry,index) in entries" :key="index">
          <div class="result">
            <strong :class="{ failed: entry.result === 'failed' }">
              <svg width="17" height="17" viewBox="0 0 18 18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
                <circle cx="9" cy="9" r="8" /><path :d="entry.result === 'failed' ? 'M9 5v5m0 3v.1' : 'M5 9l3 3 5-6'" />
              </svg>
              {{ entry.result === 'failed' ? '更新失败' : '更新成功' }}
            </strong>
            <time :datetime="entry.finishedAt">{{ observedTime(entry.finishedAt) }}</time>
          </div>
          <p v-if="entry.preview">预检 · {{ activityText(entry.preview) }}</p>
          <p v-if="entry.execution">替换前 · {{ activityText(entry.execution) }} {{ entry.execution.admission !== 'held' ? '未确认暂停接单。' : '' }}</p>
          <p v-if="entry.preview">原任务恢复情况待核实。</p>
          <p class="versions">{{ entry.sourceVersion ? entry.sourceVersion + ' → ' : '目标版本 ' }}{{ entry.targetVersion }}</p>
          <p v-if="entry.result === 'failed'">{{ updateReason(entry) }}</p>
        </li>
      </ol>
    </dialog>
  </Teleport>
</template>

<style scoped>
dialog { max-width: none; box-sizing: border-box; width: min(510px, calc(100% - 28px)); max-height: 85dvh; padding: 0; border: 1px solid var(--line); border-radius: 15px; background: var(--panel); color: var(--ink); box-shadow: var(--shadow); overflow-wrap: anywhere; }
dialog::backdrop { background: rgb(17 19 16 / 38%); backdrop-filter: blur(3px); }
header, .result, strong { display: flex; align-items: center; gap: 8px; }
header, .result { justify-content: space-between; }
header { position: sticky; top: 0; padding: 18px 22px; background: var(--panel); border-bottom: 1px solid var(--line); }
h2 { margin: 0; font-size: 17px; }
button { flex: none; width: 32px; height: 32px; background: transparent; color: var(--muted); border: none; border-radius: 8px; cursor: pointer; font-size: 21px; }
button:hover { color: var(--ink); background: var(--subtle); }
ol { margin: 0; padding: 0 24px; list-style: none; }
li { padding: 19px 0; }
li + li { border-top: 1px solid var(--line); }
.result { flex-wrap: wrap; }
strong { font-size: 14px; color: var(--accent); }
.failed { color: var(--danger); }
time, .versions { color: var(--muted); font-size: 12px; font-variant-numeric: tabular-nums; }
p { margin: 7px 0 0 25px; font-size: 13px; line-height: 1.65; }
p[role=status] { margin: 42px 16px; color: var(--muted); text-align: center; }
@media(max-width:450px) { time { width: 100%; padding-left: 25px; } }
</style>
