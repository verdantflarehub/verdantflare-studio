<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { CommonHelm } from './schema.generated'
defineProps<{
  title: string
  name: string
  version: string
  installationId: string | null
  helm?: CommonHelm | null
  databaseAccess?: boolean
  impact: string
  purgeDataAvailable?: boolean
  busy: boolean
}>()
const emit = defineEmits<{ confirm: [options?: { purgeData?: boolean }]; cancel: [] }>()
const dialog = ref<HTMLDialogElement>()
const purgeData = ref(false)
onMounted(() => dialog.value?.showModal())
onBeforeUnmount(() => dialog.value?.close())
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" class="app-command-confirm" aria-labelledby="app-command-title" aria-describedby="app-command-impact" @cancel.prevent="!busy && emit('cancel')">
      <h2 id="app-command-title">{{ title }}「{{ name }}」？</h2>
      <p class="muted">版本：{{ version }}</p>
      <p v-if="installationId" class="muted target">安装标识：{{ installationId }}</p>
      <dl v-if="helm" class="helm-inputs">
        <dt>Chart OCI</dt><dd><code>{{ helm.ociRef }} @ {{ helm.chartVersion }}</code></dd>
        <dt>Manifest Digest</dt><dd><code>{{ helm.manifestDigest }}</code></dd>
        <dt>Package Digest</dt><dd><code>{{ helm.packageDigest }}</code></dd>
        <dt>Namespace / Release</dt><dd><code>{{ helm.targetNamespace }} / {{ helm.releaseName }}</code></dd>
        <dt>Values 来源</dt><dd><code>{{ helm.valuesSource }}</code></dd>
      </dl>
      <p id="app-command-impact">{{ impact }}</p>
      <label v-if="purgeDataAvailable" class="purge-ack">
        <input type="checkbox" :checked="purgeData" :disabled="busy" @change="purgeData = ($event.target as HTMLInputElement).checked" />
        <span>同时清除该应用的数据库 Schema 与持久化配置（不可恢复）</span>
      </label>
      <div class="confirm-actions"><button class="btn ghost" autofocus :disabled="busy" @click="emit('cancel')">取消</button><button class="btn" :class="{ danger: purgeData }" :disabled="busy" @click="emit('confirm', purgeDataAvailable ? { purgeData } : undefined)">{{ busy ? '提交中…' : databaseAccess ? `同意并${title}` : `确认${title}` }}</button></div>
    </dialog>
  </Teleport>
</template>

<style scoped>
.app-command-confirm { width: min(520px, calc(100vw - 48px)); box-sizing: border-box; padding: 24px; border: 1px solid var(--line); border-radius: 16px; background: var(--panel); color: var(--ink); }
.app-command-confirm::backdrop { background: rgb(0 0 0 / 40%); }
h2 { margin: 0 0 16px; font-size: 20px; }
p { line-height: 1.6; }
.target { overflow-wrap: anywhere; font-size: 12px; }
.helm-inputs { display: grid; grid-template-columns: auto 1fr; gap: 6px 12px; margin: 12px 0; padding: 12px; border: 0.5px solid var(--vf-hairline-outer); border-radius: 10px; font-size: 12px; }
.helm-inputs dt { color: var(--muted); }
.helm-inputs dd { margin: 0; overflow-wrap: anywhere; }
.purge-ack { display: flex; gap: 8px; align-items: flex-start; margin-top: 14px; font-size: 12px; line-height: 1.6; cursor: pointer; }
.purge-ack input { margin-top: 3px; accent-color: var(--danger); }
.confirm-actions { display: flex; justify-content: flex-end; gap: 12px; margin-top: 24px; }
</style>
