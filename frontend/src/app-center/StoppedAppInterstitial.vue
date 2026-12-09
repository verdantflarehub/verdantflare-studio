<script setup lang="ts">
defineProps<{
  appName: string
  canManage: boolean
  starting?: boolean
}>()
const emit = defineEmits<{ start: []; back: [] }>()
</script>

<template>
  <section class="stopped-interstitial" role="status" aria-live="polite">
    <div class="stopped-card">
      <h2>{{ appName }} 已停止</h2>
      <p v-if="canManage">该应用当前处于已停止状态，启动后即可继续使用。</p>
      <p v-else>该应用当前已停止，请联系管理员启动后再访问。</p>
      <div class="stopped-actions">
        <button v-if="canManage" class="btn primary" :disabled="starting" @click="emit('start')">
          {{ starting ? '启动中...' : '一键启动' }}
        </button>
        <button class="btn" @click="emit('back')">返回应用中心</button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.stopped-interstitial { display: grid; place-items: center; min-height: 320px; padding: 32px; }
.stopped-card { max-width: 420px; width: 100%; padding: 24px; border-radius: 14px; border: 0.5px solid var(--vf-hairline-outer); background: var(--panel); text-align: center; }
.stopped-card h2 { margin: 0 0 8px; font-size: 18px; }
.stopped-card p { margin: 0 0 20px; color: var(--muted); font-size: 13px; line-height: 1.6; }
.stopped-actions { display: flex; justify-content: center; gap: 10px; }
</style>
