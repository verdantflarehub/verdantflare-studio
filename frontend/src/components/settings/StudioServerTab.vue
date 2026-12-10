<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useHostStore } from '../../platform/hostStore'
import {
  AccountSettingsError,
  createAccountSettingsClient,
  normalizeServerDisplayName,
} from '../../platform/accountSettings'
import type { ServerSettings } from '../../platform/accountSettings'

const host = useHostStore()
const api = createAccountSettingsClient()

const settings = ref<ServerSettings | null>(null)
const draftName = ref('')
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const notice = ref('')
const copiedStationId = ref(false)

let controller = new AbortController()
let reqEpoch = 0

const originUrl = computed(() => window.location.origin)
const isLocalAdmin = computed(
  () =>
    host.connected &&
    host.identity.roles?.includes('admin') === true &&
    host.identity.identity_kind !== 'federated',
)
const effectiveName = computed(() => settings.value?.effective_name || host.clusterName)
const stationId = computed(() => settings.value?.station_id || host.identity.station_id || '—')
const versionSummary = computed(() =>
  settings.value
    ? `Studio ${settings.value.studio_version} · Core ${settings.value.core_version}`
    : loading.value
      ? '正在读取…'
      : '—',
)

function mapError(err: unknown): string {
  if (err instanceof AccountSettingsError) {
    const map: Record<AccountSettingsError['code'], string> = {
      login: '会话已失效，请重新登录 Studio。',
      denied: '当前账号无权修改服务器显示名称（仅本地组织管理员可修改）。',
      conflict: '服务器配置已被其他管理员更新，已自动刷新最新内容，请核对后重新保存。',
      invalid: '显示名称格式无效（最多 64 个字符且不能包含控制字符）。',
      locked: '当前账号处于锁定保护期，请稍后重试。',
      unavailable: '暂时无法读取或保存服务器设置，请稍后重试。',
    }
    return map[err.code]
  }
  return '暂时无法连接服务器设置接口，请稍后重试。'
}

function resetRequests() {
  reqEpoch++
  controller.abort()
  controller = new AbortController()
  loading.value = false
  saving.value = false
}

async function loadSettings(preserveNotice = false) {
  if (!host.connected || host.sessionStatus !== 'authenticated') {
    settings.value = null
    draftName.value = ''
    return
  }
  resetRequests()
  const myReq = reqEpoch
  const hostEpoch = host.currentEpoch()
  const signal = controller.signal
  loading.value = true
  error.value = ''
  if (!preserveNotice) notice.value = ''
  try {
    const data = await api.getServerSettings(signal)
    if (myReq !== reqEpoch || hostEpoch !== host.currentEpoch()) return
    settings.value = data
    draftName.value = data.display_name
    host.applyServerEffectiveName(data.effective_name, hostEpoch)
  } catch (err) {
    if (myReq === reqEpoch && !signal.aborted) {
      error.value = mapError(err)
    }
  } finally {
    if (myReq === reqEpoch) loading.value = false
  }
}

async function saveDisplayName(rawTarget: string) {
  if (saving.value || !isLocalAdmin.value || !settings.value) return
  error.value = ''
  notice.value = ''
  const check = normalizeServerDisplayName(rawTarget)
  if (!check.valid) {
    error.value = check.error || '服务器显示名称格式无效。'
    return
  }
  const currentRevision = settings.value.revision
  const myReq = ++reqEpoch
  const hostEpoch = host.currentEpoch()
  const signal = controller.signal
  saving.value = true
  try {
    const updated = await api.updateServerSettings(check.normalized, currentRevision, signal)
    if (myReq !== reqEpoch || hostEpoch !== host.currentEpoch()) return
    settings.value = updated
    draftName.value = updated.display_name
    host.applyServerEffectiveName(updated.effective_name, hostEpoch)
    notice.value = updated.display_name
      ? `服务器显示名称已更新为「${updated.effective_name}」，左侧全局导航栏已实时同步。`
      : `已恢复默认回退名称「${updated.effective_name}」，左侧全局导航栏已实时同步。`
  } catch (err) {
    if (myReq !== reqEpoch || signal.aborted) return
    const msg = mapError(err)
    if (err instanceof AccountSettingsError && err.code === 'conflict') {
      await loadSettings(true)
    }
    error.value = msg
  } finally {
    if (myReq === reqEpoch) saving.value = false
  }
}

async function copyStationId() {
  if (!stationId.value || stationId.value === '—') return
  try {
    await navigator.clipboard.writeText(stationId.value)
    copiedStationId.value = true
    setTimeout(() => {
      copiedStationId.value = false
    }, 2200)
  } catch {
    notice.value = '浏览器限制自动复制，请手动选中 Station ID 复制。'
  }
}

watch(
  () => [host.connected, host.sessionStatus, host.identity.user_id, host.identity.organization_id, host.identity.session_id].join(':'),
  () => {
    settings.value = null
    draftName.value = ''
    error.value = ''
    notice.value = ''
    void loadSettings()
  },
)

onMounted(() => {
  void loadSettings()
})

onBeforeUnmount(() => {
  resetRequests()
})
</script>

<template>
  <div class="tab-stack">
    <section class="card" aria-labelledby="server-name-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="server-name-heading">服务器显示名称</h2>
          <p>配置当前 Station 服务器在左侧全局导航栏与工作区顶层的统一显示名称；留空时自动回退环境变量或组织默认名称。</p>
        </div>
        <button v-if="host.connected" type="button" class="btn" :disabled="loading || saving" @click="loadSettings()">
          {{ loading ? '读取中…' : '刷新' }}
        </button>
      </div>
      <div class="card-body">
        <p v-if="!host.connected" class="info-banner" role="status">请先登录 Studio 后查看服务器设置。</p>
        <template v-else-if="isLocalAdmin">
          <form class="inline-form" @submit.prevent="saveDisplayName(draftName)">
            <div class="field grow">
              <label for="server-display-name">自定义显示名称（0–64 字符）</label>
              <input
                id="server-display-name"
                v-model="draftName"
                type="text"
                maxlength="64"
                autocomplete="off"
                :disabled="loading || saving || !settings"
                placeholder="例如：青焰 5090 创作主站（留空则按默认规则回退）"
              />
            </div>
            <div class="inline-actions">
              <button
                type="submit"
                class="btn primary"
                :disabled="loading || saving || !settings"
              >
                {{ saving ? '正在保存…' : '保存名称' }}
              </button>
              <button
                v-if="settings?.display_name"
                type="button"
                class="btn"
                :disabled="loading || saving"
                @click="saveDisplayName('')"
              >
                恢复默认
              </button>
            </div>
          </form>
        </template>
        <p v-else class="info-banner" role="status">
          当前生效服务器名称为 <strong>{{ effectiveName }}</strong>。仅本地组织管理员可修改 Station 服务器显示名称。
        </p>

        <p v-if="error" class="feedback-banner error" role="alert">{{ error }}</p>
        <p v-if="notice" class="feedback-banner ok" role="status">{{ notice }}</p>
      </div>
      <div v-if="settings" class="card-foot">
        <span class="tabular">配置修订号：r{{ settings.revision }}</span>
        <span class="tabular">最近更新：{{ new Date(settings.updated_at).toLocaleString('zh-CN') }}</span>
      </div>
    </section>

    <section class="card" aria-labelledby="server-identity-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="server-identity-heading">服务器基础标识</h2>
          <p>当前连接的 Station 实例标识、访问入口与系统构建版本。</p>
        </div>
        <button
          v-if="stationId !== '—'"
          type="button"
          class="btn"
          @click="copyStationId"
        >
          {{ copiedStationId ? '已复制 Station ID' : '复制 Station ID' }}
        </button>
      </div>
      <div class="card-body">
        <div class="kv-grid">
          <div class="kv-box">
            <small>当前生效名称</small>
            <strong>{{ effectiveName }}</strong>
          </div>
          <div class="kv-box">
            <small>服务访问地址</small>
            <strong class="mono">{{ originUrl }}</strong>
          </div>
          <div class="kv-box">
            <small>Station ID</small>
            <strong class="mono tabular">{{ stationId }}</strong>
          </div>
          <div class="kv-box">
            <small>系统版本</small>
            <strong class="tabular">{{ versionSummary }}</strong>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.tab-stack { display: flex; flex-direction: column; gap: 20px; }
.tabular { font-variant-numeric: tabular-nums; font-feature-settings: "tnum" 1; }
.mono { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; font-size: 12.5px !important; }
.card { border-radius: 13px; background: var(--shell-panel); box-shadow: var(--vf-shadow-card); overflow: hidden; }
.card-head { padding: 16px 22px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; }
.card-head-copy h2 { margin: 0; font-size: 15px; font-weight: 650; }
.card-head-copy p { margin: 3px 0 0; font-size: 12.5px; color: var(--muted); }
.card-body { padding: 20px 22px; }
.card-foot { padding: 12px 22px; border-top: 0.5px solid var(--line, var(--vf-hairline-outer)); font-size: 12px; color: var(--muted); display: flex; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.inline-form { display: flex; align-items: flex-end; gap: 12px; flex-wrap: wrap; }
.field.grow { flex: 1; min-width: 260px; }
.field label { display: block; font-size: 12px; font-weight: 600; margin-bottom: 6px; color: var(--ink); }
.field input { box-sizing: border-box; width: 100%; padding: 8.5px 11px; border-radius: 7.5px; border: 1px solid var(--line-strong, var(--vf-hairline-outer)); background: var(--panel); color: var(--ink); font-size: 13px; }
.inline-actions { display: flex; gap: 8px; }
.kv-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; }
.kv-box { padding: 14px 16px; border-radius: 10px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-outer); }
.kv-box small { display: block; font-size: 11.5px; color: var(--muted); margin-bottom: 4px; }
.kv-box strong { display: block; font-size: 13.5px; font-weight: 640; overflow-wrap: anywhere; }
.info-banner, .feedback-banner { margin: 0; padding: 10px 14px; border-radius: 9px; font-size: 12.5px; background: var(--shell-button); color: var(--ink); }
.feedback-banner { margin-top: 14px; }
.feedback-banner.ok { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.feedback-banner.error { background: var(--danger-soft, rgba(201, 87, 67, .12)); color: var(--danger, #c95743); }
.btn { border: 1px solid var(--line-strong, var(--vf-hairline-outer)); border-radius: 7px; padding: 7.5px 14px; font-size: 12.5px; font-weight: 550; background: transparent; color: var(--ink); white-space: nowrap; }
.btn:hover:not(:disabled) { background: var(--shell-button); }
.btn.primary { background: var(--accent); color: var(--button-ink, #fff); border-color: var(--accent); }
.btn:disabled { opacity: 0.55; cursor: not-allowed; }
@media (max-width: 960px) {
  .kv-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 600px) {
  .kv-grid { grid-template-columns: 1fr; }
}
</style>
