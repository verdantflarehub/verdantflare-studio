<script setup lang="ts">
import { computed, nextTick, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import { createDesktopOAuthClient, OAuthFlowError, parseNativeReturn, validateProof } from '../platform/desktopOAuth'
import { createDesktopConnectionsClient, DesktopConnectionError } from '../platform/desktopConnections'
import type { BrowserProof } from '../platform/desktopOAuth'
import { createNativeConnectionClient } from '../platform/nativeDesktopConnection'
import type { ConnectionDetail, ConnectionFailure, ConnectionTarget } from '../platform/desktopConnections'
import { isSettingsPath } from '../platform/settingsRoutes'

const route = useRoute(), router = useRouter(), host = useHostStore(), browser = createDesktopOAuthClient()
const phase = ref<'loading' | 'ready' | 'copying' | 'copied' | 'manual' | 'error' | 'hidden' | 'creating' | 'returning' | 'recover' | 'restart'>('loading')
const targets = ref<readonly ConnectionTarget[]>([]), cursor = ref(''), picked = ref('')
const detail = ref<ConnectionDetail | null>(null), prompt = ref(''), failure = ref<ConnectionFailure>('unavailable')
const helpOpen = ref(false), promptElement = ref<HTMLElement>()
let cachedProof: BrowserProof | undefined
let loginAttempted = false
let nativePending = '', nativeIntent = '', internalRoute = false, addressPrepared = false
let nativeLogin: { intent_id: string; state: string; expires_at: string } | undefined
let active = false, generation = 0, request: AbortController | undefined
let context: ConnectionTarget | undefined, lastID = '', cursors = new Set<string>()
const busy = computed(() => ['loading', 'copying', 'creating', 'returning'].includes(phase.value))
const choose = computed(() => targets.value.length > 1 || cursor.value !== '')
// Rendering one named candidate does not select it or identify the local device.
// The button click is the user's explicit choice of the candidate on the card.
const candidate = computed(() => targets.value.find(t => t.connection_id === picked.value)
  ?? (!choose.value && targets.value.length === 1 ? targets.value[0] : undefined))
const notices: Record<ConnectionFailure, string> = {
  login: '请回到原 VF 页面完成本人登录，再连接 WorkBuddy。',
  denied: '当前身份无法使用此连接，请联系组织管理员检查关联与权限。',
  missing: '连接暂未就绪，请稍后重试。',
  changed: '连接或账号信息已变化，请重新读取。',
  expired: '原连接请求已过期，请重新开始。',
  exists: '连接已存在，请重新读取并复用。',
  unavailable: '暂时无法读取连接，请重试。',
}
const notice = computed(() => {
  if (phase.value === 'error') return notices[failure.value]
  if (phase.value === 'creating') return '正在准备连接…'
  if (phase.value === 'returning') return '正在继续原连接…'
  if (phase.value === 'recover') return '暂未收到结果，请继续原连接。'
  if (phase.value === 'restart') return '原连接请求已过期，请重新开始。'
  if (addressPrepared) return '连接地址已准备，请复制到 WorkBuddy，再按提示授权。'
  if (phase.value === 'loading') return '正在准备连接…'
  if (phase.value === 'copying') return '正在准备接入指令…'
  if (phase.value === 'copied') return '已复制，到 WorkBuddy 粘贴发送，再按提示确认授权。'
  if (phase.value === 'manual') return '请使用系统复制命令复制已选中的指令，到 WorkBuddy 粘贴发送。'
  if (phase.value === 'hidden') return '请重新读取当前连接。'
  if (!targets.value.length && !cursor.value) return '首次使用也可直接连接，技能稍后从 VF Center 获取。'
  return choose.value && !picked.value ? '选择设备后即可连接。' : '点击下方按钮，复制后到 WorkBuddy 粘贴发送。'
})
const checks = { installed: '技能安装', loaded: '宿主加载', connected: 'MCP 连接', capabilities_ready: '业务能力' }
const statuses = { pending: '待验证', reported_unverified: '收到本机报告，待核验', expired: '已过期', invalidated: '需重新验证' }

function sameContext(a: ConnectionTarget, b: ConnectionTarget) {
  return a.station_id === b.station_id && a.organization_id === b.organization_id
    && a.owner_user_id === b.owner_user_id && a.environment_ref === b.environment_ref
}
function sameTarget(a: ConnectionTarget, b: ConnectionTarget) {
  return sameContext(a, b) && (['connection_id', 'device_id', 'host_product_id', 'scope_id', 'release_id',
    'manifest_sha256', 'connection_mode', 'native_preparation_id', 'intent_id', 'revision', 'authorization_epoch', 'label'] as const).every(key => a[key] === b[key])
}
function showing() { return active && !document.hidden && isSettingsPath(route.path) }
function invalidate() {
  generation++; request?.abort(); request = undefined
  detail.value = null; prompt.value = ''; helpOpen.value = false; addressPrepared = false
}
function clearTargets() {
  targets.value = []; cursor.value = ''; picked.value = ''; context = undefined; lastID = ''; cursors = new Set()
}
function fail(error: unknown) {
  detail.value = null; prompt.value = ''; helpOpen.value = false; clearTargets()
  nativePending = ''; nativeIntent = ''; nativeLogin = undefined; loginAttempted = false
  failure.value = error instanceof DesktopConnectionError ? error.code : 'unavailable'; phase.value = 'error'
}
function client() {
  if (window.top !== window.self || window.location.protocol !== 'https:') throw new DesktopConnectionError('unavailable')
  return createDesktopConnectionsClient(window.location.origin, globalThis.fetch, Date.now, 2)
}
async function proofFor(signal: AbortSignal) {
  if (cachedProof) { try { return validateProof(cachedProof) } catch { cachedProof = undefined } }
  const value = await browser.csrf(signal)
  if (!signal.aborted) cachedProof = value
  return value
}
async function load(append = false) {
  if (!showing()) return
  const incoming = parseNativeReturn(route.query)
  if (!append && incoming.kind === 'request') {
    if (phase.value === 'returning') return
    nativePending = incoming.preparationId; nativeIntent = incoming.intentId; phase.value = 'ready'
    await createNative(false); return
  }
  if (incoming.kind === 'invalid') { fail(new DesktopConnectionError('changed')); return }
  const after = append ? cursor.value : ''
  if (append && !after) return
  invalidate(); const version = generation, abort = request = new AbortController()
  if (!append) clearTargets()
  picked.value = ''; phase.value = 'loading'
  try {
    const connections = client(), proof = await proofFor(abort.signal)
    if (version !== generation || !showing()) return
    const page = await connections.list(proof, abort.signal, after)
    if (version !== generation || !showing()) return
    if (page.items.some(t => context && !sameContext(context, t))
      || (page.items.length && lastID && page.items[0].connection_id <= lastID)
      || (page.next_cursor && (page.next_cursor === after || cursors.has(page.next_cursor)))) throw new DesktopConnectionError('changed')
    if (!context && page.items.length) context = page.items[0]
    if (page.items.length) lastID = page.items.at(-1)!.connection_id
    if (after) cursors.add(after)
    targets.value = [...targets.value, ...page.items.filter(t => t.host_product_id === 'workbuddy')]
    cursor.value = page.next_cursor; phase.value = 'ready'
  } catch (error) { if (version === generation && showing()) {
    if (error instanceof DesktopConnectionError && error.code === 'login') { clearTargets(); phase.value = 'ready' }
    else fail(error)
  } }
}
function selectTarget() { invalidate(); phase.value = 'ready' }
async function connect() {
  if (!showing() || busy.value || phase.value === 'error') return
  const expected = candidate.value
  if (!expected) return
  invalidate(); const version = generation, abort = request = new AbortController()
  phase.value = 'copying'
  const current = () => version === generation && showing() && candidate.value?.connection_id === expected.connection_id
  try {
    const connections = client(), proof = await proofFor(abort.signal)
    if (!current()) return
    const value = await connections.detail(expected.connection_id, proof, abort.signal)
    if (!current()) return
    if (!sameTarget(expected, value)) throw new DesktopConnectionError('changed')
    detail.value = value
    await copyConnection(value, current)
  } catch (error) { if (current()) fail(error) }
}
async function copyConnection(value: ConnectionDetail, current: () => boolean) {
  const text = '请在当前用户的 WorkBuddy 添加或复用 VF Station 连接 ' + value.mcp_resource
      + '，通过原生授权核对本人和组织，完成初始化并执行一次权限内只读项目查询，报告结果。'
      + '如果无法自动添加，请说明如何在自定义 MCP 中填写此地址。不要索要 Token 或密码，不要修改其他连接或私有信任记录。'
    prompt.value = text
    try {
      await navigator.clipboard.writeText(text)
      if (current()) phase.value = 'copied'
    } catch {
      if (!current()) return
      phase.value = 'manual'; helpOpen.value = true
      await nextTick()
      if (!current() || !promptElement.value) return
      promptElement.value.focus()
      window.getSelection()?.selectAllChildren(promptElement.value)
    }
}
async function createNative(copyAfter = true) {
  if (!showing() || busy.value) return
  invalidate(); const version = generation, abort = request = new AbortController()
  const current = () => version === generation && showing() && !abort.signal.aborted
  phase.value = nativeIntent ? 'returning' : 'creating'
  try {
    const connections = client(), native = createNativeConnectionClient(window.location.origin)
    let proof = await proofFor(abort.signal)
    if (!current()) return
    if (!nativePending) {
      const prepared = await native.prepare(proof, abort.signal)
      if (!current()) return
      nativePending = prepared.preparation_id
    }
    if (nativeIntent) {
      // A lost acknowledgement may have already cleared the original Flow
      // Cookie. Only server Create can accept the completed original flow.
      try { await browser.delivery(nativeIntent, proof, abort.signal) } catch { /* authoritative create below */ }
      if (!current()) return
    }
    const navigateLogin = async () => {
      if (!nativeLogin) {
        if (loginAttempted) throw new DesktopConnectionError('changed')
        if (!browser.prepareNative) throw new DesktopConnectionError('unavailable')
        proof = await proofFor(abort.signal)
        if (!current()) return
        loginAttempted = true
        nativeLogin = await browser.prepareNative(nativePending, proof, abort.signal)
      }
      if (!current()) return
      const location = await browser.start(nativeLogin, proof, abort.signal)
      if (current()) window.location.assign(location)
    }
    if (nativeLogin && !nativeIntent) { await navigateLogin(); return }
    let created
    try { created = await native.create(nativePending, proof, abort.signal) }
    catch (error) {
      if (current() && error instanceof DesktopConnectionError && error.code === 'login' && !nativeIntent) {
        await navigateLogin(); return
      }
      throw error
    }
    if (!current()) return
    const value = await connections.detail(created.connection_id, proof, abort.signal)
    if (!current()) return
    for (const key of Object.keys(created) as Array<keyof typeof created>) {
      if (created[key] !== value[key]) throw new DesktopConnectionError('changed')
    }
    clearTargets(); targets.value = [value]; picked.value = value.connection_id; context = value; detail.value = value
    nativePending = ''; nativeIntent = ''; nativeLogin = undefined; loginAttempted = false
    if (parseNativeReturn(route.query).kind === 'request') {
      internalRoute = true
      const targetPath = isSettingsPath(route.path) && route.path !== '/settings' ? route.path : '/settings/clients'
      try { await router.replace({ path: targetPath, query: {} }) } finally { internalRoute = false }
      if (!current()) return
    }
    if (copyAfter) { phase.value = 'copying'; await copyConnection(value, current) }
    else { addressPrepared = true; phase.value = 'ready' }
  } catch (error) {
    if (!current()) return
    if (error instanceof OAuthFlowError) error = new DesktopConnectionError(error.code)
    if (error instanceof DesktopConnectionError && error.code === 'expired') {
      nativePending = ''; nativeIntent = ''; nativeLogin = undefined; loginAttempted = false; clearTargets(); phase.value = 'restart'
    } else if (nativePending && !(error instanceof DesktopConnectionError && ['denied', 'changed', 'login', 'exists'].includes(error.code))) {
      detail.value = null; prompt.value = ''; phase.value = 'recover'
    } else fail(error)
  }
}
function primaryAction() {
  if (phase.value === 'recover' || phase.value === 'restart' || (!candidate.value && !cursor.value)) void createNative()
  else void connect()
}
function hide() { cachedProof = undefined; invalidate(); clearTargets(); nativePending = ''; nativeIntent = ''; nativeLogin = undefined; loginAttempted = false; phase.value = 'hidden' }
function visibility() { if (document.hidden) hide(); else void load() }
function showPage() { if (showing() && !busy.value) void load() }
function contextChanged() {
  hide(); failure.value = 'changed'; phase.value = 'error'
}
function loggedOut() { hide(); failure.value = 'login'; phase.value = 'error' }
function activate() {
  if (active) return
  active = true
  document.addEventListener('visibilitychange', visibility)
  window.addEventListener('pagehide', hide); window.addEventListener('pageshow', showPage)
  window.addEventListener('studio:logout', loggedOut)
  void load()
}
function deactivate() {
  active = false; hide()
  document.removeEventListener('visibilitychange', visibility)
  window.removeEventListener('pagehide', hide); window.removeEventListener('pageshow', showPage)
  window.removeEventListener('studio:logout', loggedOut)
}
watch(() => route.fullPath, () => { if (internalRoute) return; if (isSettingsPath(route.path)) void load(); else hide() })
watch(() => [host.identity.user_id, host.identity.organization_id, host.identity.station_id, host.identity.session_id], (_next, previous) => {
  // Administrator hydration never supplies or establishes a business identity.
  if (previous.some(Boolean)) contextChanged()
})
onMounted(activate); onActivated(activate); onDeactivated(deactivate); onBeforeUnmount(deactivate)
</script>

<template>
  <section class="workbuddy-card" aria-labelledby="workbuddy-connection-title" :data-workbuddy-state="phase">
    <header id="workbuddy-connection-title">桌面智能体连接</header>
    <div class="workbuddy-body">
      <h2>WorkBuddy</h2>
      <p>连接后，在 WorkBuddy 中使用 VF 创作工具。</p>
      <p v-if="candidate">将连接：{{ candidate.label || 'WorkBuddy 连接' }} · {{ candidate.environment_ref }}</p>
      <label v-if="choose" class="workbuddy-device">要连接哪台设备？
        <select v-model="picked" :disabled="busy" @change="selectTarget">
          <option value="">请选择设备</option>
          <option v-for="item in targets" :key="item.connection_id" :value="item.connection_id">
            {{ item.label || 'WorkBuddy 连接' }} · 设备 {{ item.device_id.slice(-6) }}
          </option>
        </select>
      </label>
      <p role="status" :aria-busy="busy">{{ notice }}</p>
      <button v-if="phase === 'error' && !['login', 'denied'].includes(failure)" class="button primary" @click="load()">重试</button>
      <button v-else-if="phase !== 'error'" class="button primary" :disabled="busy || (choose && !picked)" @click="primaryAction">
        {{ phase === 'recover' ? '继续原连接' : phase === 'restart' ? '重新开始' : busy ? '正在准备…' : ['copied', 'manual'].includes(phase) ? '再次复制' : '连接 WorkBuddy' }}
      </button>
      <button v-if="cursor && phase !== 'error'" class="button workbuddy-more" :disabled="busy" @click="load(true)">更多设备</button>
      <details :open="helpOpen" @toggle="helpOpen = ($event.target as HTMLDetailsElement).open">
        <summary>连接帮助与详情</summary>
        <p>点击按钮会复制指令。若 WorkBuddy 不能自动添加，请在其“自定义 MCP”中填写下方信息，按原生提示授权。</p>
        <p>名称：VF · 传输：Streamable HTTP</p>
        <p v-if="detail" class="workbuddy-resource">服务地址：{{ detail.mcp_resource }}</p>
        <p v-else>读取连接后显示服务地址。</p>
        <p v-if="prompt" ref="promptElement" class="workbuddy-prompt" tabindex="0">{{ prompt }}</p>
        <p>复制及授权确认不代表连接已验证。技能从 VF Center 获取。</p>
        <ul v-if="detail">
          <li v-for="check in detail.checks" :key="check.kind">{{ checks[check.kind as keyof typeof checks] }}：{{ statuses[check.status] }}</li>
        </ul>
      </details>
    </div>
  </section>
</template>

<style scoped>
.workbuddy-card { margin-bottom: 20px; max-width: 760px; border-radius: 12px; background: var(--shell-panel); box-shadow: var(--vf-shadow-card); overflow: hidden; }
.workbuddy-card > header { padding: 14px 20px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); font-size: 13px; font-weight: 650; }
.workbuddy-body { padding: 20px; }
h2 { margin: 0 0 8px; font-size: 14px; font-weight: 650; }
p, li { font-size: 12px; line-height: 1.65; color: var(--muted); }
p { margin: 5px 0 12px; }
details { margin-top: 16px; font-size: 12px; color: var(--muted); }
summary { cursor: pointer; }
details p:first-of-type { margin-top: 12px; }
.workbuddy-resource, .workbuddy-prompt { overflow-wrap: anywhere; }
.workbuddy-device { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 12px; }
select { max-width: 100%; padding: 6px 8px; border: 1px solid var(--line, var(--vf-hairline-outer)); border-radius: 6px; background: var(--shell-panel); color: var(--ink); }
.button { border: 1px solid var(--line-strong, var(--vf-hairline-outer)); border-radius: 7px; padding: 7px 14px; font-size: 12px; font-weight: 550; background: transparent; color: var(--ink); }
.button:hover { background: var(--shell-button); }
.button.primary { background: var(--accent); color: var(--button-ink, #fff); border-color: var(--accent); }
.workbuddy-more { margin-left: 8px; }
</style>
