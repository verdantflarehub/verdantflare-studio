import test from 'node:test'
import assert from 'node:assert/strict'
import { createMCPCredentialsClient, MCPCredentialError } from '../src/platform/mcpCredentials.ts'

const id='019abd45-1234-7123-8123-123456789abc', key='019abd45-1234-7123-8123-123456789abd'
const item=()=>({credential_id:id,label:'WorkBuddy',client_id:'workbuddy',created_at:'2026-12-02T01:00:00Z',expires_at:'2027-01-01T01:00:00Z',revoked_at:null as string|null,revision:1})
const json=(value:unknown,status=200)=>new Response(JSON.stringify(value),{status,headers:{'Content-Type':'application/json'}})
const signal=()=>new AbortController().signal
test('credential API uses same-origin session, one-time secret, no credential in URLs or list',async()=>{
  const calls:Array<{path:string;options:RequestInit}>=[]
  const api=createMCPCredentialsClient((async(path,options)=>{calls.push({path:String(path),options:options!});return calls.length===1?json({items:[item()]}):json({credential:item(),created:true,secret:'X'.repeat(43)},201)}) as typeof fetch)
  const page=await api.list(signal());assert.equal(page.items.length,1);assert.equal(Object.hasOwn(page.items[0],'secret'),false)
  const result=await api.create('workbuddy','WorkBuddy',30,key,signal());assert.equal(result.secret,'X'.repeat(43))
  assert.equal(calls[1].path,'/studio/mcp-credentials/v1');assert.equal(new Headers(calls[1].options.headers).get('Idempotency-Key'),key)
  for(const call of calls){assert.equal(call.options.credentials,'same-origin');assert.equal(call.options.cache,'no-store');assert.equal(call.options.redirect,'error');assert.equal(call.options.referrerPolicy,'no-referrer');assert.equal(new Headers(call.options.headers).has('Authorization'),false);assert.equal(call.path.includes('XXXXX'),false)}
})
test('replayed creation has metadata only and new secret is rejected on replay',async()=>{
  const api=createMCPCredentialsClient((async()=>json({credential:item(),created:false})) as typeof fetch)
  const value=await api.create('workbuddy','WorkBuddy',30,key,signal());assert.equal(value.created,false);assert.equal(value.secret,undefined)
  const bad=createMCPCredentialsClient((async()=>json({credential:item(),created:false,secret:'X'.repeat(43)})) as typeof fetch)
  await assert.rejects(bad.create('workbuddy','WorkBuddy',30,key,signal()),MCPCredentialError)
})
test('owner metadata, creation and revoke replies fail closed on unexpected claims',async()=>{
  for(const value of [{items:[{...item(),secret:'leak'}]},{items:[item(),item()]},{items:[item()],next:key},{items:[{...item(),revision:0}]},{items:[{...item(),client_id:'unknown'}]}]){
    await assert.rejects(createMCPCredentialsClient((async()=>json(value)) as typeof fetch).list(signal()),MCPCredentialError)
  }
  const bad=createMCPCredentialsClient((async()=>json({credential:{...item(),client_id:'codex'},created:true,secret:'X'.repeat(43)})) as typeof fetch)
  await assert.rejects(bad.create('workbuddy','WorkBuddy',30,key,signal()),MCPCredentialError)
  const wrongRevoke=createMCPCredentialsClient((async()=>json({...item(),credential_id:key,revoked_at:'2026-12-02T02:00:00Z',revision:2})) as typeof fetch)
  await assert.rejects(wrongRevoke.revoke(item(),signal()),MCPCredentialError)
})
test('revocation uses exact expected revision and retains original credential identity',async()=>{
  const api=createMCPCredentialsClient((async(path,options)=>{assert.equal(path,'/studio/mcp-credentials/v1/'+id+'/revoke');assert.equal(new Headers(options?.headers).get('If-Match'),'"1"');return json({...item(),revoked_at:'2026-12-02T02:00:00Z',revision:2})}) as typeof fetch)
  const out=await api.revoke(item(),signal());assert.equal(out.credential_id,id);assert.equal(out.revision,2)
})
test('status failures are classified and aborted calls never dispatch',async()=>{
  for(const [status,code] of [[401,'login'],[403,'denied'],[409,'conflict'],[429,'limit'],[503,'unavailable']] as const){const api=createMCPCredentialsClient((async()=>json({},status)) as typeof fetch);await assert.rejects(api.list(signal()),e=>e instanceof MCPCredentialError&&e.code===code)}
  let count=0;const api=createMCPCredentialsClient((async()=>{count++;return json({items:[]})}) as typeof fetch);const abort=new AbortController();abort.abort();await assert.rejects(api.list(abort.signal));assert.equal(count,0)
})
