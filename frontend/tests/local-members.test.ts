import test from 'node:test'
import assert from 'node:assert/strict'
import {createLocalMembersClient,LocalMemberError} from '../src/platform/localMembers.ts'
const id='019abd45-1234-7123-8123-123456789abc',key='9e86f276-fadc-486c-9351-578bb5531e25'
const member=()=>({user_id:id,username:'new-member',status:'pending' as const,activation_expires_at:'2026-12-03T00:00:00Z',revision:1})
const json=(v:unknown,status=200)=>new Response(JSON.stringify(v),{status,headers:{'Content-Type':'application/json'}})
const signal=()=>new AbortController().signal

test('member creation and activation keep credentials in same-origin request bodies',async()=>{
 const calls:Array<{path:string;options:RequestInit}>=[]
 const api=createLocalMembersClient((async(path,options)=>{calls.push({path:String(path),options:options!});return String(path).includes('member-activation')?json({activated:true,username:'new-member'},201):json({member:member(),created:true,activation_code:'X'.repeat(43)},201)}) as typeof fetch)
 const created=await api.create('new-member',key,signal());assert.equal(created.activation_code,'X'.repeat(43))
 await api.activate('NEW-MEMBER','X'.repeat(43),'fixture-password-only',signal())
 assert.equal(calls[0].path,'/studio/local-members/v1');assert.equal(new Headers(calls[0].options.headers).get('Idempotency-Key'),key)
 assert.deepEqual(JSON.parse(calls[1].options.body as string),{username:'new-member',activation_code:'X'.repeat(43),password:'fixture-password-only'})
 for(const call of calls){assert.equal(call.options.credentials,'same-origin');assert.equal(call.options.cache,'no-store');assert.equal(call.options.referrerPolicy,'no-referrer');assert.equal(new Headers(call.options.headers).has('Authorization'),false);assert.equal(call.path.includes('XXXX'),false);assert.equal(call.path.includes('fixture-password'),false)}
})
test('member metadata and replay responses reject leaked codes and unexpected claims',async()=>{
 for(const value of [{items:[{...member(),activation_code:'X'.repeat(43)}]},{items:[{...member(),role:'admin'}]},{items:[member(),member()]},{items:[],next:id},{items:[{...member(),revision:0}]}]){
  await assert.rejects(createLocalMembersClient((async()=>json(value)) as typeof fetch).list(signal()),LocalMemberError)
 }
 const retry=createLocalMembersClient((async()=>json({member:member(),created:false})) as typeof fetch)
 assert.equal((await retry.create('new-member',key,signal())).activation_code,undefined)
 const leaked=createLocalMembersClient((async()=>json({member:member(),created:false,activation_code:'X'.repeat(43)})) as typeof fetch)
 await assert.rejects(leaked.create('new-member',key,signal()),LocalMemberError)
})
test('member mutations preserve target identity and expected revision',async()=>{
 const api=createLocalMembersClient((async(path,options)=>{assert.equal(path,'/studio/local-members/v1/'+id+'/disable');assert.equal(new Headers(options?.headers).get('If-Match'),'"1"');return json({member:{...member(),status:'disabled',revision:2},created:false})}) as typeof fetch)
 assert.equal((await api.update(member(),'disable',signal())).member.status,'disabled')
 for(const change of [{user_id:'019abd45-1234-7123-8123-123456789abd'},{username:'different'},{revision:1},{status:'active'}]){
  const bad=createLocalMembersClient((async()=>json({member:{...member(),status:'disabled',revision:2,...change},created:false})) as typeof fetch)
  await assert.rejects(bad.update(member(),'disable',signal()),LocalMemberError)
 }
})
test('activation failures and cancellation do not repeat state-changing requests',async()=>{
 let count=0;const api=createLocalMembersClient((async()=>{count++;return json({activated:true,username:'new-member'})}) as typeof fetch)
 const stopped=new AbortController();stopped.abort()
 await assert.rejects(api.activate('new-member','X'.repeat(43),'fixture-password-only',stopped.signal));assert.equal(count,0)
 await assert.rejects(api.activate('new-member','X'.repeat(43),'中'.repeat(25),signal()),LocalMemberError);assert.equal(count,0)
 const denied=createLocalMembersClient((async()=>json({code:'ACTIVATION_INVALID'},400)) as typeof fetch)
 await assert.rejects(denied.activate('new-member','X'.repeat(43),'fixture-password-only',signal()),e=>e instanceof LocalMemberError&&e.code==='activation')
})
