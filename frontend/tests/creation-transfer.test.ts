import { test } from 'node:test'
import assert from 'node:assert/strict'
import { imageTransfer } from '../src/platform/creation-transfer.ts'
import { creationSpaceClient } from '../src/platform/creation-space.ts'

const project = '01900000-0000-7000-8000-000000000001'
const taskId = 'imgtask-0123456789abcdef', sha256 = 'a'.repeat(64)
const offer = {action:'offerVideo', taskId, sha256, index:0, filter:'已完成'}
const inspect = {action:'pendingImage'}

function fixture() {
  let clock = 0
  const handle = imageTransfer(()=>clock)
  const context = {stationId:'s',organizationId:'o',userId:'u',projectId:null,contextRevision:'1',
    appId:'image-mcp',installationId:'i'}
  const output = {index:0,artifact_id:'vfa1_'+project,sha256,size_bytes:25}
  const result = {...output, task_id:taskId,project_id:project,engine:'moss-image',status:'completed',received_count:1,outputs:[output]}
  const writes: unknown[] = []
  const deps = {
    context, space: {...creationSpaceClient(async()=>({project_id:project,state:'ready'}),async()=>[]),
      async importMossReference(input: unknown) { writes.push(input); return {artifactID:'vfa1_'+project,projectID:project,sha256} }},
    call:async()=>result, thumbnail:async()=> 'preview'
  }
  const video = {...deps, context:{...context,appId:'video-mcp',installationId:'v'}}
  return {result, writes, image:(row:typeof offer|{action:string})=>handle(row,deps),
    video:(row:Record<string,unknown>,userId='u')=>handle(row,{...video, context:{...video.context,userId}}),
    expire:()=>{clock+=120001}}
}

test('one explicit confirmation imports the exact MOSS original only once',async()=>{
  const f=fixture()
  const {id}=await f.image(offer) as {id:string}
  await assert.rejects(f.video({action:'acceptImage',id}))
  assert.deepEqual(await f.video(inspect),{id,taskId,thumbnail:'preview'})
  assert.equal(f.writes.length,0)
  const submit=()=>f.video({action:'acceptImage',id})
  const results=await Promise.allSettled([submit(),submit()])
  assert.equal(results.filter(r=>r.status==='fulfilled').length,1)
  assert.deepEqual(f.writes,[{taskID:taskId,projectID:project,sha256}])
})

test('cancel restores the selected work and filter without importing',async()=>{
  const f=fixture()
  const {id}=await f.image(offer) as {id:string}
  await f.video(inspect)
  await f.video({action:'dismissImage',id})
  assert.deepEqual(await f.image({action:'resumeImage'}),{taskId,sha256,filter:offer.filter})
  assert.equal(await f.image({action:'resumeImage'}),null)
  await assert.rejects(f.video({action:'acceptImage',id}))
  assert.equal(f.writes.length,0)
})

test('stale, mismatched, multi-image and foreign selections cannot be imported',async()=>{
  const f=fixture()
  await assert.rejects(f.image({...offer,sha256:'b'.repeat(64)}))
  await assert.rejects(f.image({...offer,index:1}))
  const {id}=await f.image(offer) as {id:string}
  assert.equal(await f.video(inspect,'other'),null)
  await f.video(inspect)
  f.expire()
  await assert.rejects(f.video({action:'acceptImage',id}))
  f.result.received_count++
  f.result.outputs.push({...f.result.outputs[0],artifact_id:'art-0123456789abcdef',index:1})
  await assert.rejects(f.image(offer))
  assert.equal(f.writes.length,0)
})

test('a different engine or fixed version cannot replace the selection even with the same digest',async()=>{
  const f=fixture()
  f.result.engine='other'
  await assert.rejects(f.image(offer),/REFERENCE_MISMATCH/)
  f.result.engine='moss-image'
  await f.image(offer)
  f.result.artifact_id=f.result.outputs[0].artifact_id='vfa1_'+project.slice(0,-1)+'2'
  await assert.rejects(f.video(inspect),/REFERENCE_MISMATCH/)
  assert.equal(f.writes.length,0)
})
