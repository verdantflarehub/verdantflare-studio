<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { request } from '../../platform/client'
import { useHostStore } from '../../platform/hostStore'
import { hostContentPreferences } from '../../platform/contentPreferences'
import {
  AccountSettingsError,
  createAccountSettingsClient,
  validatePasswordChangeInput,
} from '../../platform/accountSettings'

const host = useHostStore()
const api = createAccountSettingsClient()

const isLoading = computed(() => host.sessionStatus === 'loading')
const isAdmin = computed(() => host.identity.roles?.includes('admin') === true)
const isFederated = computed(() => host.identity.identity_kind === 'federated')
const loginStatus = computed(() =>
  host.connected
    ? '会话有效'
    : host.sessionStatus === 'loading'
      ? '读取中'
      : host.sessionStatus === 'error'
        ? '读取失败'
        : '未登录',
)

const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const pwdBusy = ref(false)
const pwdError = ref('')
const pwdSuccess = ref('')

let controller = new AbortController()
let pwdGeneration = 0

function clearPasswordFields() {
  currentPassword.value = ''
  newPassword.value = ''
  confirmPassword.value = ''
}

function resetPasswordState() {
  pwdGeneration++
  controller.abort()
  controller = new AbortController()
  clearPasswordFields()
  pwdBusy.value = false
  pwdError.value = ''
  pwdSuccess.value = ''
}

function mapPasswordError(err: unknown): string {
  if (err instanceof AccountSettingsError) {
    const map: Record<AccountSettingsError['code'], string> = {
      login: '当前密码不正确，或会话已失效，请核对后重试。',
      locked: '密码校验连续失败次数过多，当前账号已锁定 15 分钟，请稍后再试。',
      denied: '当前账号不支持修改本地登录密码。',
      invalid: '密码格式不符合要求（新密码需 12–72 UTF-8 字节且不少于 12 个字符，且不能与旧密码相同）。',
      conflict: '账号状态已变化，请刷新后重试。',
      unavailable: '暂时无法连接服务器确认改密结果，请稍后重试。',
    }
    return map[err.code]
  }
  return '暂时无法完成密码修改，请稍后重试。'
}

async function submitPasswordChange() {
  if (pwdBusy.value || !host.connected || isFederated.value) return
  pwdError.value = ''
  pwdSuccess.value = ''
  const cur = currentPassword.value
  const next = newPassword.value
  const confirm = confirmPassword.value
  const validationError = validatePasswordChangeInput(cur, next)
  if (validationError) {
    pwdError.value = validationError
    return
  }
  if (next !== confirm) {
    pwdError.value = '两次输入的新密码不一致。'
    return
  }
  const gen = ++pwdGeneration
  const signal = controller.signal
  pwdBusy.value = true
  try {
    await api.changePassword(cur, next, signal)
    if (gen !== pwdGeneration) return
    clearPasswordFields()
    pwdSuccess.value = '登录密码已更新。当前会话与有效 MCP Key 保持可用，其余设备上的浏览器登录会话已立即吊销。'
  } catch (err) {
    if (gen !== pwdGeneration || signal.aborted) return
    currentPassword.value = ''
    pwdError.value = mapPasswordError(err)
  } finally {
    if (gen === pwdGeneration) pwdBusy.value = false
  }
}

const logoutConfirm = ref(false)
const logoutBusy = ref(false)
const logoutError = ref('')

async function logout() {
  if (logoutBusy.value) return
  logoutBusy.value = true
  logoutError.value = ''
  clearPasswordFields()
  hostContentPreferences.disable('logout')
  try {
    const result = await request({ path: 'logout', method: 'POST' }, { realOnly: true })
    if (!result.ok && result.status !== 401) throw new Error('logout')
    host.setIdentity({})
    try {
      sessionStorage.removeItem('studio.operations')
    } catch {
      /* optional browser cache */
    }
    window.dispatchEvent(new CustomEvent('studio:logout'))
    logoutConfirm.value = false
    host.loginOpen = true
  } catch {
    logoutError.value = '退出未能确认，请重试。'
  } finally {
    logoutBusy.value = false
  }
}

function onVisibilityChange() {
  if (document.hidden) clearPasswordFields()
}

watch(
  () => [host.identity.user_id, host.identity.organization_id, host.identity.session_id, host.connected].join(':'),
  () => {
    resetPasswordState()
    logoutConfirm.value = false
    logoutError.value = ''
  },
)

document.addEventListener('visibilitychange', onVisibilityChange)
onBeforeUnmount(() => {
  resetPasswordState()
  document.removeEventListener('visibilitychange', onVisibilityChange)
})
</script>

<template>
  <div class="tab-stack">
    <section class="card" aria-labelledby="account-identity-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="account-identity-heading">个人账号信息</h2>
          <p>当前浏览器会话绑定的 Studio 工作区身份与角色权限。</p>
        </div>
        <span class="status-badge" :class="host.connected ? 'ok' : 'muted'">{{ loginStatus }}</span>
      </div>
      <div class="card-body">
        <div class="kv-grid">
          <div class="kv-box">
            <small>当前登录用户名</small>
            <strong>{{ host.displayName }}</strong>
          </div>
          <div class="kv-box">
            <small>所属工作区组织</small>
            <strong>{{ host.identity.organization_name || (host.connected ? '未配置组织' : '—') }}</strong>
          </div>
          <div class="kv-box">
            <small>组织角色</small>
            <strong>{{ host.connected ? (isAdmin ? '管理员 (Admin)' : '普通成员 (Member)') : '—' }}</strong>
          </div>
          <div class="kv-box">
            <small>身份认证方式</small>
            <strong>{{ !host.connected ? '—' : isFederated ? '联邦身份认证' : '本地账号密码' }}</strong>
          </div>
        </div>
      </div>
    </section>

    <section v-if="host.connected" class="card" aria-labelledby="account-password-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="account-password-heading">修改登录密码</h2>
          <p>更新本地登录密码后，除当前浏览器外的所有其他浏览器登录会话将立即失效；已签发的 MCP Key 不受影响。</p>
        </div>
      </div>
      <div class="card-body">
        <p v-if="isFederated" class="hint-banner" role="status">
          当前账号使用联邦身份认证，不托管本地口令；如需修改密码请前往外部身份提供方操作。
        </p>
        <form v-else id="password-change-form" @submit.prevent="submitPasswordChange">
          <div class="form-grid-3">
            <div class="field">
              <label for="current-password">当前密码</label>
              <input
                id="current-password"
                v-model="currentPassword"
                type="password"
                autocomplete="current-password"
                required
                :disabled="pwdBusy"
                placeholder="输入当前登录密码"
              />
            </div>
            <div class="field">
              <label for="new-password">新密码（12–72 字符）</label>
              <input
                id="new-password"
                v-model="newPassword"
                type="password"
                autocomplete="new-password"
                minlength="12"
                maxlength="72"
                required
                :disabled="pwdBusy"
                placeholder="至少 12 个字符"
              />
            </div>
            <div class="field">
              <label for="confirm-password">确认新密码</label>
              <input
                id="confirm-password"
                v-model="confirmPassword"
                type="password"
                autocomplete="new-password"
                minlength="12"
                maxlength="72"
                required
                :disabled="pwdBusy"
                placeholder="再次输入新密码"
              />
            </div>
          </div>
          <p v-if="pwdError" class="feedback-banner error" role="alert">{{ pwdError }}</p>
          <p v-if="pwdSuccess" class="feedback-banner ok" role="status">{{ pwdSuccess }}</p>
          <div class="form-actions">
            <button type="submit" class="btn primary" :disabled="pwdBusy">
              {{ pwdBusy ? '正在更新密码…' : '更新登录密码' }}
            </button>
          </div>
        </form>
      </div>
      <div class="card-foot">
        <span>安全策略：连续 5 次当前密码校验失败将触发 15 分钟账号保护锁定。</span>
      </div>
    </section>

    <section class="card" aria-labelledby="account-session-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="account-session-heading">当前浏览器会话</h2>
          <p>退出当前浏览器登录会话，并自动清理本机临时开启的 18+ 内容显示记录。</p>
        </div>
        <div>
          <button
            v-if="host.connected && !logoutConfirm"
            type="button"
            class="btn danger"
            @click="logoutConfirm = true; logoutError = ''"
          >
            退出登录
          </button>
          <button
            v-else-if="host.sessionStatus === 'error'"
            type="button"
            class="btn"
            @click="host.init()"
          >
            重试读取会话
          </button>
          <button
            v-else-if="!host.connected && !isLoading"
            type="button"
            class="btn primary"
            @click="host.loginOpen = true"
          >
            登录 Studio
          </button>
        </div>
      </div>
      <div v-if="logoutConfirm && host.connected" class="card-body">
        <div class="confirm-banner" aria-label="退出登录确认">
          <div>
            <strong>确认退出当前账号（{{ host.displayName }}）？</strong>
            <p>退出后需重新输入账号密码登录，本浏览器保存的 18+ 临时显示偏好将立即清除。</p>
            <p v-if="logoutError" class="error-inline" role="alert">{{ logoutError }}</p>
          </div>
          <div class="confirm-actions">
            <button type="button" class="btn" :disabled="logoutBusy" @click="logoutConfirm = false">取消</button>
            <button type="button" class="btn danger" :disabled="logoutBusy" @click="logout">
              {{ logoutBusy ? '正在退出…' : '确认退出' }}
            </button>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.tab-stack { display: flex; flex-direction: column; gap: 20px; }
.card { border-radius: 13px; background: var(--shell-panel); box-shadow: var(--vf-shadow-card); overflow: hidden; }
.card-head { padding: 16px 22px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; }
.card-head-copy h2 { margin: 0; font-size: 15px; font-weight: 650; }
.card-head-copy p { margin: 3px 0 0; font-size: 12.5px; color: var(--muted); }
.card-body { padding: 20px 22px; }
.card-foot { padding: 12px 22px; border-top: 0.5px solid var(--line, var(--vf-hairline-outer)); font-size: 12px; color: var(--muted); }
.kv-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; }
.kv-box { padding: 14px 16px; border-radius: 10px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-outer); }
.kv-box small { display: block; font-size: 11.5px; color: var(--muted); margin-bottom: 4px; }
.kv-box strong { display: block; font-size: 14px; font-weight: 640; overflow-wrap: anywhere; }
.status-badge { font-size: 11.5px; font-weight: 600; padding: 3px 10px; border-radius: 999px; }
.status-badge.ok { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.status-badge.muted { background: var(--shell-button); color: var(--muted); }
.form-grid-3 { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; align-items: end; }
.field label { display: block; font-size: 12px; font-weight: 600; margin-bottom: 6px; color: var(--ink); }
.field input { box-sizing: border-box; width: 100%; padding: 8.5px 11px; border-radius: 7.5px; border: 1px solid var(--line-strong, var(--vf-hairline-outer)); background: var(--panel); color: var(--ink); font-size: 13px; }
.form-actions { margin-top: 16px; display: flex; justify-content: flex-end; }
.hint-banner, .feedback-banner { margin: 14px 0 0; padding: 10px 14px; border-radius: 9px; font-size: 12.5px; background: var(--shell-button); color: var(--ink); }
.hint-banner { margin-top: 0; }
.feedback-banner.ok { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.feedback-banner.error { background: var(--danger-soft, rgba(201, 87, 67, .12)); color: var(--danger, #c95743); }
.confirm-banner { display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; padding: 14px 16px; border-radius: 10px; background: var(--shell-button); }
.confirm-banner strong { display: block; font-size: 13.5px; margin-bottom: 3px; }
.confirm-banner p { margin: 0; font-size: 12px; color: var(--muted); }
.error-inline { color: var(--danger, #c95743) !important; margin-top: 6px !important; }
.confirm-actions { display: flex; gap: 10px; }
.btn { border: 1px solid var(--line-strong, var(--vf-hairline-outer)); border-radius: 7px; padding: 7.5px 14px; font-size: 12.5px; font-weight: 550; background: transparent; color: var(--ink); white-space: nowrap; }
.btn:hover:not(:disabled) { background: var(--shell-button); }
.btn.primary { background: var(--accent); color: var(--button-ink, #fff); border-color: var(--accent); }
.btn.danger { color: var(--danger, #c95743); border-color: var(--danger, #c95743); }
.btn:disabled { opacity: 0.55; cursor: not-allowed; }
@media (max-width: 960px) {
  .kv-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .form-grid-3 { grid-template-columns: 1fr; }
}
@media (max-width: 600px) {
  .kv-grid { grid-template-columns: 1fr; }
}
</style>
