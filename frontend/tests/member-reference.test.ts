import test from 'node:test'
import assert from 'node:assert/strict'
import { memberReference } from '../src/platform/member-reference.ts'
import { digest } from '../src/platform/creation-reference.ts'

const id = '01980000-0000-7000-8000-000000000011'
const project = '01980000-0000-7000-8000-000000000012'
const endpoint = '/studio/artifacts/video-reference'
const identity = { station_id:id, organization_id:project, user_id:id }
const bytes = new Uint8Array([1,2,3,4])
const file = new File([bytes], 'reference.mp4', {type:'video/mp4'})
const sha256 = await digest(bytes.buffer)
const receipt = {status:'hit', artifact_id:'vfa1_'+id, mime:file.type, size:file.size, sha256}
function fixture(fetcher:typeof fetch) {
  const data = new Map<string,string>()
  return { identity, uuid:()=>id, current:()=>true, fetcher,
    storage:{getItem:(key:string)=>data.get(key)??null, setItem:(key:string,v:string)=>data.set(key,v)},
    lock:async <T>(_key:string,fn:()=>Promise<T>)=>fn() }
}

test('member upload retries with the same write ID and sends no body on a hit',async()=>{
  const writes:string[] = []
  let puts=0, ids=0
  const options = fixture(async (url, req)=>{
    assert.equal(url,endpoint)
    assert.equal(req?.redirect,'error')
    const headers = new Headers(req?.headers)
    assert.equal(headers.get('X-VF-Actor'),[id,project,id].join(':'))
    const meta=JSON.parse(String(req?.method==='PUT'?headers.get('X-Artifact-Metadata'):req?.body))
    assert.deepEqual(meta.source,{kind:'user_import',project_id:project})
    assert.equal(meta.sha256,sha256)
    assert.equal(meta.mime,'video/mp4')
    writes.push(meta.write_id)
    if(req?.method==='POST')return Response.json(puts?receipt:{status:'prepared',content_path:endpoint})
    assert.equal(req?.method,'PUT')
    assert.deepEqual(new Uint8Array(req.body as ArrayBuffer), bytes)
    puts++
    throw Error('lost reply')
  })
  options.uuid=()=>{ids++;return id}
  await assert.rejects(memberReference(options,project,file),/lost reply/)
  assert.deepEqual(await memberReference(options,project,file),{artifactID:receipt.artifact_id,sha256})
  assert.deepEqual(writes,[id,id,id])
  assert.equal(puts,1)
  assert.equal(ids,1)
})

test('member upload stops on stale page, changed receipt or arbitrary upload destination',async()=>{
  for(const value of [{status:'prepared',content_path:'https://example.invalid'}, {...receipt,size:12},
    {...receipt,artifact_id:'art_old'}, {...receipt,content_path:endpoint}, {status:'pending'}]) {
    let calls=0
    const options=fixture(async ()=>{calls++;return Response.json(value)})
    await assert.rejects(memberReference(options,project,file))
    assert.equal(calls,1)
    options.current=()=>false
    await assert.rejects(memberReference(options,project,file))
    assert.equal(calls,1)
  }
})
