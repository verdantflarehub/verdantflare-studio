<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useHostStore } from '../platform/hostStore'
import { createMCPCredentialsClient, MCPCredentialError } from '../platform/mcpCredentials'
import type { DesktopClient, MCPCredential } from '../platform/mcpCredentials'

const host = useHostStore()
const names: Record<DesktopClient,string> = {workbuddy:'WorkBuddy',codex:'Codex',antigravity:'Antigravity'}
const incoming = new URLSearchParams(window.location.search)
const requestedClient = incoming.get('client')?.toLowerCase() || ''
const validIncoming = Object.hasOwn(names,requestedClient)
const client = ref<DesktopClient>(validIncoming ? requestedClient as DesktopClient : 'workbuddy')
const days = ref(30), label = ref(names[client.value])
const help = ref<HTMLDetailsElement>(), urlField = ref<HTMLInputElement>()
const items = ref<readonly MCPCredential[]>([]), cursor = ref(''), loading = ref(false), busy = ref(false)
const dialog = ref<HTMLDialogElement>(), prompt = ref<HTMLElement>(), secretField = ref<HTMLInputElement>()
const secret = ref(''), reveal = ref(false), error = ref(''), note = ref(''), creationKey = ref('')
const mode = ref<'create'|'secret'|'revoke'|'unknown'>('create'), revokeTarget = ref<MCPCredential>()
const api = createMCPCredentialsClient()
let epoch = 0, controller = new AbortController(), disposed = false
const name = computed(() => names[client.value])
const serviceURL = computed(() => window.location.origin + (client.value === 'antigravity' ? '/studio/mcp/portable-v1' : '/mcp'))
const checkPrompt = '请检查 VF Studio 连接，并列出我有权访问的项目。不要创建项目或生成媒体。'
const identity = computed(() => [host.connected,host.sessionStatus,host.identity.station_id,host.identity.user_id,host.identity.organization_id,host.identity.session_id,host.identity.revocation_version,host.identity.policy_version].join(':'))
const canManage = computed(() => host.connected && host.sessionStatus === 'authenticated')
const isWeb = new URLSearchParams(window.location.search).get('host') !== 'desktop'
const failure = (e: unknown) => e instanceof MCPCredentialError ? ({login:'登录已失效，请重新登录。',denied:'当前账号无权管理这些连接，请核对成员状态。',conflict:'连接状态已变化，请重新读取后操作。',limit:'连接密钥已达到签发上限，请停用不再使用的连接后重试。',locked:'当前账号处于安全锁定期，请稍后重试。',unavailable:'暂时无法读取连接，请稍后重试。'}[e.code]) : '操作未能确认，请检查原连接后再继续。'
function invalidate() { epoch++; controller.abort();controller=new AbortController();secret.value='';reveal.value=false;items.value=[];cursor.value='';busy.value=false;loading.value=false;creationKey.value='';revokeTarget.value=undefined;mode.value='create';dialog.value?.close() }
async function refresh(append = false) {
  if (!canManage.value || !isWeb || loading.value || document.hidden || disposed) return
  const revision=epoch, signal=controller.signal, after=append?cursor.value:''
  loading.value=true;error.value=''
  try {const result=await api.list(signal,after);if(revision!==epoch)return;items.value=append?[...items.value,...result.items]:result.items;cursor.value=result.next}
  catch(e){if(revision===epoch&&!signal.aborted)error.value=failure(e)}
  finally{if(revision===epoch)loading.value=false}
}
function openConfiguration(item: MCPCredential) { if(item.client_id!=='mcp')client.value=item.client_id;if(help.value){help.value.open=true;help.value.scrollIntoView({block:'nearest',behavior:'smooth'})} }
function openCreate() { if(!canManage.value)return;secret.value='';reveal.value=false;creationKey.value=crypto.randomUUID();mode.value='create';note.value='';error.value='';dialog.value?.showModal() }
async function create() {
  if(busy.value||!canManage.value||!creationKey.value)return
  const revision=epoch, signal=controller.signal
  busy.value=true;error.value=''
  try {
    const title=label.value.trim()||name.value
    if([...title].length>80||/[\x00-\x1f\x7f]/.test(title)){error.value='连接名称最多 80 个字符，不能包含控制字符。';return}
    const result=await api.create(client.value,title,days.value,creationKey.value,signal)
    if(revision!==epoch)return
    secret.value=result.secret||'';mode.value=result.created?'secret':'unknown';await refresh()
  }catch(e){if(revision===epoch&&!signal.aborted){error.value=failure(e);mode.value='unknown';await refresh()}}
  finally{if(revision===epoch)busy.value=false}
}
function closeDialog(){secret.value='';reveal.value=false;creationKey.value='';error.value='';mode.value='create';dialog.value?.close()}
function dialogClosed(){const wasPending=busy.value&&(mode.value==='create'||mode.value==='revoke');epoch++;controller.abort();controller=new AbortController();secret.value='';reveal.value=false;busy.value=false;loading.value=false;creationKey.value='';revokeTarget.value=undefined;mode.value='create';if(wasPending)note.value='操作结果尚未确认，请先检查我的连接。';void refresh()}
function askRevoke(item:MCPCredential){revokeTarget.value=item;mode.value='revoke';error.value='';dialog.value?.showModal()}
async function revoke(){
  if(!revokeTarget.value||busy.value)return
  const revision=epoch,signal=controller.signal,target=revokeTarget.value
  busy.value=true;error.value=''
  try{await api.revoke(target,signal);if(revision!==epoch)return;busy.value=false;closeDialog();note.value='这条连接已停用，技能和已有成果会保留。';await refresh()}
  catch(e){if(revision===epoch&&!signal.aborted)error.value=failure(e)}
  finally{if(revision===epoch)busy.value=false}
}
async function copy(kind:'secret'|'prompt'|'url') {
  const revision=epoch,text=kind==='secret'?secret.value:kind==='url'?serviceURL.value:checkPrompt
  if(!text)return
  try{await navigator.clipboard.writeText(text);if(revision===epoch)note.value=kind==='secret'?'密钥已复制，请只粘贴到智能体的凭据设置中。':kind==='url'?'服务地址已复制。':'指令已复制，请在 '+name.value+' 中粘贴发送。'}
  catch{if(revision!==epoch)return;if(kind==='secret'){secretField.value?.focus();secretField.value?.select()}else if(kind==='prompt'){prompt.value?.focus();window.getSelection()?.selectAllChildren(prompt.value!)}else if(kind==='url'){urlField.value?.focus();urlField.value?.select()}note.value='复制未完成，请选中文本后使用系统复制命令。'}
}
function status(item:MCPCredential){return item.revoked_at?'已停用':Date.parse(item.expires_at)<=Date.now()?'已到期':'有效'}
function date(value:string){return new Date(value).toLocaleDateString('zh-CN')}
function hideSecret(){if(document.hidden){invalidate()}else{void refresh()}}
watch(identity,()=>{invalidate();void refresh()})
watch(client,(next,previous)=>{if(secret.value||busy.value)invalidate();if(label.value===names[previous])label.value=names[next];note.value='';error.value=''})
onMounted(()=>{if(validIncoming&&incoming.get('step')==='connect'&&help.value)help.value.open=true;void refresh();document.addEventListener('visibilitychange',hideSecret)})
onBeforeUnmount(()=>{disposed=true;invalidate();document.removeEventListener('visibilitychange',hideSecret)})
</script>

<template>
  <section class="settings-card desktop-onboarding" aria-labelledby="desktop-onboarding-title">
    <header id="desktop-onboarding-title">智能体连接</header>
    <div class="onboarding-body">
      <div class="management-heading"><div><h2>连接到 Studio</h2><p>让你的智能体使用你在 Studio 中已有的权限。</p></div>
        <button v-if="canManage&&isWeb" class="button primary" :disabled="busy" @click="openCreate">创建连接密钥</button>
        <button v-else-if="isWeb" class="button primary" @click="host.loginOpen=true">登录 Studio</button>
      </div>
      <p v-if="!isWeb" class="feedback">请打开 Studio 网页管理连接密钥。</p>
      <section v-else-if="canManage" aria-labelledby="my-mcp-connections">
        <h3 id="my-mcp-connections">我的连接</h3>
        <p v-if="loading&&!items.length" role="status">正在读取连接…</p>
        <p v-if="error&&!dialog?.open" class="error" role="alert">{{error}} <button class="button" :disabled="loading" @click="refresh()">重新读取</button></p>
        <div v-if="!loading&&!error&&!items.length" class="empty-connections"><strong>还没有连接密钥</strong><p>创建后填写到客户端的 MCP 设置，即可使用你的业务权限。</p></div>
        <ul class="connection-list"><li v-for="item in items" :key="item.credential_id"><div><strong>{{item.label}}</strong><p>{{item.client_id==='mcp'?'MCP':names[item.client_id]}} · {{status(item)}} · {{date(item.expires_at)}} 到期</p><small>创建于 {{date(item.created_at)}}；有效状态不代表客户端已连接。</small></div><div class="connection-actions"><button class="button" @click="openConfiguration(item)">配置客户端</button><button v-if="!item.revoked_at" class="button" :disabled="busy" @click="askRevoke(item)">停用</button></div></li></ul>
        <button v-if="cursor" class="button" :disabled="loading" @click="refresh(true)">加载更多</button>
      </section>
      <p v-else-if="isWeb" class="feedback">登录后管理你自己的连接。技能包不包含业务权限。</p>
      <details ref="help" class="configuration-help"><summary>配置客户端与检查连接</summary>
        <div class="host-picker" role="group" aria-label="选择配置客户端"><button v-for="(title,id) in names" :key="id" class="button" :aria-pressed="client===id" @click="client=id">{{title}}</button></div>
        <h3>配置 {{name}}</h3><p>添加一个远程 HTTP MCP 服务，名称可填写 VF Studio。</p>
        <label for="mcp-service-url">服务地址</label><input id="mcp-service-url" ref="urlField" class="service-url" :value="serviceURL" readonly><button class="button" @click="copy('url')">复制服务地址</button>
        <p v-if="client==='codex'">在该桌面版本支持的凭据设置中填写或安全引用密钥。当前版本的具体操作仍待实测，不能将终端环境变量当成桌面已配置。</p>
        <p v-else>在请求头中添加 Authorization，值为 Bearer 加空格和你的连接密钥。保存后按客户端提示启用服务。</p>
        <p>密钥只在创建时显示，不要发送到聊天中。</p>
        <h3>只读检查</h3><blockquote ref="prompt" tabindex="0">{{checkPrompt}}</blockquote><button class="button" @click="copy('prompt')">复制检查指令</button><p>在客户端发送后查看实际结果，创建密钥不代表客户端已经连接。</p>
      </details>
      <p v-if="note" role="status">{{note}}</p>
      <p class="skill-market">需要创作技能？ <a href="https://hub.verdantflare.ai/skills" target="_blank" rel="noopener noreferrer">前往 Hub 技能市场 →</a></p>
    </div>
    <dialog ref="dialog" aria-labelledby="credential-dialog-title" @close="dialogClosed">
      <h2 id="credential-dialog-title">{{mode==='create'?'创建连接密钥':mode==='secret'?'保存你的连接密钥':mode==='revoke'?'停用这条连接？':'创建结果需要核对'}}</h2>
      <template v-if="mode==='create'"><p>仅使用你已有的业务权限，可随时停用。密钥只显示一次。</p>
        <label for="credential-client">客户端</label><select id="credential-client" v-model="client" :disabled="busy"><option v-for="(title,id) in names" :key="id" :value="id">{{title}}</option></select>
        <label for="credential-label">连接名称</label><input id="credential-label" v-model="label" maxlength="80" :placeholder="name" :disabled="busy" autocomplete="off">
        <label for="credential-days">有效期</label><select id="credential-days" v-model.number="days" :disabled="busy"><option :value="7">7 天</option><option :value="30">30 天</option><option :value="90">90 天</option></select>
      </template>
      <template v-else-if="mode==='secret'"><p>关闭后无法再次查看。请只粘贴到 {{name}} 的凭据设置中。</p><label for="credential-secret">连接密钥</label><input id="credential-secret" ref="secretField" :value="secret" :type="reveal?'text':'password'" readonly autocomplete="off" spellcheck="false"><div class="secret-actions"><button class="button" @click="reveal=!reveal">{{reveal?'隐藏':'显示'}}</button><button class="button" @click="copy('secret')">复制密钥</button></div></template>
      <p v-else-if="mode==='revoke'">使用“{{revokeTarget?.label}}”密钥的客户端将无法继续访问。其他连接、技能和已有成果会保留。</p>
      <p v-else>请先查看“我的连接”。如果已创建但未取回密钥，停用该条后重新创建。此处不会自动重复签发。</p>
      <p v-if="error" class="error" role="alert">{{error}}</p><p v-if="note&&mode==='secret'" role="status">{{note}}</p>
      <div class="dialog-actions"><button class="button" :disabled="busy" @click="closeDialog">{{mode==='secret'?'我已保存':mode==='unknown'?'查看我的连接':'取消'}}</button><button v-if="mode==='create'" class="button primary" :disabled="busy" @click="create">{{busy?'正在创建…':'创建密钥'}}</button><button v-if="mode==='revoke'" class="button danger" :disabled="busy" @click="revoke">{{busy?'正在停用…':'停用连接'}}</button></div>
    </dialog>
  </section>
</template>

<style scoped>
.management-heading{display:flex;justify-content:space-between;align-items:flex-start;gap:20px;margin-bottom:24px}.management-heading .button{white-space:nowrap}.connection-list{padding:0;list-style:none}.connection-list li{display:flex;justify-content:space-between;align-items:center;gap:16px;padding:18px 0;border-bottom:1px solid var(--line)}.connection-list li>div:first-child{min-width:0;overflow-wrap:anywhere}.connection-list p{margin:5px 0}.connection-list small{color:var(--muted);font-size:11px}.connection-actions{flex-shrink:0;display:flex;gap:8px;flex-wrap:wrap}.empty-connections{padding:24px;background:var(--subtle);border-radius:8px;margin-top:12px}.skill-market{border-top:1px solid var(--line);padding-top:20px}.skill-market a{color:var(--accent)}.configuration-help label{display:block}.service-url{width:100%;padding:10px;border:1px solid var(--line);border-radius:7px;background:var(--subtle);color:var(--ink);margin:8px 0}.configuration-help h3{margin-top:20px}.onboarding-body h3{font-size:14px}@media(max-width:850px){.management-heading,.connection-list li{flex-direction:column;align-items:flex-start}.management-heading{gap:12px}}

.settings-card{margin-bottom:20px;max-width:760px;border-radius:12px;background:var(--shell-panel);box-shadow:var(--vf-shadow-card);overflow:hidden}.settings-card>header{padding:14px 20px;border-bottom:.5px solid var(--line);font-size:13px;font-weight:650}.button{display:inline-block;border:1px solid var(--line-strong,var(--vf-hairline-outer));border-radius:7px;padding:7px 14px;font-size:12px;font-weight:550;line-height:1.6;background:transparent;color:var(--ink);cursor:pointer;text-decoration:none}.button:hover{background:var(--shell-button)}.button.primary{background:var(--accent);color:var(--button-ink,#fff);border-color:var(--accent)}.button.danger{color:var(--danger)}.button:disabled{opacity:.6;cursor:wait}

.onboarding-body{padding:20px 24px;max-width:760px}.onboarding-body h2{font-size:19px;margin:0 0 8px}.onboarding-body p{color:var(--muted);font-size:13px;line-height:1.7}.host-picker{display:flex;flex-wrap:wrap;gap:8px;margin:18px 0}.host-picker [aria-pressed=true]{background:var(--selected,var(--shell-button));color:var(--accent);border-color:var(--accent)}.step-picker{display:flex;flex-wrap:wrap;gap:8px;margin:26px 0 20px;border-bottom:1px solid var(--line)}.step-picker button{padding:10px 12px;font-size:12px;color:var(--muted);background:none;border:0;border-bottom:2px solid transparent;cursor:pointer}.step-picker [aria-selected=true]{color:var(--accent);border-color:var(--accent)}.step-content{min-height:175px}.step-content h3{font-size:16px}.step-content .button{margin:8px 8px 8px 0}details{margin-top:20px;font-size:12px;color:var(--muted)}summary{cursor:pointer;padding:8px 0}code{display:block;overflow-wrap:anywhere;padding:12px;background:var(--subtle);border-radius:7px}.feedback,blockquote{margin:14px 0;padding:12px 14px;border-radius:8px;background:var(--selected,var(--shell-button));font-size:13px;line-height:1.7;overflow-wrap:anywhere}.managed ul{padding:0;list-style:none}.managed li{display:flex;justify-content:space-between;align-items:center;gap:12px;padding:12px 0;border-top:1px solid var(--line)}.managed small{display:block;margin-top:5px}dialog{width:min(500px,calc(100vw - 32px));padding:26px;border:1px solid var(--line);border-radius:14px;background:var(--panel);color:var(--ink)}dialog::backdrop{background:rgba(17,19,16,.36)}dialog h2{font-size:19px;margin-top:0}dialog p{font-size:13px;line-height:1.7}dialog label{display:block;margin-top:16px;font-size:12px}dialog input,dialog select{box-sizing:border-box;width:100%;margin-top:8px;padding:10px;border:1px solid var(--line);border-radius:7px;background:var(--subtle);color:var(--ink)}.dialog-actions,.secret-actions{display:flex;flex-wrap:wrap;justify-content:flex-end;gap:8px;margin-top:20px}.error{color:var(--danger)!important}button:focus-visible,summary:focus-visible{outline:2px solid var(--accent);outline-offset:3px}@media(max-width:850px){.onboarding-body{padding:16px}}
</style>
