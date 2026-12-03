<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useHostStore } from '../platform/hostStore'
import { createLocalMembersClient, LocalMemberError } from '../platform/localMembers'
import type { LocalMember } from '../platform/localMembers'
const host=useHostStore(),api=createLocalMembersClient()
const isWeb=new URLSearchParams(window.location.search).get('host')!=='desktop'
const allowed=computed(()=>isWeb&&host.connected&&host.identity.roles?.includes('admin')===true)
const opened=ref(false),items=ref<readonly LocalMember[]>([]),next=ref(''),loading=ref(false),busy=ref(false),error=ref(''),notice=ref('')
const dialog=ref<HTMLDialogElement>(),mode=ref<'create'|'secret'|'reissue'|'disable'|'unknown'>('create'),name=ref(''),secret=ref(''),target=ref<LocalMember>(),creationKey=ref(''),opener=ref<HTMLElement>()
let epoch=0,controller=new AbortController(),disposed=false
const labels:Record<LocalMember['status'],string>={pending:'待激活',expired:'激活码已过期',active:'已激活',disabled:'已停用'}
const invitation=computed(()=>secret.value&&target.value?`Studio 地址：${window.location.origin}/\n用户名：${target.value.username}\n激活码：${secret.value}`:'')
function failure(e:unknown){return e instanceof LocalMemberError?({login:'请重新登录 Studio。',denied:'当前账号不能管理成员。',conflict:mode.value==='create'?'该用户名不可用，或请求结果已变化。请先查看成员列表。':'成员状态已变化，请重新读取后操作。',activation:'激活信息无效。',invalid:'请检查用户名或提交内容。',unavailable:'暂时无法确认操作结果，请先重新读取成员列表。'}[e.code]):'暂时无法连接，请先重新读取成员列表。'}
function clearSecret(){secret.value='';const box=document.getElementById('member-invitation') as HTMLTextAreaElement|null;if(box)box.value=''}
function onClose(){
 const uncertain=busy.value
 epoch++;controller.abort();controller=new AbortController();busy.value=false;loading.value=false;clearSecret();target.value=undefined;creationKey.value='';error.value=''
 if(uncertain)notice.value='操作结果需要核对，请查看成员列表；未取回的激活码可重新生成。'
 opener.value?.focus()
 if(allowed.value&&opened.value&&!disposed)void load()
}
function close(){clearSecret();dialog.value?.close()}
async function load(append=false){
 if(!allowed.value||!opened.value||document.hidden||disposed)return
 const current=epoch,signal=controller.signal;loading.value=true;error.value=''
 try{const page=await api.list(signal,append?next.value:'');if(current!==epoch)return;items.value=append?[...items.value,...page.items]:page.items;next.value=page.next}
 catch(e){if(current===epoch&&!signal.aborted)error.value=failure(e)}finally{if(current===epoch)loading.value=false}
}
function begin(kind:'create'|'reissue'|'disable',event:Event,m?:LocalMember){
 if(!allowed.value||busy.value)return
 opener.value=event.currentTarget as HTMLElement;clearSecret();target.value=m;mode.value=kind;name.value='';error.value='';notice.value='';creationKey.value=crypto.randomUUID();dialog.value?.showModal()
}
async function save(){
 if(busy.value||!allowed.value)return
 const current=epoch,signal=controller.signal;busy.value=true;error.value=''
 try{
  const result=mode.value==='create'?await api.create(name.value.trim().toLowerCase(),creationKey.value,signal):await api.update(target.value!,mode.value==='reissue'?'activation':'disable',signal)
  if(current!==epoch||document.hidden||!dialog.value?.open)return
  target.value=result.member
  if(result.activation_code){secret.value=result.activation_code;mode.value='secret'}else if(mode.value==='disable'){busy.value=false;close();notice.value='成员已停用，其本工作区连接密钥已失效。'}else{mode.value='unknown';notice.value='账号已添加，激活码未取回。请在列表中明确生成新激活码。'}
  await load()
 }catch(e){if(current===epoch&&!signal.aborted){error.value=failure(e);if(!(e instanceof LocalMemberError)||e.code==='unavailable'){mode.value='unknown';await load()}}}
 finally{if(current===epoch)busy.value=false}
}
async function copy(){
 const current=epoch
 try{await navigator.clipboard.writeText(invitation.value);if(current===epoch&&secret.value)notice.value='已复制，请通过团队私密渠道交给成员。'}catch{if(current===epoch)notice.value='复制未成功，请在上方文本框中手动选择复制。'}
}
function reset(){epoch++;controller.abort();controller=new AbortController();clearSecret();dialog.value?.close();items.value=[];next.value='';busy.value=false;loading.value=false;error.value='';notice.value='';target.value=undefined;creationKey.value=''}
async function hidden(){if(document.hidden)reset();else if(opened.value){await host.fetchSession(()=>false);if(allowed.value)void load()}}
watch(()=>[host.identity.user_id,host.identity.organization_id,host.identity.session_id,host.connected,allowed.value].join(':'),()=>{reset();if(opened.value)void load()})
document.addEventListener('visibilitychange',hidden)
onBeforeUnmount(()=>{disposed=true;reset();document.removeEventListener('visibilitychange',hidden)})
</script>

<template>
 <section v-if="allowed" class="settings-card member-card" aria-label="成员管理">
  <details @toggle="opened=($event.target as HTMLDetailsElement).open;if(opened)load()">
   <summary>成员管理</summary>
   <div class="body">
    <div class="heading"><p>添加本工作区的普通成员，由成员自己设置密码。</p><button class="button primary" :disabled="busy" @click="begin('create',$event)">添加成员</button></div>
    <p v-if="loading" role="status">正在读取成员…</p>
    <div v-if="error && !dialog?.open" class="error" role="alert"><p>{{ error }}</p><button class="button" @click="load()">重新读取</button></div>
    <p v-else-if="!loading&&!items.length">还没有本地成员。</p>
    <ul v-if="items.length" class="members"><li v-for="item in items" :key="item.user_id"><div><strong>{{ item.username }}</strong><p>{{ labels[item.status] }}<span v-if="item.status==='pending'"> · 激活码于 {{ new Date(item.activation_expires_at).toLocaleString() }} 到期</span></p></div><div class="actions"><button v-if="['pending','expired'].includes(item.status)" class="button" :disabled="busy" @click="begin('reissue',$event,item)">生成新激活码</button><button v-if="item.status!=='disabled'" class="button" :disabled="busy" @click="begin('disable',$event,item)">停用</button></div></li></ul>
    <button v-if="next" class="button" :disabled="loading" @click="load(true)">加载更多</button>
    <p v-if="notice&&!dialog?.open" role="status">{{ notice }}</p>
   </div>
  </details>
  <Teleport to="body"><dialog ref="dialog" class="members-dialog" :aria-labelledby="'member-dialog-title'" @close="onClose" @cancel="clearSecret">
   <div class="dialog-head"><h2 id="member-dialog-title">{{ {create:'添加成员',secret:'把激活信息交给成员',reissue:'生成新激活码？',disable:'停用成员？',unknown:'请先核对成员列表'}[mode] }}</h2><button class="button" aria-label="关闭" @click="close">关闭</button></div>
   <form v-if="mode==='create'" @submit.prevent="save"><label for="member-username">用户名</label><input id="member-username" v-model="name" autocomplete="off" minlength="3" maxlength="64" pattern="[a-zA-Z0-9][a-zA-Z0-9_.@-]{2,63}" required placeholder="例如 team-member" :disabled="busy"><p>成员将用此用户名登录 Studio，不会自动加入 Hub。</p><p v-if="error" class="error" role="alert">{{ error }}</p><div class="actions"><button class="button" type="button" :disabled="busy" @click="close">取消</button><button class="button primary" :disabled="busy">{{ busy?'正在添加…':'添加并生成激活码' }}</button></div></form>
   <template v-else-if="mode==='secret'"><p>请通过团队私密渠道交给 {{ target?.username }}。激活码有效期为 24 小时，只能使用一次，关闭后不再显示。</p><label for="member-invitation">激活信息</label><textarea id="member-invitation" :value="invitation" readonly autocomplete="off" spellcheck="false" rows="4"/><p>成员打开 Studio，点击“首次使用？激活账号”，设置自己的密码。</p><p role="status">{{ notice }}</p><div class="actions"><button class="button" @click="copy">复制激活信息</button><button class="button primary" @click="close">我已保存</button></div></template>
   <template v-else-if="mode==='unknown'"><p>操作结果需要核对。请先查看成员列表，已添加但未取回的激活码可由你明确重新生成。不要重复添加账号。</p><button class="button primary" @click="close();load()">查看成员列表</button></template>
   <template v-else><p v-if="mode==='reissue'">{{ target?.username }} 的旧激活码会立即失效，新码有效期为 24 小时。</p><p v-else>{{ target?.username }} 将无法继续使用本工作区，其连接密钥也会失效。已有项目和成果会保留。</p><p v-if="error" class="error" role="alert">{{ error }}</p><div class="actions"><button class="button" :disabled="busy" @click="close">取消</button><button class="button" :class="mode==='disable'?'danger':'primary'" :disabled="busy" @click="save">{{ busy?'正在提交…':mode==='reissue'?'生成新激活码':'停用成员' }}</button></div></template>
  </dialog></Teleport>
 </section>
</template>

<style scoped>
.member-card{margin-bottom:20px;max-width:760px;border-radius:12px;background:var(--shell-panel);box-shadow:var(--vf-shadow-card);overflow:hidden}.member-card summary{padding:16px 20px;font-weight:650;cursor:pointer}.body{padding:0 20px 20px}.heading,.members li{display:flex;align-items:center;justify-content:space-between;gap:16px}.members{list-style:none;margin:14px 0;padding:0}.members li{padding:14px 0;border-top:1px solid var(--line)}p{font-size:12px;color:var(--muted);line-height:1.7;margin:8px 0}.members strong{overflow-wrap:anywhere}.members-dialog{box-sizing:border-box;width:min(500px,calc(100vw - 32px));padding:26px;border:0;border-radius:14px;background:var(--panel);color:var(--ink);box-shadow:var(--vf-shadow-modal)}.members-dialog::backdrop{background:rgba(17,19,16,.36);backdrop-filter:blur(3px)}.dialog-head{display:flex;justify-content:space-between;align-items:center;gap:16px;margin-bottom:14px}.dialog-head h2{font-size:19px;margin:0}.members-dialog label{display:block;font-size:13px;margin:14px 0 6px}.members-dialog input,.members-dialog textarea{box-sizing:border-box;width:100%;padding:10px;border:1px solid var(--line-strong);border-radius:7px;background:var(--subtle);color:var(--ink);font:inherit}.members-dialog textarea{font:12px/1.6 ui-monospace,monospace;resize:vertical;overflow-wrap:anywhere}.actions{display:flex;justify-content:flex-end;gap:10px;flex-wrap:wrap;margin-top:14px}.button{border:1px solid var(--line-strong);border-radius:7px;padding:7px 14px;font-size:12px;background:transparent;color:var(--ink);white-space:nowrap}.primary{background:var(--accent);color:var(--button-ink);border-color:var(--accent)}.danger{color:var(--danger);border-color:var(--danger)}.error{color:var(--danger)}button:disabled{opacity:.55;cursor:not-allowed}@media(max-width:700px){.heading,.members li{align-items:flex-start;flex-direction:column}.body{padding:0 16px 16px}.actions{justify-content:flex-start}}
</style>
