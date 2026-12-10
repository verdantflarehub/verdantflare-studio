<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import { request } from '../platform/client'
import { parseOAuthEntry } from '../platform/desktopOAuth'
import { createLocalMembersClient, LocalMemberError } from '../platform/localMembers'
import { isSettingsPath } from '../platform/settingsRoutes'

const hostStore = useHostStore()
const dialog = ref<HTMLDialogElement | null>(null)
const route = useRoute()
const businessOAuth = computed(() => isSettingsPath(route.path) && parseOAuthEntry(route.query).kind !== 'none')
const isWeb = new URLSearchParams(window.location.search).get('host') !== 'desktop'
const members = createLocalMembersClient()
let suppressedCloses = 0, generation = 0, controller = new AbortController()
const username = ref(''), password = ref(''), error = ref(''), pending = ref(false)
const activation = ref(false), activationCode = ref(''), confirmation = ref(''), notice = ref('')
function clearSecrets() { password.value='';activationCode.value='';confirmation.value='' }
function invalidate() { generation++;controller.abort();controller=new AbortController();clearSecrets();pending.value=false;error.value='';notice.value='' }
watch([() => hostStore.loginOpen && !businessOAuth.value, dialog], ([open, element]) => {
  if (!element) return
  if (open && !element.open) element.showModal()
  else if (!open && element.open) {
    if (businessOAuth.value) suppressedCloses++
    invalidate(); element.close()
  }
}, { flush: 'post' })
function onClose() {
  invalidate();activation.value=false
  if (suppressedCloses > 0) { suppressedCloses--; return }
  hostStore.loginOpen = false
}
function switchMode() { if(pending.value)return;invalidate();activation.value=!activation.value }
function visibility() { if(document.hidden){invalidate();dialog.value?.close()} }
document.addEventListener('visibilitychange',visibility)
onBeforeUnmount(()=>{invalidate();document.removeEventListener('visibilitychange',visibility)})
async function submit() {
  if (pending.value) return
  const current=generation,signal=controller.signal,loginName=username.value.trim(),loginPassword=password.value
  pending.value = true; error.value = '';notice.value=''
  let activated=false
  try {
    if(activation.value){
      if(!isWeb)return
      if(loginPassword!==confirmation.value){error.value='两次输入的密码不一致。';return}
      await members.activate(loginName,activationCode.value.trim(),loginPassword,signal)
      if(current!==generation||signal.aborted)return
      activated=true;activation.value=false;clearSecrets();notice.value='账号已激活，正在登录…'
    }
    const res = await request({ path: 'login', method: 'POST', body: { username: loginName, password: loginPassword } }, { realOnly: true, signal })
    if(current!==generation||signal.aborted)return
    if (!res.ok) {
      const data = await res.json().catch(() => ({}))
      if(current!==generation)return
      const labels: Record<string, string> = { ACCOUNT_LOCKED: '登录失败次数过多，请稍后再试', UNAUTHENTICATED: '用户名或密码不正确', SERVICE_UNAVAILABLE: '工作区暂时无法连接' }
      error.value = labels[data.code] || '暂时无法登录，请稍后重试'
      if(activated)notice.value='账号已激活，请使用刚设置的密码登录。'
      return
    }
    clearSecrets()
    await hostStore.init()
    if (!hostStore.connected) { if(current===generation)error.value='暂时无法恢复登录状态，请重试连接'; return }
    if(hostStore.identity.username?.toLowerCase()!==loginName.toLowerCase())return
    hostStore.loginOpen = false
    window.dispatchEvent(new CustomEvent('studio:login-success'))
  } catch(e) {
    if(current!==generation||signal.aborted)return
    if(e instanceof LocalMemberError)error.value=e.code==='activation'?'激活码不正确或已过期，请向管理员索取新码。':e.code==='invalid'?'密码至少需要 12 个字符，过长时请缩短后重试。':'暂时无法确认激活结果，请先尝试用新密码登录。'
    else error.value=activated?'账号已激活，暂时无法登录，请使用刚设置的密码重试。':'暂时无法连接工作区，请稍后重试。'
  } finally { if(current===generation)pending.value = false }
}
</script>

<template>
  <dialog ref="dialog" id="loginDialog" aria-labelledby="loginTitle" @close="onClose" @cancel="hostStore.loginOpen = false">
    <form id="loginForm" @submit.prevent="submit">
      <div class="login-brand-header">
        <div class="login-logo-badge">
          <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="#087e60" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <path d="M12 2L2 7l10 5 10-5-10-5z"></path>
            <path d="M2 17l10 5 10-5"></path>
            <path d="M2 12l10 5 10-5"></path>
          </svg>
        </div>
        <div>
          <span class="eyebrow">VERDANTFLARE STATION</span>
          <h2 id="loginTitle">{{ activation ? '激活 Studio 账号' : '登录 Studio' }}</h2>
        </div>
      </div>
      <p class="login-subtitle">{{ activation ? '使用管理员交给你的激活信息，设置自己的密码。' : '登录自己的创作工作区，使用团队分配的权限。' }}</p>
      
      <div class="form-group">
        <label for="loginUsername">用户名</label>
        <div class="input-wrap">
          <input v-model="username" id="loginUsername" name="username" autocomplete="username" required maxlength="64" :disabled="pending" placeholder="输入用户名">
        </div>
      </div>

      <div v-if="activation" class="form-group">
        <label for="activationCode">激活码</label>
        <div class="input-wrap"><input v-model="activationCode" id="activationCode" autocomplete="off" spellcheck="false" required :disabled="pending"></div>
      </div>
      <div class="form-group">
        <label for="loginPassword">{{ activation ? '设置密码' : '访问密码' }}</label>
        <div class="input-wrap">
          <input v-model="password" id="loginPassword" name="password" type="password" :autocomplete="activation ? 'new-password' : 'current-password'" :minlength="activation ? 12 : undefined" :maxlength="activation ? 72 : undefined" required :disabled="pending" :placeholder="activation ? '至少 12 个字符' : '输入访问密码'">
        </div>
      </div>

      <div v-if="activation" class="form-group">
        <label for="activationConfirmation">确认密码</label>
        <div class="input-wrap"><input v-model="confirmation" id="activationConfirmation" type="password" autocomplete="new-password" required :disabled="pending"></div>
      </div>
      <p v-if="notice" role="status">{{ notice }}</p>
      <p id="loginError" role="alert">{{ error }}</p>
      <button v-if="hostStore.sessionStatus === 'error'" class="btn" type="button" @click="hostStore.init()">重试连接</button>

      <button class="btn primary submit-btn" type="submit" :disabled="pending">
        <span>{{ pending ? (activation ? '正在激活…' : '正在连接…') : activation ? '激活并登录' : '连接并进入工作区' }}</span>
        <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
          <polyline points="9 18 15 12 9 6"></polyline>
        </svg>
      </button>
      <button v-if="isWeb" class="btn activation-mode" type="button" :disabled="pending" @click="switchMode">{{ activation ? '已有账号？返回登录' : '首次使用？激活账号' }}</button>
      <p v-else class="login-subtitle">新成员请先在 Studio 网页中激活账号。</p>
    </form>
  </dialog>
</template>

<style scoped>
.activation-mode { margin-top: 14px; width:100%; }
</style>
