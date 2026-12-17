<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
const props = defineProps<{ permission?: string; name: string; currentVersion: string; targetVersion: string; busy: boolean }>()
const emit = defineEmits<{ confirm: []; cancel: [] }>()
const dialog = ref<HTMLDialogElement>(), acknowledged = ref(false)
function confirm() { if (acknowledged.value && !props.busy) emit('confirm') }
onMounted(() => dialog.value?.showModal())
onBeforeUnmount(() => dialog.value?.close())
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" class="app-command-confirm" aria-labelledby="force-upgrade-title" aria-describedby="force-upgrade-text" @cancel.prevent="!busy && emit('cancel')">
      <h2 id="force-upgrade-title">强制升级「{{ name }}」？</h2>
      <p v-if="permission">{{ permission }}</p><p id="force-upgrade-text">从 v{{ currentVersion }} 升级到 v{{ targetVersion }}。</p>
      <p class="impact">正在运行的任务可能中断。</p>
      <ol class="force-steps">
        <li>Station 将替换应用版本，正在处理的任务可能中断。</li>
        <li>保留应用数据卷和已入库任务记录。</li>
      </ol>
      <label class="force-ack"><input type="checkbox" :checked="acknowledged" :disabled="busy" @change="acknowledged = ($event.target as HTMLInputElement).checked" /><span>我确认升级期间服务可能暂时中断</span></label>
      <div class="confirm-actions"><button class="btn ghost" autofocus :disabled="busy" @click="emit('cancel')">取消</button><button class="btn danger" :disabled="!acknowledged || busy" @click="confirm">{{ busy ? '提交中…' : '强制升级' }}</button></div>
    </dialog>
  </Teleport>
</template>

<style scoped>
.app-command-confirm { width: min(520px, calc(100vw - 48px)); box-sizing: border-box; padding: 24px; border: 1px solid var(--line); border-radius: 16px; background: var(--panel); color: var(--ink); }
.app-command-confirm::backdrop { background: rgb(0 0 0 / 40%); }
h2 { margin: 0 0 16px; font-size: 20px; }
p { line-height: 1.6; }
.impact { overflow-wrap: anywhere; font-size: 12px; padding: 10px 12px; border-radius: 10px; background: var(--subtle); }
.force-steps { margin: 10px 0 0; padding-left: 18px; font-size: 12px; line-height: 1.6; color: var(--muted); }
.force-ack { display: flex; gap: 8px; align-items: flex-start; margin-top: 14px; font-size: 12px; line-height: 1.6; cursor: pointer; }
.force-ack input { margin-top: 3px; accent-color: var(--accent); }
.confirm-actions { display: flex; justify-content: flex-end; gap: 12px; margin-top: 24px; }
</style>
