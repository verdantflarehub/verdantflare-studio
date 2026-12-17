<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import { createDesktopOAuthClient, DesktopOAuthConsent, parseOAuthEntry } from '../platform/desktopOAuth'
import type { ConsentState } from '../platform/desktopOAuth'
import { DesktopOAuthRecovery } from '../platform/desktopOAuthRecovery'
import type { RecoveryState } from '../platform/desktopOAuthRecovery'
import { isSettingsPath } from '../platform/settingsRoutes'

import SiteOAuthConsent from './SiteOAuthConsent.vue'
import {siteRequest} from '../platform/siteOAuth'
const siteID=computed(()=>route.path==='/settings/clients'?siteRequest(route.query):'')
const route = useRoute(), router = useRouter(), host = useHostStore()
const dialog = ref<HTMLDialogElement>()
const state = ref<ConsentState>({ kind: 'idle' })
const recoveryState = ref<Readonly<RecoveryState>>({ kind: 'idle', items: [], retryAfterSeconds: 0, canCheckKnown: false })
const showRecovery = computed(() => recoveryState.value.kind !== 'idle')
const client = createDesktopOAuthClient()
let mounted = false, hidden = false, programmaticCloses = 0
let previousFocus: HTMLElement | null = null
let submittedForm: HTMLFormElement | undefined
const messages: Record<Exclude<ConsentState['kind'], 'ready' | 'idle' | 'closed'>, [string, string]> = {
  loading: ['正在读取授权请求', '正在核对当前业务身份和本次请求，尚未提交授权决定。'],
  login: ['请先登录业务身份', '登录后会重新核对本次请求的身份与目标。管理员会话不会自动转换为业务身份。'],
  loginPending: ['等待业务登录', '将通过已登记的身份提供方继续。登录完成后重新核对原请求。'],
  pending: ['正在提交授权决定', '正在核实本次请求并提交决定。关闭窗口不会取消已提交的请求，连接尚未确认就绪。'],
  expired: ['授权请求已过期', '请从原智能体重新发起授权。已安装技能与原任务保持不变。'],
  denied: ['无法确认此授权', '当前身份或目标与本次连接不一致。请返回原智能体核对；必要时联系组织管理员检查身份关联及业务授权。'],
  unavailable: ['暂时无法核实身份', '暂时无法读取本次授权请求。请返回原智能体核对连接状态，恢复后重新开始。'],
  invalid: ['授权入口无效', '请返回原智能体重新开始。此入口不会发起授权或登录。'],
  unconfirmed: ['本次授权结果尚未确认', '可以检查本浏览器保留的原请求。检查不会重新登录、提交授权决定或创建任务，也不能据此判断是否已经授权。'],
}
const recoveryMessages: Record<string, [string, string]> = {
  checking: ['正在检查原请求', '正在核对本浏览器的原关联，请稍候。连接结果尚未确认。'],
  choices: ['选择要恢复的原请求', '这些请求来自当前浏览器。请逐项核对；不会自动选择或批量处理。'],
  empty: ['未找到可恢复的原请求', '请回到发起登录的浏览器或原智能体核对状态。此处不会新建请求，也不能判断是否已经授权。'],
  cookieblocked: ['登录结果尚未确认', '尚未确认浏览器收到登录凭据。可重新核对，或在安全窗口结束后恢复同一原请求。'],
  wait: ['请等待后重新检查', '原请求仍受安全窗口保护。等待结束后请重新检查；到时不代表连接或清理已经完成。'],
  processing: ['正在安全恢复原请求', '正在核对并清理所选未确认的登录。关闭窗口不会取消已提交的恢复操作。'],
  cleared: ['原登录已清理', '仅清理了所选登录事务，尚未授权或验证连接。原请求仍有效时才可继续，否则请返回原智能体。'],
  unavailable: ['暂时无法恢复原请求', '尚未确认清理结果。请稍后检查同一原请求，不要重复登录。'],
  terminal: ['原请求已无法继续', '请回到原智能体核对状态，必要时重新发起。此处不会创建新请求或撤销已有授权。'],
}
const message = computed(() => showRecovery.value ? recoveryMessages[recoveryState.value.kind] ?? ['', ''] : state.value.kind === 'ready' ? ['允许此连接访问 VF？', '']
  : messages[state.value.kind as keyof typeof messages] ?? ['', ''])
const busy = computed(() => showRecovery.value ? ['checking', 'processing'].includes(recoveryState.value.kind) : ['loading', 'loginPending', 'pending'].includes(state.value.kind))
const flow = new DesktopOAuthConsent(client, {
  changed: value => { state.value = value },
  delivered: requestId => {
    // The coordinator has already discarded intentId before this route update.
    const targetPath = isSettingsPath(route.path) && route.path !== '/settings' ? route.path : '/settings/account'
    void router.replace({ path: targetPath, query: { oauth_request: requestId } }).catch(() => flow.invalidate())
  },
  navigate: location => { window.location.assign(location) },
  submit: (path, fields) => {
    // Real top-level navigation owns the callback. No fetch, iframe or popup.
    if (!mounted || hidden || window.top !== window.self || window.location.protocol !== 'https:') throw new Error('OAUTH_NAVIGATION_UNAVAILABLE')
    const form = document.createElement('form')
    form.method = 'POST'; form.action = path; form.enctype = 'application/x-www-form-urlencoded'
    form.acceptCharset = 'UTF-8'; form.target = '_self'; form.hidden = true
    for (const [name, value] of Object.entries(fields)) {
      const input = document.createElement('input'); input.type = 'hidden'; input.name = name; input.value = value; form.append(input)
    }
    submittedForm = form; document.body.append(form)
    try { HTMLFormElement.prototype.submit.call(form) }
    catch { clearForm(); throw new Error('OAUTH_NAVIGATION_UNAVAILABLE') }
  },
})

const recovery = new DesktopOAuthRecovery(client, {
  changed: value => { recoveryState.value = value },
  resume: (requestId, allowLogin) => { void flow.load({ kind: 'request', requestId }, { force: true, allowLogin }) },
})
const phaseText = { cancel: '原登录尚未完成或已失效', wait: '正在等待安全恢复', recover: '可安全恢复原登录', confirm: '登录结果未确认', terminal: '原请求已无法继续' }
function requestTime(value: string) { return new Date(value).toLocaleString() }

function clearForm() {
  if (!submittedForm) return
  submittedForm.querySelectorAll('input').forEach(input => { input.value = '' })
  submittedForm.remove(); submittedForm = undefined
}
function hideDialog() {
  if (dialog.value?.open) { programmaticCloses++; dialog.value.close() }
}
function restoreFocus() {
  if (document.querySelector('dialog[open]')) return
  const active = document.activeElement
  if (active && active !== document.body && !dialog.value?.contains(active)) return
  const target = previousFocus?.isConnected ? previousFocus : document.querySelector<HTMLElement>('.settings-main h1')
  if (target) { if (!target.hasAttribute('tabindex') && target.tagName === 'H1') target.tabIndex = -1; target.focus({ preventScroll: true }) }
}
function dismiss() { recovery.close(); flow.close(); hideDialog(); restoreFocus() }
function onClose() {
  if (programmaticCloses > 0) { programmaticCloses--; return }
  recovery.close(); flow.close(); restoreFocus()
}
async function syncDialog() {
  await nextTick()
  const element = dialog.value
  if (!mounted || hidden || !element) return
  if (!showRecovery.value && ['idle', 'closed'].includes(state.value.kind)) { hideDialog(); return }
  if (element.open) return
  // A delayed model never takes focus from a newer host modal.
  if (document.querySelector('dialog[open]')) { recovery.close(); flow.close(); return }
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  element.showModal()
  element.querySelector<HTMLButtonElement>('[data-oauth-close]')?.focus()
}
function loadRoute() {
  clearForm()
  const entry = parseOAuthEntry(route.query)
  recovery.reset(entry.kind === 'request' ? entry.requestId : undefined)
  if (entry.kind !== 'none' && (window.top !== window.self || window.location.protocol !== 'https:')) {
    void flow.load({ kind: 'invalid' }); return
  }
  void flow.load(entry)
}
function onPageHide() { hidden = true; recovery.close(); flow.invalidate(); clearForm(); hideDialog() }
function onPageShow(event: PageTransitionEvent) {
  hidden = false
  if (event.persisted) { flow.invalidate(); clearForm(); void syncDialog() }
}
function onContextChanged() { recovery.close(); flow.close(); clearForm(); hideDialog() }

watch(state, () => { void syncDialog() }, { flush: 'post' })
watch(recoveryState, () => { void syncDialog() }, { flush: 'post' })
watch(() => route.fullPath, () => { if (mounted) loadRoute() })
watch(() => [host.identity.user_id, host.identity.username, host.identity.organization_id], (_next, previous) => {
  // Administrator hydration is not evidence of a business login. Later changes
  // invalidate a displayed/pending flow rather than adapting its subject.
  if (previous.some(Boolean)) onContextChanged()
})
onMounted(() => {
  mounted = true; loadRoute()
  window.addEventListener('pagehide', onPageHide); window.addEventListener('pageshow', onPageShow)
  window.addEventListener('studio:logout', onContextChanged)
})
onBeforeUnmount(() => {
  mounted = false; recovery.dispose(); flow.dispose(); clearForm(); hideDialog()
  window.removeEventListener('pagehide', onPageHide); window.removeEventListener('pageshow', onPageShow)
  window.removeEventListener('studio:logout', onContextChanged)
})
</script>

<template>
  <SiteOAuthConsent v-if="siteID" :request-id="siteID" />
  <Teleport to="body">
    <dialog ref="dialog" class="desktop-oauth-dialog" aria-labelledby="desktop-oauth-title" aria-describedby="desktop-oauth-description" @cancel.prevent="dismiss" @close="onClose">
      <div class="oauth-head">
        <h2 id="desktop-oauth-title">{{ message[0] }}</h2>
        <button type="button" class="oauth-button small" data-oauth-close aria-label="关闭授权确认" @click="dismiss">关闭</button>
      </div>
      <template v-if="showRecovery">
        <p id="desktop-oauth-description" :role="busy ? 'status' : 'alert'" :aria-busy="busy">{{ message[1] }}</p>
        <div v-if="recoveryState.kind === 'choices'" class="oauth-recovery-items">
          <section v-for="(item, index) in recoveryState.items" :key="item.intent_id" class="oauth-recovery-item">
            <p><strong>原请求{{ index + 1 }}</strong> · <time :datetime="item.created_at">{{ requestTime(item.created_at) }}</time></p>
            <p>{{ phaseText[item.phase] }}</p>
            <div class="oauth-actions">
              <button v-if="item.phase === 'confirm'" type="button" class="oauth-button" :aria-label="`核对登录结果：原请求${index + 1}`" @click="recovery.confirm(item.intent_id)">核对登录结果</button>
              <button v-if="item.phase === 'cancel' || item.phase === 'recover' || (item.phase === 'confirm' && item.retry_after_seconds === 0)" type="button" class="oauth-button" :aria-label="`安全处理：原请求${index + 1}`" @click="recovery.cleanup(item.intent_id)">{{ item.phase === 'cancel' ? '取消原登录' : '安全恢复原请求' }}</button>
              <button v-if="item.phase === 'wait'" type="button" class="oauth-button" :aria-label="`等待后检查：原请求${index + 1}`" @click="recovery.wait(item.intent_id)">等待后重新检查</button>
            </div>
          </section>
        </div>
        <p v-if="recoveryState.selectedIndex">当前选择：原请求{{ recoveryState.selectedIndex }}</p>
        <div class="oauth-actions">
          <button type="button" class="oauth-button" @click="dismiss">关闭</button>
          <button v-if="['empty', 'unavailable'].includes(recoveryState.kind)" type="button" class="oauth-button primary" @click="recovery.check()">检查原请求</button>
          <button v-if="recoveryState.kind === 'empty' && recoveryState.canCheckKnown" type="button" class="oauth-button" @click="recovery.checkKnown()">核对原授权请求</button>
          <button v-if="recoveryState.kind === 'wait' || (recoveryState.kind === 'cookieblocked' && recoveryState.selected?.retry_after_seconds)" type="button" class="oauth-button" :disabled="recoveryState.retryAfterSeconds > 0" @click="recovery.check()">{{ recoveryState.retryAfterSeconds > 0 ? '等待后重新检查' : '重新检查' }}</button>
          <button v-if="recoveryState.kind === 'cookieblocked' && recoveryState.selected" type="button" class="oauth-button" @click="recovery.confirm(recoveryState.selected.intent_id)">核对登录结果</button>
          <button v-if="recoveryState.kind === 'cookieblocked' && recoveryState.selected && recoveryState.selected.retry_after_seconds === 0" type="button" class="oauth-button primary" @click="recovery.cleanup(recoveryState.selected.intent_id)">安全恢复原请求</button>
          <button v-if="recoveryState.kind === 'cleared' && recoveryState.selected?.oauth_request" type="button" class="oauth-button primary" @click="recovery.continueOriginal()">继续原授权请求</button>
        </div>
      </template>
      <template v-else-if="state.kind === 'ready' && state.display">
        <div id="desktop-oauth-description" class="oauth-description">
          <p>业务成员：<strong>{{ state.display.subject }}</strong> · {{ state.display.organization }}</p>
          <p>目标：<strong>{{ state.display.target }}</strong></p>
          <p>客户端自报名称：<strong>{{ state.display.client }}</strong> <span class="oauth-unverified">未验证</span></p>
          <p>允许此连接使用你已有的权限：</p>
          <ul><li>读取和保存已授权项目、素材</li><li>调用已授权的创作工具</li></ul>
          <p>具体业务权限仍由 VF 核实，不包含管理渠道、应用或组织的权限。</p>
        </div>
        <div class="oauth-actions">
          <button type="button" class="oauth-button" @click="flow.decide('deny')">拒绝并返回</button>
          <button type="button" class="oauth-button primary" @click="flow.decide('allow')">允许此连接</button>
        </div>
      </template>
      <template v-else>
        <p id="desktop-oauth-description" :role="busy ? 'status' : 'alert'" :aria-busy="busy">{{ message[1] }}</p>
        <div class="oauth-actions">
          <button type="button" class="oauth-button" @click="dismiss">关闭</button>
          <button v-if="state.kind === 'unconfirmed'" type="button" class="oauth-button primary" @click="recovery.check()">检查原请求</button>
          <button v-if="state.kind === 'login'" type="button" class="oauth-button primary" @click="flow.login()">继续登录</button>
        </div>
      </template>
    </dialog>
  </Teleport>
</template>

<style scoped>
.desktop-oauth-dialog { box-sizing: border-box; width: min(500px, calc(100vw - 32px)); padding: 26px; border: 0; border-radius: 14px; background: var(--panel); color: var(--ink); box-shadow: var(--vf-shadow-modal, var(--vf-shadow-popover)); }
.desktop-oauth-dialog::backdrop { background: rgba(17, 19, 16, .36); backdrop-filter: blur(3px); }
.oauth-head { display: flex; justify-content: space-between; align-items: center; gap: 20px; margin-bottom: 14px; }
.oauth-head h2 { margin: 0; font-size: 19px; font-weight: 650; }
.desktop-oauth-dialog p, .desktop-oauth-dialog ul { margin: 8px 0; line-height: 1.65; font-size: 13px; color: var(--muted); overflow-wrap: anywhere; }
.desktop-oauth-dialog strong { color: var(--ink); }
.oauth-unverified { padding: 2px 6px; border: 1px solid var(--line); border-radius: 5px; font-size: 11px; }
.oauth-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 10px; margin-top: 22px; }
.oauth-recovery-items { display: grid; gap: 10px; margin-top: 16px; }
.oauth-recovery-item { padding: 12px; border: 1px solid var(--line); border-radius: 8px; }
.oauth-recovery-item .oauth-actions { margin-top: 10px; }
.oauth-button { border: 1px solid var(--line-strong, var(--vf-hairline-outer)); border-radius: 7px; padding: 7px 14px; font-size: 12px; font-weight: 550; background: transparent; color: var(--ink); cursor: pointer; }
.oauth-button:hover { background: var(--shell-button); }
.oauth-button:focus-visible { outline: 2px solid var(--accent); outline-offset: 3px; }
.oauth-button.primary { background: var(--accent); color: var(--button-ink, #fff); border-color: var(--accent); }
.oauth-button.small { padding: 5px 10px; }
</style>
