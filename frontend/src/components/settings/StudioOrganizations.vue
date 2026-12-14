<script setup lang="ts">
import {computed, onMounted, onBeforeUnmount, ref} from 'vue'
import {createDashboardWebClient} from '../../app-dashboard/web-client'
import {createLocalMembersClient, type LocalMember} from '../../platform/localMembers'
import {uuidv7} from '../../platform/mcp'
import {projectOwnership,permissionSources,departureImpact,departureRequest,labels,type Invitation,type Project,type Group} from '../../platform/projectAccess'
const props=defineProps<{admin:boolean;user:string}>()
const groups=ref<Group[]>([]), members=ref<LocalMember[]>([]), projects=ref<Project[]>([])
const selected=ref(''), mode=ref<'share'|'member'>('share'), creating=ref(false), name=ref('')
const target=ref(''), role=ref('reader'), busy=ref(false), problem=ref(''), notice=ref('')
const current=computed(()=>groups.value.find(g=>g.group_id===selected.value))
const invites=ref<Invitation[]>([]), selectedProject=ref(''), recipient=ref(''), directRole=ref('reader')
const leaving=ref(''), revoke=ref<string[]>([])
const ownership=computed(()=>projectOwnership(projects.value))
const manageable=computed(()=>ownership.value.owned)
const direct=computed(()=>invites.value.filter(i=>i.project_id===selectedProject.value))
const eligible=computed(()=>members.value.filter(m=>m.status==='active' && m.user_id!==props.user && !direct.value.some(i=>i.member_id===m.user_id)))
const leavingInvites=computed(()=>invites.value.filter(i=>i.member_id===leaving.value && manageable.value.some(p=>p.project_id===i.project_id)))
const impact=computed(()=>current.value?departureImpact(current.value,groups.value,projects.value,invites.value,leaving.value,revoke.value,props.user):[])
const projectName=(id:string)=>projects.value.find(p=>p.project_id===id)?.name||'当前无权查看的作品'
const memberName=(id:string)=>id===props.user?'我':members.value.find(m=>m.user_id===id)?.username||'已离开团队的成员'
function summary(project:string,member:string) {
 const result=permissionSources(groups.value,invites.value,project,member)
 return result.sources.length ? labels[result.role]+'（'+result.sources.join('、')+'）' : '无其他授权'
}
const access=computed(()=>mode.value==='share'?current.value?.grants:current.value?.members)
const choices=computed(()=>mode.value==='share'
 ? manageable.value.map(p=>({id:p.project_id,name:p.name}))
 : members.value.filter(m=>m.status==='active'&&m.user_id!==props.user).map(m=>({id:m.user_id,name:m.username})))
function display(id:string) {
 return mode.value==='share'?projectName(id):memberName(id)
}
const client=createDashboardWebClient(location.origin)
const controller=new AbortController(), signal=controller.signal
let session=''
async function call<T>(path:string,body:Record<string,string|number|Record<string,string>>) {
 const res=await client.request(session,{path:'/api/v1/project/'+path,method:'POST',body},signal)
 if(res.status!==200) throw Error(res.status===409?'组织已更新或有操作尚未结束，请刷新核对。':res.status===403?'当前账号无权执行此操作。':'请求未完成，请刷新核对。')
 return res.data as T
}
function choose(id:string,tab:'share'|'member'='share'){
 leaving.value='';revoke.value=[];selected.value=id;mode.value=tab;target.value='';role.value='reader';notice.value=''
}
async function refresh(){
 const info=await call<{groups:Group[];direct:Invitation[];can_manage:boolean}>('collaboration',{action:'list'})
 if (info.can_manage!==props.admin || !Array.isArray(info.groups) || !Array.isArray(info.direct)) throw Error('成员身份已变化，请重新打开设置。')
 invites.value=info.direct
 groups.value=info.groups
 if (!current.value) choose(info.groups[0]?.group_id||'')
}
async function load(){
 if (busy.value) return
 busy.value=true; problem.value='';notice.value=''
 leaving.value='';revoke.value=[];recipient.value='';target.value=''
 if(session){const previous=session;session='';void client.close(previous).catch(()=>{})}
 try{
  if(!session){
   const installations=(await client.installations(signal)).filter(a=>a.appId==='project')
   if(installations.length!==1) throw Error('请核对项目应用安装状态。')
   const opened=await client.open(installations[0].installationId,signal)
   session=opened.launch.dashboardSessionId
   if(signal.aborted){void client.close(session).catch(()=>{});return}
  }
  const items:Project[]=[]
  let cursor=''
  do{
   const page=await call<{items:Project[];next_cursor:string}>('list',{limit:50,...(cursor?{cursor}:{})})
   if(page.next_cursor && page.next_cursor<=cursor) throw Error('项目分页未继续。')
   items.push(...page.items);cursor=page.next_cursor
  }while(cursor)
  projects.value=items
  if (!manageable.value.some(p=>p.project_id===selectedProject.value)) selectedProject.value=manageable.value[0]?.project_id||''
  if(props.admin){
   const roster=createLocalMembersClient(), all:LocalMember[]=[]
   let after=''
   do{
    const page=await roster.list(signal,after)
    all.push(...page.items);after=page.next
   }while(after)
   members.value=all
  }
  await refresh()
 }catch{
   const legacy=props.admin && ownership.value.incomplete
   groups.value=[];members.value=[];projects.value=[];invites.value=[]
   problem.value=legacy?'当前项目服务未提供完整的归属信息，请在服务更新后刷新。':'暂时无法读取组织与作品，请刷新重试。'
  }
 finally{busy.value=false}
}
async function save(action:'create'|'share'|'member',id='',value=''){
 if(!props.admin||busy.value)return
 const group=action==='create'?uuidv7():current.value?.group_id
 if(!group)return
 busy.value=true;problem.value='';notice.value=''
 try{
  if(action==='member'&&value==='none'){
   if(id!==leaving.value||!current.value)return
   await call('collaboration',departureRequest(current.value,id,leavingInvites.value,revoke.value))
  } else await call('collaboration',action==='create'?{action,group_id:group,name:name.value.trim()}:
   {action,group_id:group,revision:current.value!.revision,role:value,[action==='share'?'project_id':'member_id']:id})
  await refresh()
  choose(group,action==='create'?'share':action)
  name.value='';creating.value=false;notice.value=action==='create'?'已建立组织，可以关联已有项目。':'已更新当前组织的授权。'
 }catch(e){problem.value=e instanceof Error && /^(组织|当前账号|请求)/.test(e.message)?e.message:'未确认保存结果，请刷新核对。'}
 finally{busy.value=false}
}
async function invite(member:string,value:string,change=uuidv7()) {
 if(!props.admin||!member||busy.value||!selectedProject.value)return
 busy.value=true;notice.value='';problem.value=''
 try{
  const receipt=await call<{change_id:string;state:string}>('collaboration',{action:'direct',project_id:selectedProject.value,member_id:member,change_id:change,role:value})
  if(receipt.change_id!==change||!['pending','completed'].includes(receipt.state))throw Error()
  await refresh()
  recipient.value='';directRole.value='reader'
  const now=direct.value.find(entry=>entry.member_id===member)
  if (receipt.state==='pending'&&now?.change_id===change) notice.value='仍有工作进行中，可稍后继续核对。'
  else if ((now?.role||'none')===value) notice.value=memberName(member)+' · '+summary(selectedProject.value,member)
  else problem.value='邀请已变化，请核对最新授权。'
 }catch{problem.value='未确认邀请结果，请刷新核对。'}
 finally{busy.value=false}
}
onMounted(load)
onBeforeUnmount(()=>{controller.abort();if(session)void client.close(session).catch(()=>{})})
</script>
<template>
<section class="org" :aria-busy="busy">
 <header><h2>{{ admin?'组织权限管理':'我的组织' }}</h2>
  <button :disabled="busy" @click="load">刷新</button>
  <button v-if="admin" :disabled="busy" @click="creating=!creating">{{ creating?'取消':'＋ 新建组织' }}</button>
 </header>
 <form v-if="creating" @submit.prevent="save('create')"><input v-model="name" maxlength="80" placeholder="组织名称" aria-label="组织名称" /><button :disabled="busy||!name.trim()">建立组织</button></form>
 <p role="alert" v-if="problem">{{ problem }}</p>
 <p role="status" v-if="notice">{{ notice }}</p>
 <p v-if="admin && ownership.incomplete" role="status">部分项目尚未返回所有者信息，暂时无法为这些项目授权。请在项目服务更新后刷新。</p>
 <div class="org-layout">
  <nav aria-label="选择组织">
   <button v-for="g in groups" :key="g.group_id" :aria-pressed="selected===g.group_id" :disabled="busy" @click="choose(g.group_id)">{{g.name}}<small>{{Object.keys(g.grants).length}} 个项目</small></button>
  </nav>
  <div v-if="current">
   <h3>{{current.name}}</h3>
   <header><button :aria-pressed="mode==='share'" :disabled="busy" @click="choose(selected)">项目授权</button>
    <button v-if="admin" :aria-pressed="mode==='member'" :disabled="busy" @click="choose(selected,'member')">组织成员</button></header>
   <form v-if="admin" @submit.prevent="save(mode,target,role)">
    <select v-model="target" aria-label="授权对象"><option value="" disabled>{{mode==='share'?'选择已有项目':'选择已激活成员'}}</option>
     <option v-for="c in choices.filter(c=>!access?.[c.id])" :value="c.id" :key="c.id">{{ c.name }}</option>
    </select>
    <select v-model="role" aria-label="授权级别"><option v-for="k in mode==='share'?['reader','editor']:['reader','editor','creator']" :key="k" :value="k">{{ labels[k] }}</option></select>
    <button :disabled="!target||busy">{{mode==='share'?'关联项目':'添加成员'}}</button>
   </form>
   <p v-if="!Object.keys(access||{}).length">{{mode==='share'?'暂无关联项目':'尚未添加成员'}}</p>
   <div v-for="(v,id) in access" :key="id" class="grant">
    <strong>{{display(id)}}</strong>
    <template v-if="admin && (mode==='member'||choices.some(c=>c.id===id))">
     <select :value="v" :aria-label="display(id)+'权限'" :disabled="busy" @change="save(mode,id,($event.target as HTMLSelectElement).value); ($event.target as HTMLSelectElement).value=v">
      <option v-for="k in mode==='share'?['reader','editor']:['reader','editor','creator']" :key="k" :value="k">{{labels[k]}}</option>
     </select>
     <button :disabled="busy" @click="mode==='share'?save('share',id,'none'):(leaving=id,revoke=[])">{{mode==='share'?'解除关联':'移出组织'}}</button>
    </template>
    <span v-else>{{labels[v]}}</span>
    <form v-if="mode==='member' && leaving===id && admin" class="departure" @submit.prevent="save('member',id,'none')">
     <strong>移出 {{memberName(id)}} 后，将收回本组织授予的权限。</strong>
     <p>以下是你管理的项目。直接邀请默认保留，勾选才会一并撤回。其他组织和所有权不受影响。</p>
     <div class="impacts" aria-live="polite">
      <div v-for="item in impact" :key="item.project.project_id" class="impact">
       <strong>{{item.project.name}}</strong>
       <span>{{labels[item.before.role]}} → {{item.after.role==='none'?'失去访问权':labels[item.after.role]}}</span>
       <small v-if="item.after.sources.length">保留 · {{item.after.sources.join('、')}}</small>
       <label v-if="item.revokeAllowed">
        <input type="checkbox" :value="item.project.project_id" v-model="revoke" :disabled="busy" :aria-label="'同时撤回《'+item.project.name+'》的直接邀请'">
        同时撤回直接邀请
       </label>
       <small v-else-if="item.invitation?.pending">直接邀请正在变更，需核对结果。</small>
      </div>
     </div>
     <small v-if="id===user">移出后仍保留自己创建作品的所有权。</small>
     <small v-else-if="!impact.length">你管理的项目中没有该成员的相关授权。</small>
     <footer><button type="button" :disabled="busy" @click="leaving=''">取消</button><button :disabled="busy">确认移出</button></footer>
    </form>
   </div>
  </div>
  <p v-else-if="!busy&&!problem">还没有可查看的组织。</p>
 </div>
 <section v-if="admin && manageable.length" class="direct">
  <h3>单个项目邀请</h3>
  <p>仅对这部作品生效，无需加入组织。撤回邀请后，成员仍可通过其他组织访问获授权的作品。</p>
  <form @submit.prevent="invite(recipient,directRole)">
   <select v-model="selectedProject" aria-label="选择授权作品" :disabled="busy" @change="recipient='';directRole='reader'">
    <option v-for="p in manageable" :key="p.project_id" :value="p.project_id">{{p.name}}</option>
   </select>
   <select v-model="recipient" aria-label="邀请成员" :disabled="busy"><option value="" disabled>选择成员</option>
    <option v-for="m in eligible" :key="m.user_id" :value="m.user_id">{{m.username}}</option></select>
   <select v-model="directRole" aria-label="邀请权限" :disabled="busy"><option value="reader">可查看</option><option value="editor">可编辑</option></select>
   <button :disabled="!recipient||busy">邀请</button>
  </form>
  <div v-for="i in direct" :key="i.member_id" class="grant">
   <strong>{{memberName(i.member_id)}}<small>{{summary(i.project_id,i.member_id)}}</small></strong>
   <button v-if="i.pending" :disabled="busy" @click="invite(i.member_id,i.pending,i.change_id)">继续核对{{i.pending==='none'?'撤回':labels[i.pending]}}</button>
   <template v-else>
    <select :value="i.role" :aria-label="memberName(i.member_id)+'直接邀请权限'" :disabled="busy" @change="invite(i.member_id,($event.target as HTMLSelectElement).value); ($event.target as HTMLSelectElement).value=i.role">
     <option value="reader">可查看</option><option value="editor">可编辑</option>
    </select>
    <button :disabled="busy" @click="invite(i.member_id,'none')">撤回邀请</button>
   </template>
  </div>
 </section>
 <section v-else-if="!admin&&invites.length" class="direct"><h3>直接邀请我的项目</h3>
  <p v-for="i in invites" :key="i.project_id">{{projectName(i.project_id)}} · {{summary(i.project_id,i.member_id)}}</p>
 </section>
</section>
</template>
<style scoped>
.impacts {max-height:36vh;overflow:auto}
.impact {display:grid;grid-template-columns:minmax(0,1fr) auto;align-items:center;gap:6px 14px;padding:10px 0;border-top:1px solid var(--line);overflow-wrap:anywhere}
.impact small,.impact label {grid-column:1/-1}
.impact span {font-weight:550}

.org {color:var(--ink);padding:clamp(12px,2vw,30px)}
header,form,.grant {display:flex;align-items:center;gap:12px;flex-wrap:wrap;margin-bottom:16px}
h2,strong {margin:0 auto 0 0;overflow-wrap:anywhere}
h3 {margin-top:0}
input,select,button {color:inherit;background:var(--shell-panel);border:1px solid var(--line);padding:9px 13px;border-radius:8px;max-width:100%;font:inherit}
button,select {cursor:pointer}
button[aria-pressed=true],button:hover:not(:disabled) {background:var(--selected);color:var(--accent)}
button:disabled {opacity:.6}
.org-layout {display:grid;grid-template-columns:minmax(148px,24%) minmax(0,1fr);gap:24px;margin-top:24px}
nav {max-height:55vh;overflow:auto}
nav button {width:100%;text-align:left;overflow-wrap:anywhere;margin-bottom:6px;border-color:transparent}
small {display:block;color:var(--muted);margin-top:6px}
.grant {border-top:1px solid var(--line);padding-top:16px}
.direct {border-top:1px solid var(--line);margin-top:22px;padding-top:22px}
.direct p,.departure p {color:var(--muted);font-size:14px;line-height:1.6}
.departure {display:grid;flex-basis:100%;gap:10px;padding:16px;background:var(--shell-panel);border-radius:12px}
.departure footer {display:flex;justify-content:flex-end;gap:8px}
.departure label {overflow-wrap:anywhere}
form select {max-width:min(100%,340px)}
</style>
