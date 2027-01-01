import test from 'node:test'
import assert from 'node:assert/strict'
import { createDashboardWebClient } from '../src/app-dashboard/web-client.ts'

const installationId = '01980000-0000-7000-8000-000000000001'
const sessionId = '01980000-0000-4000-8000-000000000002'
function opened() {
  return { context: { userId: 'user-one', organizationId: 'org-one', stationId: 'station-one', projectId: null,
    appId: 'sample', installationId, contextRevision: 'epoch-one' }, launch: {
    dashboardSessionId: sessionId, installationId, appId: 'sample', appVersion: '1.0.0', artifactDigest: 'sha256:' + 'a'.repeat(64),
    adapter: 'wujie', entryUrl: `/studio/dashboards/${sessionId}/assets/dashboard/index.html`, sdkVersion: '1.0.0',
    grantedCapabilities: ['app.request'], contextRevision: 'epoch-one', expiresAt: '2099-01-01T00:00:00Z' } }
}
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status,
  headers: { 'Content-Type': 'application/json', 'X-Request-ID': 'request-one', 'Date': new Date().toUTCString() } })

test('dashboard inspection does not mistake an unstructured denial for a temporary failure', async () => {
  for (const status of [401, 403]) {
    const client = createDashboardWebClient('https://studio.invalid', async () => new Response('denied', { status }))
    await assert.rejects(client.inspect(sessionId, installationId), { code: status === 401 ? 'UNAUTHENTICATED' : 'DASHBOARD_DENIED' })
  }
})

test('Dashboard and workspace expiry follow server time, charge latency and reject missing time',async t=>{
  const server=Date.parse('2026-10-12T04:00:00Z')
  let elapsed=0,delay=0,date:string|null=new Date(server).toUTCString()
  const fetcher=async(url: any)=>{
    elapsed+=delay
    const value=String(url).includes('instance-workspaces')?workspace():opened()
    if('launch' in value)value.launch.expiresAt=new Date(server+30000).toISOString()
    else value.expiresAt=new Date(server+30000).toISOString()
    const response=json(value);if(date===null)response.headers.delete('Date');else response.headers.set('Date',date)
    return response
  }
  const client=createDashboardWebClient('https://studio.invalid',fetcher,()=>elapsed)
  for(const skew of [-3600000,3600000]){
    t.mock.method(Date,'now',()=>server+skew)
    const result=await client.open(installationId)
    assert.equal(result.policy.now!(),server+1000)
    assert.equal((await client.inspectWorkspace(sessionId,installationId)).now!(),server+1000)
  }
  // An older response cannot rewind the clock to revive a deadline.
  date=new Date(server-10000).toUTCString()
  await client.open(installationId)
  assert.equal(client.now(),server+1000)
  date=null
  t.mock.method(Date,'now',()=>server)
  assert.equal((await client.open(installationId)).launch.installationId,installationId)
  date='invalid'
  assert.equal((await client.open(installationId)).launch.installationId,installationId)
  date=new Date(server).toUTCString();delay=31000
  await assert.rejects(client.open(installationId),{code:'SESSION_EXPIRED'})
})

test('AppCenter opening uses its fixed binding endpoint and the original launch validator without fallback', async () => {
  const input = { schemaVersion: 1 as const, cardKey: `installation:${installationId}`, entryId: 'dashboard',
    expectedViewRevision: 'sha256:' + 'a'.repeat(64), expectedBindingRevision: 'sha256:' + 'b'.repeat(64) }
  for (const scenario of ['valid', 'changed', 'wrong-transport', 'private-field', 'foreign-launch']) {
    let calls = 0
    const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
      calls++
      assert.equal(url, 'https://studio.invalid/studio/appcenter/v1/open')
      assert.equal(options?.method, 'POST')
      assert.deepEqual(JSON.parse(String(options?.body)), input)
      if (scenario === 'changed') return json({code: 'APPCENTER_BINDING_CHANGED'}, 409)
      const payload: any = {schemaVersion: 1, transport: 'dashboard', opened: opened()}
      if (scenario === 'wrong-transport') payload.transport = 'legacy'
      if (scenario === 'private-field') payload.backend = 'private'
      if (scenario === 'foreign-launch') payload.opened.launch.entryUrl = 'https://foreign.invalid/entry'
      return json(payload)
    })
    if (scenario === 'valid') assert.equal((await client.openAppCenter(input, installationId)).launch.installationId, installationId)
    else await assert.rejects(client.openAppCenter(input, installationId))
    assert.equal(calls, 1)
  }
})

function workspace() { return {workspaceSessionId:sessionId,installationId,appId:'sample',instanceId:'instance-one',entryId:'editor',
  entryUrl:`/studio/instance-workspaces/${sessionId}/assets/vf/workspace.html`,
  assetBaseUrl:`/studio/instance-assets/${'a'.repeat(64)}/`,expiresAt:'2099-01-01T00:00:00Z'} }
test('instance open and workspace inspection preserve instance binding and use an independent close route', async () => {
  const calls: string[] = []
  const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
    calls.push(`${options?.method}:${new URL(String(url)).pathname}`)
    if (options?.method === 'POST') assert.deepEqual(JSON.parse(String(options.body)), {instanceId:'instance-one',entryId:'editor'})
    return options?.method === 'DELETE' ? new Response(null,{status:204}) : json(workspace())
  })
  await client.openInstance(sessionId,installationId,{instanceId:'instance-one',entryId:'editor'})
  await client.inspectWorkspace(sessionId,installationId)
  await client.closeWorkspace(sessionId)
  assert.deepEqual(calls,[`POST:/studio/dashboards/${sessionId}/instances/open`,
    `GET:/studio/instance-workspaces/${sessionId}`,`DELETE:/studio/instance-workspaces/${sessionId}`])
})
test('instance entry rejects substituted identities, external URLs, expired sessions and private metadata', async () => {
  for (const changes of [{instanceId:'other'},{installationId:'other'},{entryId:'other'},
    {entryUrl:'https://outside.invalid/editor'},{entryUrl:`/studio/instance-workspaces/${sessionId}/assets/../outside.html`},
    {assetBaseUrl:'https://outside.invalid/'},{token:'private'},{expiresAt:'2000-01-01T00:00:00Z'}]) {
    const client = createDashboardWebClient('https://studio.invalid',async()=>json({...workspace(),...changes}))
    await assert.rejects(client.openInstance(sessionId,installationId,{instanceId:'instance-one',entryId:'editor'}))
  }
})

test('Artifact capability rejects foreign session paths and arbitrary capability names', async () => {
  const handle = '01980000-0000-4000-8000-000000000009'
  let path = `/studio/dashboards/${sessionId}/content/${handle}`
  let calls = 0
  const client = createDashboardWebClient('https://studio.invalid', async (url) => {
    calls++
    assert.equal(url, `https://studio.invalid/studio/dashboards/${sessionId}/capabilities/artifact.read`)
    return json({ mode: 'download', content_path: path })
  })
  const input = { mode: 'download' }
  assert.deepEqual(await client.capability(sessionId, 'artifact.read', input), { mode: 'download', content_path: path })
  for (const invalid of [`https://elsewhere.invalid/${handle}`, `/studio/dashboards/${handle}/content/${handle}`, path+'?token=x']) {
    path = invalid
    await assert.rejects(client.capability(sessionId, 'artifact.read', input), { code: 'INVALID_CONTENT_RESPONSE' })
  }
  await assert.rejects(client.capability(sessionId, 'shell.exec', input), { code: 'CAPABILITY_UNAVAILABLE' })
  assert.equal(calls, 4)
})

test('Artifact text write uses the session endpoint and preserves recovery errors without retries', async () => {
  const input = { mode: 'text', write_id: '01980000-0000-7000-8000-000000000001',
    source: { kind: 'user_edit', world_draft_id: '01980000-0000-7000-8000-000000000002' },
    mime: 'text/plain', text: '保存正文' }
  for (const code of ['', 'IDEMPOTENCY_CONFLICT', 'CONTENT_DENIED', 'CONTENT_NOT_READY']) {
    let calls = 0
    const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
      calls++
      assert.equal(url, `https://studio.invalid/studio/dashboards/${sessionId}/capabilities/artifact.write`)
      assert.equal(options?.method, 'POST')
      assert.deepEqual(JSON.parse(String(options?.body)), input)
      return code ? json({ code }, 409) : json({ version: { source: input.source } })
    })
    if (code) await assert.rejects(client.capability(sessionId, 'artifact.write', input), { code })
    else assert.deepEqual(await client.capability(sessionId, 'artifact.write', input), { version: { source: input.source } })
    assert.equal(calls, 1)
  }
})

test('Web client obtains platform context and confines assets to the returned session', async () => {
  const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
    assert.equal(url, 'https://studio.invalid/studio/dashboards')
    assert.equal(options?.credentials, 'same-origin')
    assert.equal(options?.redirect, 'error')
    assert.equal(options?.cache, 'no-store')
    assert.deepEqual(JSON.parse(String(options?.body)), { installationId })
    assert.deepEqual(options?.headers, { 'Content-Type': 'application/json' })
    return json(opened())
  })
  const result = await client.open(installationId)
  assert.equal(result.launch.appId, 'sample')
  assert.equal(result.policy.assetBaseUrl, `https://studio.invalid/studio/dashboards/${sessionId}/assets/`)
  assert.equal(result.context.projectId, null)
})

test('Web client rejects foreign entries, private fields and context substitution', async () => {
  for (const mutate of [
    (value: any) => { value.launch.entryUrl = 'https://other.invalid/index.html' },
    (value: any) => { value.launch.entryUrl = '/studio/dashboards/other/assets/index.html' },
    (value: any) => { value.context.installationId = 'other' },
    (value: any) => { value.context.token = 'should-never-appear' },
    (value: any) => { value.launch.contextRevision = 'other' },
    (value: any) => { value.launch.adapter = 'isolated-iframe' },
    (value: any) => { value.launch.backend = 'private' },
  ]) {
    const value = opened(); mutate(value)
    const client = createDashboardWebClient('https://studio.invalid', async () => json(value))
    await assert.rejects(client.open(installationId))
  }
})

test('Web client retains business conflict status and closes only the page session', async () => {
  const calls: string[] = []
  const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
    calls.push(String(url))
    if (options?.method === 'DELETE') {
      assert.equal(options.body, undefined)
      assert.equal(url, `https://studio.invalid/studio/dashboards/${sessionId}`)
      return new Response(null, { status: 204 })
    }
    assert.equal(url, `https://studio.invalid/studio/dashboards/${sessionId}/requests`)
    assert.deepEqual(JSON.parse(String(options?.body)), { method: 'POST', path: '/instances/two/start', body: { profile: null } })
    return json({ code: 'INSTANCE_BUSY' }, 409)
  })
  const response = await client.request(sessionId, { method: 'POST', path: '/instances/two/start', body: { profile: null } })
  assert.equal(response.status, 409)
  assert.equal(response.requestId, 'request-one')
  assert.deepEqual(response.data, { code: 'INSTANCE_BUSY' })
  await client.close(sessionId)
  assert.equal(calls.length, 2)
})

test('workspace capability preserves stable recovery errors and never retries an uncertain save', async () => {
  for (const code of ['PENDING_COMMIT', 'REVISION_CONFLICT', 'LOCAL_FILE_CONFLICT', 'WORKSPACE_BUSY', 'WORKSPACE_CANCELLED']) {
    let calls = 0
    const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
      calls++
      assert.equal(url, `https://studio.invalid/studio/dashboards/${sessionId}/capabilities/workspace.local`)
      assert.equal(options?.method, 'POST')
      return json({ code }, 409)
    })
    await assert.rejects(client.capability(sessionId, 'workspace.local', { operation: 'resume', workspace_handle: 'opaque' }), { code, message: code })
    assert.equal(calls, 1)
  }
})

test('Web client propagates cancellation without retrying or leaking transport details', async () => {
  const controller = new AbortController()
  let calls = 0
  const client = createDashboardWebClient('https://studio.invalid', async (_url, options) => {
    calls++
    assert.equal(options?.signal, controller.signal)
    controller.abort()
    throw new Error('private transport detail')
  })
  await assert.rejects(client.request(sessionId, { method: 'GET', path: '/instances' }, controller.signal), { code: 'REQUEST_CANCELLED' })
  await assert.rejects(client.open(installationId, controller.signal), { code: 'REQUEST_CANCELLED' })
  assert.equal(calls, 1)
})

test('Web client rejects oversized and non-JSON responses', async () => {
  for (const make of [
    () => new Response('<html>login</html>', { headers: { 'Content-Type': 'text/html' } }),
    () => new Response(' '.repeat((4 << 20) + 1), { headers: { 'Content-Type': 'application/json' } }),
    () => new Response(new Uint8Array([255]), { headers: { 'Content-Type': 'application/json' } }),
  ]) {
    const client = createDashboardWebClient('https://studio.invalid', async () => make())
    await assert.rejects(client.open(installationId), { code: 'INVALID_DASHBOARD_RESPONSE' })
  }
})

test('Web client reads declared entries without opening a session and inspects the original session', async () => {
  const calls: string[] = []
  const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
    calls.push(String(url)); assert.equal(options?.method, 'GET'); assert.equal(options?.body, undefined)
    return String(url).endsWith('dashboard-installations')
      ? json({ items: [{ installationId, appId: 'sample', appVersion: '1.0.0' }] }) : json(opened())
  })
  assert.deepEqual(await client.installations(), [{ installationId, appId: 'sample', appVersion: '1.0.0' }])
  assert.equal((await client.inspect(sessionId, installationId)).launch.dashboardSessionId, sessionId)
  assert.equal(calls.length, 2)
})

test('Web client rejects duplicate or private entry metadata and substituted inspection sessions', async () => {
  const item = { installationId, appId: 'sample', appVersion: '1.0.0' }
  for (const value of [{ items: [item, item] }, { items: [{ ...item, origin: 'private' }] }, { items: [{ ...item, installationId: 'pod-id' }] }]) {
    const client = createDashboardWebClient('https://studio.invalid', async () => json(value))
    await assert.rejects(client.installations(), { code: 'INVALID_DASHBOARD_RESPONSE' })
  }
  const other = opened(); other.launch.dashboardSessionId = '01980000-0000-4000-8000-000000000003'
  other.launch.entryUrl = `/studio/dashboards/${other.launch.dashboardSessionId}/assets/dashboard/index.html`
  const client = createDashboardWebClient('https://studio.invalid', async () => json(other))
  await assert.rejects(client.inspect(sessionId, installationId), { code: 'INVALID_DASHBOARD_RESPONSE' })
})


test('stable content paths require an explicitly matching representation and remain same-origin', async () => {
  const stable = `/studio/media/${'a'.repeat(64)}/${'b'.repeat(64)}/thumbnail-320-v1`
  let path = stable
  const client = createDashboardWebClient('https://studio.invalid', async () => json({ mode: 'download', content_path: path }))
  for (const rep of ['thumbnail-320-v1', 'thumbnail-320-v2', 'thumbnail-640-v2']) {
    path = `/studio/media/${'a'.repeat(64)}/${'b'.repeat(64)}/${rep}`
    assert.equal((await client.capability(sessionId, 'artifact.read', { mode: 'download', representation: rep }) as any).content_path, path)
  }
  path = stable
  const input = { mode: 'download', representation: 'thumbnail-320-v1' }
  assert.equal((await client.capability(sessionId, 'artifact.read', input) as any).content_path, stable)
  await assert.rejects(client.capability(sessionId, 'artifact.read', { mode: 'download' }), { code: 'INVALID_CONTENT_RESPONSE' })
  for (const invalid of [stable+'?token=x', 'https://elsewhere.invalid'+stable, stable.replace('320','640'), stable.replace('v1','v2')]) {
    path = invalid
    await assert.rejects(client.capability(sessionId, 'artifact.read', input), { code: 'INVALID_CONTENT_RESPONSE' })
  }
})


test('final Image business read follows current UI preference without extending Artifact reads', async () => {
  let include = false
  const sent: Array<{ url: string, header: string | null }> = []
  const client = createDashboardWebClient('https://studio.invalid', async (url, options) => {
    sent.push({ url: String(url), header: new Headers(options?.headers).get('X-VF-Include-NSFW') })
    return json({ status: 'unavailable' })
  }, () => 0, () => include)
  const input = { project_id: installationId, project_revision_id: installationId, result_file_id: installationId, provenance_file_id: installationId }
  for (include of [false, true, false]) {
    assert.deepEqual(await client.capability(sessionId, 'image.result.read', input), { status: 'unavailable' })
    assert.equal(sent.at(-1)?.url, `https://studio.invalid/studio/dashboards/${sessionId}/capabilities/image.result.read`)
    assert.equal(sent.at(-1)?.header, include ? '1' : null)
  }
  include = true
  await client.capability(sessionId, 'artifact.read', {})
  assert.equal(sent.at(-1)?.header, null)
})

const mediaIntent = () => ({mode:'prepare_media' as const, write_id:installationId,
  source:{kind:'user_import' as const,project_id:installationId},size:3,mime:'image/png',sha256:'a'.repeat(64)})
const mediaHit = {status:'hit', artifact_id:'vfa1_'+installationId, mime:'image/png', sha256:'a'.repeat(64), size:3}

test('media uploads bind prepared paths to this dashboard session and original write', async () => {
  const input = mediaIntent()
  const path = `/studio/dashboards/${sessionId}/uploads/${installationId}`
  const call = (reply: object) => createDashboardWebClient('https://studio.invalid', async () => json(reply))
    .capability(sessionId, 'artifact.write', input)
  const prepared = {status:'prepared', content_path:path}
  assert.deepEqual(await call(prepared), prepared)
  assert.deepEqual(await call(mediaHit),mediaHit)
  for (const status of ['pending','ambiguous']) assert.deepEqual(await call({status}), {status})
  for (const invalid of [
    {status:'hit'}, {...mediaHit,sha256:'b'.repeat(64)}, {...mediaHit,size:4}, {...mediaHit,mime:'image/jpeg'},
    {...mediaHit,artifact_id:installationId}, {...mediaHit,url:'https://other.invalid'},
    {...prepared, content_path:path.replace(sessionId, sessionId.slice(0,-1)+'3')},
    {...prepared, content_path:path.slice(0,-1)+'4'}, {...prepared, content_path:path+'?next=1'},
    {...prepared, content_path:'https://studio.invalid'+path}, {...prepared, upload_id:installationId},
    {...prepared, status:'hit'}, {status:'ready'}, {status:'prepared'}, {status:['pending']}, {status:'pending',upload_id:installationId},
  ]) await assert.rejects(call(invalid), {code:'INVALID_CONTENT_RESPONSE'})
})

test('a mutation during prepare cannot rebind a dashboard upload', async () => {
  const input = mediaIntent()
  const client = createDashboardWebClient('https://studio.invalid', async () => {
    input.write_id = installationId.slice(0,-1)+'5'
    return json({status:'prepared', content_path:`/studio/dashboards/${sessionId}/uploads/${input.write_id}`})
  })
  await assert.rejects(client.capability(sessionId, 'artifact.write', input), {code:'INVALID_CONTENT_RESPONSE'})
})

test('fixed media receipts without mode cannot substitute a version or a download session', async () => {
  const hit = {status:'hit', artifact_id:'vfa1_'+installationId, mime:'image/png', sha256:'1'.repeat(64), size:272}
  const path = `/studio/dashboards/${sessionId}/content/${sessionId}`
  const call = (reply: object, mode='download') => createDashboardWebClient('https://studio.invalid', async () => json(reply))
    .capability(sessionId, 'artifact.read', {mode, artifact_id:hit.artifact_id, project_id:installationId, revision_id:installationId})
  const valid = {...hit, content_path:path}
  assert.deepEqual(await call(valid), valid)
  assert.deepEqual(await call(hit,'metadata'),hit)
  await assert.rejects(call(valid,'metadata'),{code:'INVALID_CONTENT_RESPONSE'})
  for (const bad of [hit, {...valid, artifact_id:hit.artifact_id.slice(0,-1)+'4'}, {...valid, size:0},
    {...valid, sha256:'short'}, {...valid, content_path:path.replace(sessionId,sessionId.slice(0,-1)+'3')},
    {...valid, content_path:path+'?file=1'}, {...valid, content_path:'https://example.invalid/media'},
    {...valid, content_ref:{}}, {...valid, content_path:'/studio/media/'+'1'.repeat(64)+'/'+'2'.repeat(64)+'/original-v1'},
  ]) await assert.rejects(call(bad),{code:'INVALID_CONTENT_RESPONSE'})
})

test('draft hit requires the original scope and matching fixed version',async()=>{
  const source={kind:'user_import',world_draft_id:installationId}
  const other=installationId.slice(0,-1)+'9'
  const version={schema_version:2,source,store_id:installationId,artifact_id:installationId,version_id:installationId,
    created_by:installationId,organization_id:installationId,created_at:'2026-12-27T00:00:00Z',version_no:1,
    size:3,sha256:mediaHit.sha256,mime:mediaHit.mime}
  const hit={status:'hit',artifact_id:mediaHit.artifact_id,version}
  const call=(reply:object)=>createDashboardWebClient('https://studio.invalid',async()=>json(reply))
    .capability(sessionId,'artifact.write',{...mediaIntent(),source})
  assert.deepEqual(await call(hit),hit)
  for (const invalid of [mediaHit,{...hit,artifact_id:'vfa1_'+other},{...hit,version:{...version,path:'/private'}},
    {...hit,version:{...version,source:{...source,world_draft_id:other}}},{...hit,version:{...version,source:mediaIntent().source}}])
    await assert.rejects(call(invalid),{code:'INVALID_CONTENT_RESPONSE'})
})

test('creation upload sends raw bytes only on the prepared session, and never replays PUT', async () => {
  const meta = mediaIntent()
  const bytes = new Uint8Array([1,2,3]).buffer
  const path = '/studio/dashboards/' + sessionId + '/uploads/' + installationId
  for (const state of ['prepared','changed','foreign','hit','lost','after','invalid']) {
    let puts = 0, checks = 0
    const client = createDashboardWebClient('https://studio.invalid', async (url,init) => {
      if (init?.method === 'POST') {
        assert.deepEqual(JSON.parse(String(init.body)),meta)
        if (state === 'hit') return json(mediaHit)
        return json({status:'prepared',content_path:state === 'foreign' ? 'https://other.invalid'+path : path})
      }
      puts++
      assert.equal(String(url),'https://studio.invalid'+path)
      assert.equal(init?.method,'PUT')
      assert.equal(init?.redirect,'error')
      assert.equal(init?.credentials,'same-origin')
      assert.equal(init?.body,bytes)
      assert.equal(new Headers(init?.headers).get('X-Artifact-Metadata'),JSON.stringify(meta))
      if (state === 'lost') throw Error('lost')
      return json(state === 'invalid' ? {...mediaHit,size:4} : mediaHit)
    })
    const result = client.writeReference(async () => ++checks > 1 && (state === 'changed' || state === 'after' && checks === 3) ? installationId : sessionId,
      meta,bytes,new AbortController().signal)
    if (['changed','foreign','lost','after','invalid'].includes(state)) await assert.rejects(result)
    else assert.deepEqual(await result,mediaHit)
    assert.equal(puts,['prepared','lost','after','invalid'].includes(state) ? 1 : 0)
  }
})

test('creation upload keeps the original project and write ID across async checks',async()=>{
  const input=mediaIntent(), original=mediaIntent()
  const path='/studio/dashboards/'+sessionId+'/uploads/'+installationId
  let puts=0
  const client=createDashboardWebClient('https://studio.invalid',async(url,init)=>{
    if(init?.method==='POST'){
      assert.deepEqual(JSON.parse(String(init.body)),original)
      input.source.project_id=installationId.slice(0,-1)+'8'
      input.write_id=input.source.project_id
      return json({status:'prepared',content_path:path})
    }
    puts++
    assert.equal(String(url),'https://studio.invalid'+path)
    assert.deepEqual(JSON.parse(new Headers(init?.headers).get('X-Artifact-Metadata')!),original)
    return json(mediaHit)
  })
  assert.deepEqual(await client.writeReference(async()=>sessionId,input,new ArrayBuffer(3),new AbortController().signal),mediaHit)
  assert.equal(puts,1)
})

test('MOSS preview binds task and fixed version to the current session and rejects malformed images',async()=>{
  const task='imgtask-0123456789abcdef', fixed='vfa1_'+installationId, sha='a'.repeat(64)
  for (const state of ['valid','size','type','denied']) {
    const client=createDashboardWebClient('https://studio.invalid',async(url,init)=>{
      assert.equal(String(url),'https://studio.invalid/studio/dashboards/'+sessionId+'/artifacts/reference-preview')
      assert.equal(init?.method,'POST')
      assert.equal(init?.credentials,'same-origin')
      assert.equal(init?.redirect,'error')
      assert.equal(init?.cache,'no-store')
      assert.deepEqual(JSON.parse(String(init?.body)),{project_id:installationId,task_id:task,artifact_id:fixed,sha256:sha})
      return new Response('image',{status:state==='denied'?403:200,headers:{
        'Content-Length':state==='size'?'6':'5','Content-Type':state==='type'?'image/svg+xml':'image/png'}})
    })
    const result=client.referencePreview(sessionId,installationId,task,fixed,sha,new AbortController().signal)
    if(state==='valid') assert.equal(await (await result).text(),'image')
    else await assert.rejects(result)
  }
})

test('image original preview preserves the output index separately from video references', async()=>{
  const task='imgtask-0123456789abcdef', fixed='vfa1_'+installationId, sha='a'.repeat(64)
  const client=createDashboardWebClient('https://studio.invalid',async(url,init)=>{
    assert.equal(String(url),'https://studio.invalid/studio/dashboards/'+sessionId+'/artifacts/reference-preview')
    assert.deepEqual(JSON.parse(String(init?.body)),{project_id:installationId,task_id:task,artifact_id:fixed,sha256:sha,image_index:2})
    return new Response('image',{headers:{'Content-Length':'5','Content-Type':'image/png'}})
  })
  await client.referencePreview(sessionId,installationId,task,fixed,sha,new AbortController().signal,{image:2})
})

test('video history preview includes the exact zero-based reference position', async()=>{
  const task='vec-20261201000000-0012', fixed='vfa1_'+installationId, sha='a'.repeat(64)
  const client=createDashboardWebClient('https://studio.invalid',async(url,init)=>{
    assert.equal(String(url),'https://studio.invalid/studio/dashboards/'+sessionId+'/artifacts/reference-preview')
    assert.deepEqual(JSON.parse(String(init?.body)),{project_id:installationId,task_id:task,artifact_id:fixed,sha256:sha,video_index:0})
    return new Response('image',{headers:{'Content-Length':'5','Content-Type':'image/png'}})
  })
  await client.referencePreview(sessionId,installationId,task,fixed,sha,new AbortController().signal,0)
})

test('project task playback requires an MP4 receipt bound to this dashboard session',async()=>{
  const input={mode:'download',project_video_run_id:'vec-20261201000000-0012',project_id:installationId,project_revision_id:installationId}
  const receipt={status:'hit',artifact_id:'vfa1_'+installationId,size:35,mime:'video/mp4',sha256:'a'.repeat(64),
    content_path:'/studio/dashboards/'+sessionId+'/content/'+sessionId}
  let response:Partial<typeof receipt>=receipt
  const client=createDashboardWebClient('https://studio.invalid',async()=>json(response))
  const read=()=>client.capability(sessionId,'artifact.read',input)
  assert.deepEqual(await read(),receipt)
  const probe=()=>client.capability(sessionId,'artifact.read',{...input,mode:'metadata'})
  await assert.rejects(probe(),{code:'INVALID_CONTENT_RESPONSE'})
  const {content_path,...metadata}=receipt
  response=metadata
  assert.deepEqual(await probe(),metadata)
  response={...metadata,video_window:[1000,2000]}
  assert.deepEqual(await probe(),response)
  for(const video_window of [[0,3],[2,1],[1],[1,2,3],[1,'2'],null]){
    response={...metadata,video_window}
    await assert.rejects(probe(),{code:'INVALID_CONTENT_RESPONSE'})
  }
  response={...receipt,video_window:[1000,2000]}
  await assert.rejects(read(),{code:'INVALID_CONTENT_RESPONSE'})
  response=metadata
  await assert.rejects(read(),{code:'INVALID_CONTENT_RESPONSE'})
  for(const change of [{mime:'image/png'},{sha256:''},{content_path:receipt.content_path.replace(sessionId,installationId)},{size:0}]){
    response={...receipt,...change}
    await assert.rejects(read(),{code:'INVALID_CONTENT_RESPONSE'})
  }
})
