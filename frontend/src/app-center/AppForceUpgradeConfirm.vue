<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { inFlightLabel } from './force-upgrade'
import { observedTime } from './presentation'
const props = defineProps<{ name: string; currentVersion: string; targetVersion: string; basis: { forceBasisOperationId: string; failedAt: string; inFlight: number | null }; busy: boolean }>()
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
      <p id="force-upgrade-text">从 v{{ currentVersion }} 升级到 v{{ targetVersion }}。</p>
      <p class="impact">引用失败操作 {{ basis.forceBasisOperationId }}（{{ observedTime(basis.failedAt) }}，INSTALLATION_BUSY，在途 {{ inFlightLabel(basis.inFlight) }}）。</p>
      <ol class="force-steps">
        <li>暂停新提交，新任务会被暂时拒绝</li>
        <li>逐笔复核在途记录：进程内工作或无法判明的记录存在时，不执行升级</li>
        <li>只交接已持久化、可按原任务号恢复的记录，原任务号、预留额度与数据卷保持不变</li>
        <li>升级失败时恢复接单，原安装保持不变</li>
      </ol>
      <label class="force-ack"><input type="checkbox" :checked="acknowledged" :disabled="busy" @change="acknowledged = ($event.target as HTMLInputElement).checked" /><span>我已确认在途记录可以按原任务号恢复，升级期间新任务会被暂时拒绝</span></label>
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
