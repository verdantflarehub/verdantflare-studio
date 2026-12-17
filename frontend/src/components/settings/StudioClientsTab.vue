<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AssistantMark from './AssistantMark.vue'
import {
  assistants,
  assistantNames,
  checkPrompt,
  clientSetup,
  credentialClient,
  newConnectionName,
  connectionTitle,
  type Assistant,
} from '../../platform/clientSetup'
import { useHostStore } from '../../platform/hostStore'
import {
  MCPCredentialError,
  createMCPCredentialsClient,
  formatCredentialMask,
  uiTTLDays,
} from '../../platform/mcpCredentials'
import type { MCPCredential } from '../../platform/mcpCredentials'

import SiteOAuthGuide from './SiteOAuthGuide.vue'
import {siteJSON,listSiteGrants,disconnectSiteGrant,type SiteGrant} from '../../platform/siteOAuth'
import {uuidv7} from '../../platform/mcp'
const host = useHostStore()
const api = createMCPCredentialsClient((url, init) =>
  fetch(url, {
    ...init,
    signal: AbortSignal.any([...(init?.signal ? [init.signal] : []), AbortSignal.timeout(15000)]),
  }),
)

const isWeb = new URLSearchParams(window.location.search).get('host') !== 'desktop'
const canManage = computed(() => isWeb && host.connected && host.sessionStatus === 'authenticated')

const items = ref<readonly MCPCredential[]>([])
const loading = ref(false)
const busy = ref(false)
const notice = ref('')
const selected = ref<Assistant>('codex')
const guide = computed(() => clientSetup(selected.value, location.origin))
const configuring = ref(false)
const targetId = ref('')
const target = computed(() => items.value.find((x) => x.credential_id === targetId.value))
const managed = ref('')
const search = ref('')
const adding = ref(false)
const draftLabel = ref('')
const draftTTL = ref(90)
const grants=ref<SiteGrant[]>([])
const granting=ref<SiteGrant>()
const siteError=ref(false)
const caps=ref({standard:false,portable:false,workbuddy:false,antigravity:false})
const oauthEnabled=computed(()=>caps.value.standard||caps.value.portable)
const hasConnections=computed(()=>!!(items.value.length||grants.value.length))
const showGuide=computed(()=>oauthEnabled.value&&(adding.value||!hasConnections.value))
const grantOps=new Map<string,string>()
const grantApp=(name:string):Assistant=>assistants.find(k=>name.toLowerCase().includes(k))||'other'
async function readGrants(signal: AbortSignal) {
  let capabilityError = false
  try {
    const info = await siteJSON('/studio/mcp-oauth/capabilities', signal)
    if (signal.aborted) return
    if (typeof info?.standard !== 'boolean' || typeof info.portable !== 'boolean') throw new Error('invalid')
    caps.value = {
      standard: info.standard,
      portable: info.portable,
      workbuddy: info.workbuddy === true,
      antigravity: info.antigravity === true,
    }
  } catch (e) {
    if (signal.aborted) return
    const absent = e instanceof Error && ['404','200'].includes(e.message)
    caps.value = { standard: false, portable: false, workbuddy: false, antigravity: false }
    if (absent && !grants.value.length) {
      siteError.value = false
      return
    }
    capabilityError = true
  }
  try {
    const next = await listSiteGrants(signal)
    if (signal.aborted) return
    grants.value = next
    siteError.value = capabilityError
  } catch {
    if (!signal.aborted) siteError.value = true
  }
}
function askGrant(row:SiteGrant){
  granting.value=row
  nextTick(()=>dialog.value?.showModal())
}
async function revokeGrant(){
 const g=granting.value
 if(!g||locked.value)return
 const signal=controller.signal
 busy.value=true
 const op=grantOps.get(g.grant_id)??uuidv7()
 grantOps.set(g.grant_id,op)
 try{
   await disconnectSiteGrant(g,op,signal)
   if(signal.aborted)return
   grantOps.delete(g.grant_id)
   grants.value=grants.value.filter(x=>x.grant_id!==g.grant_id)
   notice.value='已断开浏览器授权。'
 }catch{
   if(!signal.aborted)notice.value='断开结果尚未确认，请核对连接列表后重试。'
 }finally{
   if(!signal.aborted){closeDialog();busy.value=false;await refresh()}
 }
}

const full = computed(() => items.value.length + grants.value.filter(g=>g.status!=='expired').length >= 20)
const filtered = computed(() =>
  items.value.filter((item) =>
    [item.label, formatCredentialMask(item), item.client_id === 'mcp' ? '通用' : assistantNames[item.client_id]]
      .join(' ')
      .toLowerCase()
      .includes(search.value.trim().toLowerCase()),
  ),
)
const failed = ref(false)

const feedback = ref('')
const copied = ref('')
const listError = ref('')
const dialog = ref<HTMLDialogElement>()
const revokeTarget = ref<MCPCredential>()
const manualSecret = ref('')
const title = ref<HTMLElement>()
const locked = computed(() => busy.value || loading.value)
let controller = new AbortController()
let copyTimer: ReturnType<typeof setTimeout> | undefined
let disposed = false
function resetCopy() {
  if (copyTimer !== undefined) clearTimeout(copyTimer)
  copied.value = ''
}
function closeDialog() {
  granting.value=undefined
  manualSecret.value = ''
  revokeTarget.value = undefined
  dialog.value?.close()
}
function home() {
  configuring.value = false
  targetId.value = managed.value = search.value = feedback.value = ''
  adding.value = false
  resetCopy()
}
function invalidate() {
  controller.abort()
  controller = new AbortController()
  closeDialog()
  home()
  items.value = []
  grants.value=[];grantOps.clear();siteError.value=false;caps.value={standard:false,portable:false,workbuddy:false,antigravity:false}
  loading.value = busy.value = failed.value = false
  listError.value = notice.value = draftLabel.value = ''
}
function code(err: unknown) {
  return err instanceof MCPCredentialError ? err.code : 'unavailable'
}
function expired(err: unknown) {
  if (code(err) !== 'login') return false
  invalidate()
  host.setIdentity({})
  host.loginOpen = true
  return true
}
function reason(err: unknown) {
  return {
    denied: '当前账号无权操作这条连接，请核对工作区。',
    conflict: '连接已失效或发生变化，请重新核对。',
    limit: '已达到创建上限，请检查现有连接或稍后再试。',
    locked: '账号暂时锁定，请稍后再试。',
    login: '请重新登录。',
    unavailable: '服务暂时不可用，请稍后重试。',
  }[code(err)]
}
async function refresh() {
  if (!canManage.value || disposed || loading.value) return
  const signal = controller.signal
  loading.value = true
  listError.value = ''
  const siteRead=readGrants(signal)
  try {
    const rows: MCPCredential[] = []
    let cursor = ''
    do {
      const page = await api.list(signal, cursor)
      if (signal.aborted) return
      rows.push(...page.items)
      cursor = page.next
    } while (cursor && rows.length < 1000)
    if (cursor) throw new MCPCredentialError('unavailable')
    const missing = items.value.some((old) => !rows.some((row) => row.credential_id === old.credential_id))
    items.value = rows
    if (missing) {
      if (targetId.value && !target.value) home()
      if (!rows.some((row) => row.credential_id === managed.value)) managed.value = ''
      if (!notice.value) notice.value = '有连接已失效或移除，需要时可重新添加。'
    }
    if (rows.length < 6) search.value = ''
    failed.value = false
  } catch (err) {
    if (signal.aborted || expired(err)) return
    failed.value = true
    listError.value = reason(err)
  } finally {
    await siteRead
    if (!signal.aborted) loading.value = false
  }
}
function configure(app: Assistant, item?: MCPCredential) {
  if (locked.value || failed.value || !canManage.value || (!item && full.value)) return
  selected.value = app
  targetId.value = item?.credential_id || ''
  draftLabel.value = newConnectionName(
    app,
    items.value.map((x) => x.label),
  )
  draftTTL.value = 90
  notice.value = feedback.value = ''
  configuring.value = true
  resetCopy()
  nextTick(() => title.value?.focus())
}
function toggleAdd() {
  adding.value = !adding.value
  managed.value = search.value = notice.value = ''
}
function askDisconnect(item: MCPCredential) {
  revokeTarget.value = item
  dialog.value?.showModal()
}
function manage(item: MCPCredential) {
  managed.value = managed.value === item.credential_id ? '' : item.credential_id
  feedback.value = notice.value = ''
  resetCopy()
}
async function run(task: (signal: AbortSignal) => Promise<void>, action: 'create' | 'revoke' | 'copy' | 'check') {
  if (!canManage.value || locked.value || failed.value || disposed) return
  const signal = controller.signal
  busy.value = true
  notice.value = feedback.value = ''
  try {
    await task(signal)
  } catch (err) {
    if (signal.aborted || expired(err)) return
    const unknown = code(err) === 'unavailable' && (action === 'create' || action === 'revoke')
    if (unknown || code(err) === 'conflict' || code(err) === 'denied') {
      closeDialog()
      home()
      notice.value = unknown
        ? action === 'create'
          ? '创建结果未确认，请先核对列表，避免重复创建。'
          : '断开结果未确认，请核对这条连接是否仍在列表中。'
        : reason(err)
      await refresh()
    } else if (action === 'check' || action === 'copy') {
      feedback.value = reason(err)
    } else {
      closeDialog()
      notice.value = reason(err)
    }
  } finally {
    if (!signal.aborted) busy.value = false
  }
}
function create() {
  if (!configuring.value || targetId.value || full.value) return
  const name = draftLabel.value.trim()
  if (!name || [...name].length > 80 || /[\x00-\x1f\x7f]/.test(name)) {
    notice.value = '请输入 1 至 80 个可见字符。'
    return
  }
  if (items.value.some((x) => x.label.toLowerCase() === name.toLowerCase())) {
    notice.value = '名称已使用，请展开编辑并换一个名称。'
    return
  }
  void run(async (signal) => {
    const result = await api.create(
      credentialClient(selected.value),
      name,
      draftTTL.value,
      crypto.randomUUID(),
      signal,
    )
    if (signal.aborted) return
    const row = result.credential
    if (row.deleted_at || row.revoked_at) {
      home()
      notice.value = '连接已失效，请重新添加。'
      return
    }
    items.value = [row, ...items.value.filter((x) => x.credential_id !== row.credential_id)]
    targetId.value = row.credential_id
    search.value = ''
  }, 'create')
}
function check(item: MCPCredential) {
  void run(async (signal) => {
    const result = await api.probe(item, signal)
    if (signal.aborted) return

    feedback.value = result.tools_count
      ? '服务正常。请在助手中查询项目以验证接入。'
      : '密钥有效，暂未发现可用工具，请稍后重试。'
    await refresh()
  }, 'check')
}
function confirmRevoke() {
  const item = revokeTarget.value
  if (!item) return
  void run(async (signal) => {
    await api.revoke(item, signal)
    if (signal.aborted) return
    closeDialog()
    home()
    items.value = items.value.filter((x) => x.credential_id !== item.credential_id)
    notice.value = '已断开「' + item.label + '」。'
    await refresh()
  }, 'revoke')
}
async function copyText(text: string, id: string, secret = false) {
  const signal = controller.signal
  resetCopy()
  try {
    await navigator.clipboard.writeText(text)
    if (signal.aborted || document.hidden) return
    copied.value = id
    copyTimer = setTimeout(resetCopy, 2000)
  } catch {
    if (signal.aborted || document.hidden) return
    if (secret) {
      manualSecret.value = text
      dialog.value?.showModal()
    } else {
      copied.value = 'blocked-' + id
    }
  }
}
function copyLabel(id: string, label: string) {
  return copied.value === id ? '已复制 ✓' : copied.value === 'blocked-' + id ? '请手动复制' : label
}
function copySecret(item: MCPCredential) {
  if (!item.can_copy) return
  void run(async (signal) => {
    const value = await api.revealSecret(item, signal)
    if (signal.aborted || document.hidden || !canManage.value) return
    await copyText(value.secret, item.credential_id, true)
  }, 'copy')
}
function onVisibilityChange() {
  if (document.hidden) {
    resetCopy()
    if (manualSecret.value) closeDialog()
  } else if (!locked.value && !dialog.value?.open) {
    notice.value = feedback.value = ''
    void refresh()
  }
}
watch(
  () =>
    [
      host.connected,
      host.sessionStatus,
      host.identity.station_id,
      host.identity.user_id,
      host.identity.organization_id,
      host.identity.session_id,
      host.identity.revocation_version,
    ].join(':'),
  () => {
    invalidate()
    void refresh()
  },
  { immediate: true, flush: 'sync' },
)
onMounted(() => document.addEventListener('visibilitychange', onVisibilityChange))
onBeforeUnmount(() => {
  disposed = true
  invalidate()
  document.removeEventListener('visibilitychange', onVisibilityChange)
})
function formatDateTime(iso: string | null): string {
  if (!iso) return '尚未使用'
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return '—'
  return new Date(ts).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
}
</script>
<template>
  <div class="access">
    <section class="card" aria-labelledby="connections-title">
      <header class="bar">
        <h2 id="connections-title" tabindex="-1" ref="title">
          {{
            configuring
              ? assistantNames[selected] + ' · ' + (target ? connectionTitle(target, items) : '添加连接')
              : showGuide?'连接客户端':'我的连接'
          }}
        </h2>
        <button v-if="configuring" class="link" :disabled="busy" @click="home">
          {{ target ? '完成' : '取消' }}
        </button>
        <button
          v-else-if="canManage && hasConnections && (oauthEnabled||(!full && !failed))"
          class="link"
          :aria-expanded="adding"
          :disabled="locked"
          @click="toggleAdd"
        >
          {{ adding ? '返回我的连接' : '＋ 添加连接' }}
        </button>
      </header>
      <p v-if="notice" class="notice" role="status">{{ notice }}</p>
      <p v-if="host.sessionStatus === 'loading' || (loading && !items.length)" class="bar" role="status">
        正在读取个人连接…
      </p>
      <div v-else-if="!canManage" class="bar">
        <span>{{ isWeb ? '登录后管理个人连接。' : '请通过浏览器打开 Studio 管理个人连接。' }}</span>
        <button v-if="isWeb" class="btn primary" @click="host.loginOpen = true">登录 Studio</button>
      </div>
      <div v-else-if="failed&&!oauthEnabled" class="bar" role="alert">
        未能读取连接列表。{{ listError }}<button class="btn" :disabled="locked" @click="refresh">重试</button>
      </div>
      <template v-else-if="!configuring">
        <p v-if="siteError||failed" class="bar" role="alert">{{siteError?'浏览器授权信息未能完整加载。':''}}{{failed?'手动密钥列表读取失败。':''}}<button class="btn" @click="refresh">重试</button></p>
        <p v-if="full" class="notice">已达 20 条连接上限，请先断开闲置连接。</p>
                <SiteOAuthGuide v-if="showGuide" :initial="selected" :full="full||failed" :existing="hasConnections" v-bind="caps" @manual="configure" />
        <article v-for="g in showGuide?[]:grants" :key="g.grant_id" class="connection">
          <div class="bar live">
            <AssistantMark :app="grantApp(g.display_name)" />
            <div class="grow">
              <strong>{{g.display_name||'未命名应用'}}</strong>
              <p>浏览器授权 · {{host.identity.organization_name}} · {{formatDateTime(g.authorized_at)}} 授权 · {{g.grant_id.slice(-6)}}</p>
            </div>
            <p>{{g.status==='used'?'最近使用 · '+formatDateTime(g.last_successful_call_at||null):g.status==='expired'?'已到期，请重新登录':'已授权，等待首次调用'}}</p>
            <button class="link more" :aria-label="'管理 '+g.display_name" :aria-expanded="managed===g.grant_id" :disabled="locked" @click="managed=managed===g.grant_id?'':g.grant_id;feedback=''">•••</button>
          </div>
          <div v-if="managed===g.grant_id" class="controls">
            <button class="link" @click="selected=grantApp(g.display_name);toggleAdd()">查看接入步骤</button>
            <button class="link" @click="feedback='在原客户端清除 vf-studio 的旧登录，再重新授权。新连接可用后再断开旧连接。'">重新登录说明</button>
            <button class="link warn" :disabled="locked" @click="askGrant(g)">断开连接</button>
            <p v-if="feedback" role="status">{{feedback}}</p>
          </div>
        </article>
        <div v-if="!oauthEnabled && !full && (adding || !items.length)" class="choices">
          <button v-for="app in assistants.slice(0, 4)" :key="app" :disabled="locked" @click="configure(app)">
            <AssistantMark :app="app" />{{ assistantNames[app] }}<span>›</span>
          </button>
        </div>
        <div v-if="!showGuide && items.length >= 6" class="find">
          <input type="search" v-model="search" aria-label="搜索连接" placeholder="搜索名称或助手" />
        </div>
        <p v-if="search && !filtered.length" class="bar">没有匹配的连接。</p>
        <article v-for="item in showGuide?[]:filtered" :key="item.credential_id" class="connection">
          <div class="bar live">
            <AssistantMark :app="item.client_id === 'mcp' ? 'other' : item.client_id" />
            <div class="grow">
              <strong>{{ connectionTitle(item, items) }}</strong>
              <p>
                <template v-if="oauthEnabled">手动密钥 · </template><template v-if="item.client_id === 'mcp'">通用连接 · </template
                ><template v-else-if="item.label !== assistantNames[item.client_id]"
                  >{{ assistantNames[item.client_id] }} · </template
                >{{ item.last_used_at ? '最近使用 ' + formatDateTime(item.last_used_at) : '待验证' }}
              </p>
            </div>
            <button
              class="link more"
              :aria-label="'管理 ' + connectionTitle(item, items)"
              :aria-expanded="managed === item.credential_id"
              :disabled="locked"
              @click="manage(item)"
            >
              •••
            </button>
          </div>
          <div v-if="managed === item.credential_id" class="controls">
            <span>{{ formatDateTime(item.expires_at) }} 到期</span>
            <button
              class="link"
              :disabled="locked"
              @click="configure(item.client_id === 'mcp' ? 'other' : item.client_id, item)"
            >
              查看配置
            </button>
            <button v-if="item.can_copy" class="link" :disabled="locked" @click="copySecret(item)">
              {{ copyLabel(item.credential_id, '复制密钥') }}
            </button>
            <button class="link" :disabled="locked" @click="check(item)">检查连接</button>
            <button class="link warn" :disabled="locked" @click="askDisconnect(item)">断开连接</button>
            <p v-if="!item.can_copy">旧密钥无法再次复制。可在页面顶部添加新连接，原连接仍可使用。</p>
            <p v-if="feedback" role="status">{{ feedback }}</p>
          </div>
        </article>
      </template>
      <div v-else class="tools">
        <form v-if="!target" class="setup" @submit.prevent="create">
          <details>
            <summary>{{ draftLabel || '填写名称' }} · {{ draftTTL }} 天　<span class="link">编辑</span></summary>
            <label
              >名称<input
                id="mcp-key-label"
                v-model="draftLabel"
                autocomplete="off"
                :disabled="locked"
                maxlength="80"
            /></label>
            <label
              >有效期<select v-model.number="draftTTL" :disabled="locked">
                <option v-for="days in uiTTLDays" :key="days" :value="days">{{ days }} 天</option>
              </select></label
            >
          </details>
          <button id="create-mcp-key-btn" class="btn primary" :disabled="locked || full">
            {{ busy ? '创建中…' : '创建连接' }}
          </button>
          <p v-if="full">已达上限，请先断开闲置连接。</p>
          <p v-else>沿用当前账号权限。已有连接可从「⋯」查看配置，无需重复创建。</p>
        </form>
        <template v-else>
          <button
            v-if="target.client_id === 'mcp'"
            class="link"
            @click="selected = selected === 'claude' ? 'other' : 'claude'"
          >
            {{ selected === 'claude' ? '查看通用说明' : '查看 Claude 说明' }}
          </button>
          <p v-if="!target.can_copy">旧密钥不可再次复制，原连接仍可使用。</p>
        </template>
        <ol :key="selected">
          <li>
            {{ guide.instructions[0] }}
            <div class="copy">
              <code id="mcp-server-url">{{ guide.url }}</code
              ><button class="link" @click="copyText(guide.url, 'copy0')">
                {{ copyLabel('copy0', '复制地址') }}
              </button>
            </div>
          </li>
          <li>
            {{ guide.instructions[1] }}
            <p>
              已有 vf-studio 时请编辑原项，保留其他服务。密钥只填在客户端设置中。
              <button
                v-if="target?.can_copy"
                class="link"
                :disabled="locked"
                data-action="copy-mcp-key"
                @click="copySecret(target)"
              >
                {{ copyLabel(target.credential_id, '复制密钥') }}
              </button>
              <span v-if="feedback" role="status">{{ feedback }}</span>
            </p>
            <details v-if="selected !== 'claude'" class="sample">
              <summary>{{ selected === 'codex' ? '使用环境变量与 config.toml' : 'JSON 配置模板' }}</summary>
              <p v-if="selected === 'codex'">
                让启动 Codex 的环境提供 STUDIO_MCP_BEARER_TOKEN，值只填密钥。合并到用户级
                config.toml，移除同一服务的静态鉴权请求头。
              </p>
              <div class="copy">
                <code>{{ selected === 'codex' ? guide.toml : guide.json }}</code>
                <button class="link" @click="copyText(selected === 'codex' ? guide.toml : guide.json, 'copy1')">
                  {{ copyLabel('copy1', '复制模板') }}
                </button>
              </div>
            </details>
            <details v-if="selected === 'other'" class="sample">
              <summary>使用 cURL 检查工具目录</summary>
              <p>先在本机设置 STUDIO_MCP_BEARER_TOKEN。</p>
              <div class="copy">
                <code>{{ guide.curl }}</code
                ><button class="link" @click="copyText(guide.curl, 'copy2')">
                  {{ copyLabel('copy2', '复制命令') }}
                </button>
              </div>
            </details>
          </li>
          <li>{{ guide.instructions[2] }}</li>
          <li>
            新对话中验证
            <div class="copy">
              <code>{{ checkPrompt }}</code
              ><button class="link" @click="copyText(checkPrompt, 'copy3')">
                {{ copyLabel('copy3', '复制指令') }}
              </button>
            </div>
            <p>返回项目或空列表均表示已连通。缺少项目时请核对工作区与权限。未授权时请检查密钥及 Bearer 前缀。</p>
          </li>
        </ol>
      </div>
      <template v-if="!configuring">
        <a class="bar row" href="https://hub.verdantflare.ai/skills" target="_blank" rel="noopener noreferrer">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M10 4Q11 12 18 13Q11 14 10 22Q9 14 2 13Q9 12 10 4ZM19 2v6m-3-3h6" />
          </svg>
          <strong>获取技能</strong><span>Hub ↗</span>
        </a>

        <button
          v-if="!oauthEnabled && canManage && !full && !failed"
          class="bar row advanced"
          :disabled="locked"
          @click="configure('other')"
        >
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m7 7-5 5 5 5m10-10 5 5-5 5M14 4l-4 16" /></svg>
          <strong>其他客户端与高级配置</strong><span>›</span>
        </button>
      </template>
    </section>
    <Teleport to="body">
      <dialog
        ref="dialog"
        class="modal-dialog"
        aria-labelledby="dialog-title"
        @cancel.prevent="!busy && closeDialog()"
      >
        <template v-if="granting">
          <h2 id="dialog-title">断开「{{granting.display_name}}」？</h2>
          <p class="modal-desc">此设备的授权将立即失效。其他连接和已提交的任务不受影响。</p>
          <div class="dialog-actions"><button class="btn" :disabled="busy" @click="closeDialog">取消</button>
          <button class="btn danger-solid" :disabled="locked" @click="revokeGrant">{{busy?'断开中…':'确认断开'}}</button></div>
        </template>
        <template v-else-if="manualSecret">
          <h2 id="dialog-title">手动复制密钥</h2>
          <p class="modal-desc">浏览器限制自动复制。仅填入客户端设置，切勿发送到对话中。</p>
          <div class="modal-field">
            <input
              readonly
              :value="manualSecret"
              aria-label="个人密钥"
              @focus="($event.target as HTMLInputElement).select()"
            />
          </div>
          <div class="dialog-actions"><button class="btn" @click="closeDialog">关闭</button></div>
        </template>
        <template v-else-if="revokeTarget">
          <h2 id="dialog-title">断开「{{ connectionTitle(revokeTarget, items) }}」？</h2>
          <p class="modal-desc">共用这把密钥的所有客户端将立即失去访问权限。其他连接不受影响。</p>
          <div class="dialog-actions">
            <button class="btn" :disabled="busy" @click="closeDialog">取消</button
            ><button class="btn danger-solid" :disabled="busy" @click="confirmRevoke">确认断开</button>
          </div>
        </template>
      </dialog>
    </Teleport>
  </div>
</template>
<style scoped>
.access {
  container-type: inline-size;
  font-size: 14px;
  line-height: 1.6;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.card {
  background: var(--shell-panel);
  box-shadow: var(--vf-shadow-card);
  border-radius: 16px;
  overflow: hidden;
}
.bar,
.controls,
.copy,
.choices button {
  display: flex;
  gap: 14px;
  align-items: center;
}
.bar {
  padding: 17px 24px;
  justify-content: space-between;
}
h2 {
  margin: 0;
  font-size: 18px;
  font-weight: 650;
}
p,
.controls {
  font-size: 13px;
  color: var(--muted);
  margin: 0;
}
.grow,
.row strong {
  flex: 1;
  min-width: 0;
  color: var(--ink);
}
.live,
.row,
.tools {
  border-top: 1px solid var(--line, var(--vf-hairline-outer));
}
.live strong {
  font-size: 17px;
}
.controls {
  flex-wrap: wrap;
}
.controls {
  padding: 0 24px 18px;
  justify-content: flex-end;
}
.controls > p {
  flex-basis: 100%;
  text-align: right;
  color: var(--ink);
}
.controls > span:first-child {
  margin-right: auto;
}
.choices {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
  padding: 6px 24px 24px;
}
.choices button,
.copy,
.find input {
  border-radius: 10px;
  background: var(--shell-button);
  padding: 12px;
  color: var(--ink);
}
.choices button {
  font-size: 14px;
  font-weight: 600;
  gap: 10px;
}
.choices span:last-child {
  margin-left: auto;
  color: var(--muted);
  font-size: 20px;
}
.choices button:hover {
  box-shadow: inset 0 0 0 1px var(--accent);
}
.row,
summary {
  cursor: pointer;
  color: var(--ink);
  text-decoration: none;
}
.row {
  list-style: none;
}
.row::-webkit-details-marker {
  display: none;
}
.row svg {
  width: 38px;
  height: 38px;
  padding: 9px;
  box-sizing: border-box;
  background: var(--shell-button);
  color: var(--muted);
  border-radius: 11px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.7;
  stroke-linejoin: round;
  stroke-linecap: round;
}
.row span,
.link,
.sample summary {
  color: var(--accent);
  font-size: 13px;
  font-weight: 550;
}
.link {
  padding: 6px 9px;
  border-radius: 7px;
  min-height: 34px;
}
button {
  cursor: pointer;
  white-space: nowrap;
}
button:disabled {
  opacity: 0.55;
  cursor: default;
}
.row:hover,
.link:hover {
  background: var(--shell-button);
}
.warn {
  color: var(--danger);
}
.tools {
  padding: 20px 24px;
  outline: none;
  scroll-margin: 18px;
}
ol {
  padding-left: 22px;
}
li {
  padding-left: 5px;
  margin: 16px 0;
  max-width: 86ch;
}
li::marker {
  font-weight: 650;
  color: var(--accent);
}
.copy {
  margin-top: 8px;
  justify-content: space-between;
  padding: 7px 12px;
}
code {
  white-space: pre-wrap;
  font-size: 12.5px;
  min-width: 0;
}
.sample {
  margin-top: 8px;
}
@container (max-width:850px) {
  .choices {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@container (max-width:480px) {
  .choices {
    grid-template-columns: 1fr;
  }
  .bar,
  .copy {
    flex-wrap: wrap;
  }
  .grow {
    flex-basis: 140px;
  }
}
.btn {
  border: 1px solid var(--line-strong, var(--vf-hairline-outer));
  border-radius: 7px;
  padding: 7px 14px;
  font-size: 12.5px;
  font-weight: 550;
  background: transparent;
  color: var(--ink);
  white-space: nowrap;
}
.btn.small {
  padding: 4.5px 10px;
  font-size: 12px;
}
.btn.copied {
  color: var(--accent);
  border-color: var(--accent);
  background: var(--selected, rgba(8, 126, 96, 0.1));
}
.btn:hover:not(:disabled) {
  background: var(--shell-button);
}
.btn.primary {
  background: var(--accent);
  color: var(--button-ink, #fff);
  border-color: var(--accent);
}
.btn.danger {
  color: var(--danger, #c95743);
  border-color: var(--danger, #c95743);
}
.btn.danger-solid {
  background: var(--danger, #c95743);
  color: #fff;
  border-color: var(--danger, #c95743);
}
.btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.modal-dialog {
  box-sizing: border-box;
  width: min(480px, calc(100vw - 32px));
  padding: 24px 26px;
  border: 0;
  border-radius: 14px;
  background: var(--panel);
  color: var(--ink);
  box-shadow: var(--vf-shadow-modal, var(--vf-shadow-popover));
}
.modal-dialog::backdrop {
  background: rgba(17, 19, 16, 0.36);
  backdrop-filter: blur(3px);
}
.dialog-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 16px;
  margin-bottom: 12px;
}
.dialog-head h2 {
  margin: 0;
  font-size: 18px;
  font-weight: 650;
}
.modal-desc {
  margin: 0 0 14px;
  font-size: 13px;
  line-height: 1.65;
  color: var(--muted);
}
.modal-field {
  margin-bottom: 14px;
}
.modal-field label {
  display: block;
  font-size: 12.5px;
  font-weight: 600;
  margin-bottom: 6px;
}
.modal-field input,
.modal-field select {
  box-sizing: border-box;
  width: 100%;
  padding: 9px 11px;
  border-radius: 7.5px;
  border: 1px solid var(--line-strong, var(--vf-hairline-outer));
  background: var(--subtle, var(--panel));
  color: var(--ink);
  font-size: 13px;
}
.modal-error {
  margin: 8px 0 0;
  font-size: 12.5px;
  color: var(--danger, #c95743);
}
.dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 20px;
}

.advanced {
  width: 100%;
  background: transparent;
  text-align: left;
  font-size: 14px;
}
.more {
  letter-spacing: 2px;
  font-size: 15px;
  color: var(--muted);
}
.notice,
.find {
  padding: 8px 24px 16px;
  color: var(--ink);
}
.setup {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.setup details {
  min-width: 0;
  flex: 1;
}
.setup summary {
  padding-top: 5px;
}
.setup p {
  width: 100%;
}
.setup label {
  display: inline-flex;
  gap: 8px;
  align-items: center;
  margin: 12px 12px 0 0;
  font-size: 13px;
}
.setup input,
.setup select,
.find input {
  background: var(--shell-button);
  border-radius: 8px;
  padding: 8px 12px;
  color: var(--ink);
  max-width: 100%;
}
.modal-dialog h2 {
  overflow-wrap: anywhere;
}
h2:focus {
  outline: none;
}
</style>
