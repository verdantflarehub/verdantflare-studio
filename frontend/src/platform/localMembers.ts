export interface LocalMember { user_id: string; username: string; status: 'pending'|'expired'|'active'|'disabled'; activation_expires_at: string; revision: number }
export interface LocalMemberCreation { member: LocalMember; activation_code?: string; created: boolean }
export class LocalMemberError extends Error { constructor(readonly code: 'login'|'denied'|'conflict'|'activation'|'invalid'|'unavailable') { super('LOCAL_MEMBER_'+code.toUpperCase()) } }
const root='/studio/local-members/v1'
const id=/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const code=/^[A-Za-z0-9_-]{43}$/
const username=/^[a-z0-9][a-z0-9_.@-]{2,63}$/
const invalid=():never=>{throw new LocalMemberError('unavailable')}
function record(v:unknown):Record<string,unknown>{return v!==null&&typeof v==='object'&&!Array.isArray(v)?v as Record<string,unknown>:invalid()}
function exact(v:Record<string,unknown>,keys:string[]){if(Object.keys(v).some(k=>!keys.includes(k)))invalid()}
function member(v:unknown):LocalMember{
 const r=record(v);exact(r,['user_id','username','status','activation_expires_at','revision'])
 if(typeof r.user_id!=='string'||!id.test(r.user_id)||typeof r.username!=='string'||!username.test(r.username)||!['pending','expired','active','disabled'].includes(String(r.status))||typeof r.activation_expires_at!=='string'||!Number.isFinite(Date.parse(r.activation_expires_at))||!Number.isSafeInteger(r.revision)||(r.revision as number)<1)invalid()
 return Object.freeze(r) as unknown as LocalMember
}
export function createLocalMembersClient(transport:typeof fetch=fetch){
 async function call(path:string,method:string,signal:AbortSignal,body?:unknown,headers?:Record<string,string>){
  signal.throwIfAborted()
  const response=await transport(path,{method,signal,credentials:'same-origin',cache:'no-store',redirect:'error',referrerPolicy:'no-referrer',headers:{...(method==='POST'?{'Content-Type':'application/json'}:{}),...headers},...(body===undefined?{}:{body:JSON.stringify(body)})})
  signal.throwIfAborted()
  if(response.status===401)throw new LocalMemberError('login')
  if(response.status===403)throw new LocalMemberError('denied')
  if(response.status===409||response.status===412)throw new LocalMemberError('conflict')
  if(response.status===400){const error=await response.json().catch(()=>({}));throw new LocalMemberError(error?.code==='ACTIVATION_INVALID'?'activation':'invalid')}
  if(![200,201].includes(response.status)||response.redirected||response.headers.get('Content-Type')?.split(';')[0]!=='application/json')invalid()
  const raw=await response.text();signal.throwIfAborted();if(raw.length>128*1024)invalid()
  try{return JSON.parse(raw)}catch{invalid()}
 }
 function creation(v:unknown,secret:'new'|'reissue'|'none'):LocalMemberCreation{
  const r=record(v);exact(r,['member','activation_code','created']);const m=member(r.member)
  if(typeof r.created!=='boolean'||r.activation_code!==undefined&&(typeof r.activation_code!=='string'||!code.test(r.activation_code)))invalid()
  if(secret==='new'&&(r.created!==Boolean(r.activation_code))||secret==='reissue'&&!r.activation_code||secret==='none'&&r.activation_code!==undefined)invalid()
  if(r.activation_code&&m.status!=='pending')invalid()
  return {member:m,created:r.created as boolean, ...(r.activation_code?{activation_code:r.activation_code as string}:{})}
 }
 return {
  async list(signal:AbortSignal,after=''):Promise<{items:readonly LocalMember[];next:string}>{
   if(after&&!id.test(after))invalid();const r=record(await call(root+(after?'?after='+after:''),'GET',signal));exact(r,['items','next'])
   if(!Array.isArray(r.items)||r.items.length>50||r.next!==undefined&&(typeof r.next!=='string'||!id.test(r.next)))invalid()
   const items=(r.items as unknown[]).map(member)
   if(items.some((v,i)=>i>0&&v.user_id<=items[i-1].user_id||after&&v.user_id<=after)||r.next!==undefined&&r.next!==items.at(-1)?.user_id)invalid()
   return {items:Object.freeze(items),next:r.next as string||''}
  },
  async create(name:string,key:string,signal:AbortSignal){
   if(!username.test(name)||!/^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(key))throw new LocalMemberError('invalid')
   const out=creation(await call(root,'POST',signal,{username:name},{'Idempotency-Key':key}),'new');if(out.member.username!==name)invalid();return out
  },
  async update(m:LocalMember,action:'activation'|'disable',signal:AbortSignal){
   member(m);if(!['activation','disable'].includes(action))invalid();const out=creation(await call(root+'/'+m.user_id+'/'+action,'POST',signal,{}, {'If-Match':'"'+m.revision+'"'}),action==='activation'?'reissue':'none');if(out.created||out.member.user_id!==m.user_id||out.member.username!==m.username||out.member.revision!==m.revision+1||out.member.status!==(action==='activation'?'pending':'disabled'))invalid();return out
  },
  async activate(name:string,activationCode:string,password:string,signal:AbortSignal):Promise<void>{
   const bytes=new TextEncoder().encode(password).length
   if(!username.test(name.toLowerCase())||!code.test(activationCode))throw new LocalMemberError('activation')
   if([...password].length<12||bytes>72)throw new LocalMemberError('invalid')
   const r=record(await call('/studio/member-activation/v1','POST',signal,{username:name.toLowerCase(),activation_code:activationCode,password}));exact(r,['activated','username']);if(r.activated!==true||r.username!==name.toLowerCase())invalid()
  },
 }
}
