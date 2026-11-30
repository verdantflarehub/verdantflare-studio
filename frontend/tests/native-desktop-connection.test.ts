import test from 'node:test'
import assert from 'node:assert/strict'
import { createNativeConnectionClient } from '../src/platform/nativeDesktopConnection.ts'
import { parseNativeReturn, parseOAuthEntry, createDesktopOAuthClient } from '../src/platform/desktopOAuth.ts'
import { createDesktopConnectionsClient, DesktopConnectionError, validateConnectionPage } from '../src/platform/desktopConnections.ts'
const id='019abd45-1234-7123-8123-123456789abc', prep='019abd45-1234-7123-8123-123456789abd', intent='019abd45-1234-7123-8123-123456789abe'
const origin='https://studio.example.invalid', clock=Date.parse('2026-11-24T00:00:00Z')
const proof=()=>({csrf_id:id,csrf_token:'A'.repeat(43),expires_at:new Date(clock+240000).toISOString()})
const signal=()=>new AbortController().signal
const created=()=>({schema_version:2,connection_id:id,station_id:id,organization_id:id,owner_user_id:id,device_id:'fixture-device',host_product_id:'workbuddy',scope_id:'workbuddy-b01-v1',environment_ref:'dev',revision:1,authorization_epoch:1,label:'WorkBuddy',mcp_resource:origin+'/mcp/desktop/'+id,deleted_at:null,intent_id:null,release_id:null,manifest_sha256:null,connection_mode:'native_mcp',native_preparation_id:prep})
const material=()=>({...created(),verification:null,checks:['installed','loaded','connected','capabilities_ready'].map(kind=>({kind,status:'pending',observations:[]}))})
const json=(value:unknown,status=200)=>new Response(JSON.stringify(value),{status,headers:{'Content-Type':'application/json',ETag:'"1"'}})
test('native return is strictly paired and never opens an OAuth consent request',()=>{
 const entry={native_preparation:prep,browser_intent:intent}
 assert.deepEqual(parseNativeReturn(entry),{kind:'request',preparationId:prep,intentId:intent})
 assert.deepEqual(parseOAuthEntry(entry),{kind:'none'})
 for(const value of [{native_preparation:prep},{...entry,oauth_request:id},{...entry,extra:'x'},{...entry,native_preparation:[prep,prep]},{...entry,browser_intent:[intent]},{...entry,native_preparation:prep.toUpperCase()}]){
  assert.deepEqual(parseNativeReturn(value),{kind:'invalid'});assert.deepEqual(parseOAuthEntry(value),{kind:'invalid'})
 }
})
test('v2 enforces explicit native null union and separate cursors while preserving pending materials',async()=>{
 const row=material();const page={schema_version:2,items:[row],next_cursor:'v2.fixture_cursor'}
 assert.equal(validateConnectionPage(page,20,2).items[0].release_id,null)
 assert.deepEqual(validateConnectionPage(page,20,2).items[0].checks.map(c=>c.status),Array(4).fill('pending'))
 for(const delta of [{release_id:''},{intent_id:id},{manifest_sha256:'a'.repeat(64)},{native_preparation_id:null},{connection_mode:undefined},{scope_id:'admin'},{host_product_id:'codex'}])assert.throws(()=>validateConnectionPage({...page,items:[{...row,...delta}]},20,2),DesktopConnectionError)
 assert.throws(()=>validateConnectionPage({...page,next_cursor:'legacy_cursor'},20,2),DesktopConnectionError)
 assert.throws(()=>validateConnectionPage(page),DesktopConnectionError)
 const paths:string[]=[];const c=createDesktopConnectionsClient(origin,(async p=>{paths.push(String(p));return json({...page,next_cursor:''})})as typeof fetch,()=>clock,2)
 await c.list(proof(),signal());assert.equal(paths[0],'/studio/desktop-connections/v2?limit=20')
})
test('native preparation and lost create response retry use original UUID key and Cookie-CSRF boundary',async()=>{
 const calls:Array<{path:string;options:RequestInit}>=[];let creates=0
 const c=createNativeConnectionClient(origin,(async(path,options)=>{
  calls.push({path:String(path),options:options!})
  if(String(path).endsWith('/preparations'))return json({schema_version:1,preparation_id:prep,expires_at:new Date(clock+240000).toISOString()},201)
  if(++creates===1)throw Error('response lost')
  return json(created(),200)
 })as typeof fetch,()=>clock)
 const p=await c.prepare(proof(),signal());assert.equal(p.preparation_id,prep)
 await assert.rejects(c.create(prep,proof(),signal()),DesktopConnectionError)
 const out=await c.create(prep,proof(),signal());assert.equal(out.connection_id,id)
 assert.equal(Object.hasOwn(out,'checks'),false);assert.equal(Object.hasOwn(out,'verification'),false)
 for(const call of calls){assert.equal(call.options.credentials,'same-origin');assert.equal(call.options.redirect,'error');assert.equal(call.options.cache,'no-store');assert(!new Headers(call.options.headers).has('Authorization'))}
 for(const call of calls.slice(1)){assert.equal(new Headers(call.options.headers).get('Idempotency-Key'),prep);assert.deepEqual(JSON.parse(call.options.body as string),{preparation_id:prep})}
 assert.deepEqual(JSON.parse(calls[0].options.body as string),{entry_ref:'workbuddy-default'})
})
test('native create refuses changed preparation, mismatched resource, release payload and forged readiness',async()=>{
 for(const delta of [{native_preparation_id:id},{release_id:'fake'},{manifest_sha256:'a'.repeat(64)},{mcp_resource:'https://other.invalid/'},{owner_user_id:'not-id'},{connection_mode:'managed_install'},{revision:0}]){
  const c=createNativeConnectionClient(origin,(async()=>json({...created(),...delta},201))as typeof fetch,()=>clock)
  await assert.rejects(c.create(prep,proof(),signal()),DesktopConnectionError)
 }
 const c=createNativeConnectionClient(origin,(async()=>json({...created(),checks:[{kind:'connected',status:'ready'}]},201))as typeof fetch,()=>clock)
 const out=await c.create(prep,proof(),signal());assert.equal(Object.hasOwn(out,'checks'),false)
})
test('native login uses only original preparation locator and preserves standard OAuth target path',async()=>{
 const bodies:unknown[]=[]
 const c=createDesktopOAuthClient((async(_path,options)=>{bodies.push(JSON.parse(options!.body as string));return json({intent_id:intent,state:'A'.repeat(43),expires_at:new Date(clock+240000).toISOString()},201)})as typeof fetch,()=>clock)
 await c.prepareNative!(prep,proof(),signal());await c.prepare(id,proof(),signal())
 assert.deepEqual(bodies,[{target_ref:'native:'+prep},{target_ref:'oauth:'+id}])
})
test('native media connections survive create, list and detail with their exact scope and pending state',async()=>{
 for(const scope_id of ['workbuddy-b01-v1','workbuddy-b02-v1','workbuddy-b03-v1']){
  const calls:Array<{path:string;options:RequestInit}>=[]
  const fetcher=(async(path,options)=>{
   calls.push({path:String(path),options:options!})
   if(options?.method==='POST')return json({...created(),scope_id},201)
   if(String(path).includes('?'))return json({schema_version:2,items:[{...material(),scope_id}],next_cursor:''})
   return json({...material(),scope_id})
  })as typeof fetch
  const native=createNativeConnectionClient(origin,fetcher,()=>clock)
  const reads=createDesktopConnectionsClient(origin,fetcher,()=>clock,2)
  assert.equal((await native.create(prep,proof(),signal())).scope_id,scope_id)
  assert.equal((await reads.list(proof(),signal())).items[0].scope_id,scope_id)
  const detail=await reads.detail(id,proof(),signal())
  assert.equal(detail.scope_id,scope_id)
  assert.equal(detail.mcp_resource,origin+'/mcp/desktop/'+id)
  assert.equal(detail.verification,null)
  assert.deepEqual(detail.checks.map(c=>c.status),Array(4).fill('pending'))
  assert.deepEqual(JSON.parse(calls[0].options.body as string),{preparation_id:prep})
  for(const call of calls){assert.equal(call.options.credentials,'same-origin');assert(!new Headers(call.options.headers).has('Authorization'))}
 }
})
test('unknown or aliased native media scopes are rejected consistently at create and read boundaries',async()=>{
 for(const scope_id of ['workbuddy-b04-v1','workbuddy-b03-v2','workbuddy-b03-v1\n','WORKBUDDY-B03-V1',null,{},['workbuddy-b03-v1']]){
  const native=createNativeConnectionClient(origin,(async()=>json({...created(),scope_id},201))as typeof fetch,()=>clock)
  await assert.rejects(native.create(prep,proof(),signal()),DesktopConnectionError)
  const reads=createDesktopConnectionsClient(origin,(async path=>String(path).includes('?')
   ?json({schema_version:2,items:[{...material(),scope_id}],next_cursor:''}):json({...material(),scope_id}))as typeof fetch,()=>clock,2)
  await assert.rejects(reads.list(proof(),signal()),DesktopConnectionError)
  await assert.rejects(reads.detail(id,proof(),signal()),DesktopConnectionError)
 }
})
