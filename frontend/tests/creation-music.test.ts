import { test } from 'node:test'
import assert from 'node:assert/strict'
import { runMusicCreation } from '../src/platform/creation-music.ts'
import { readCreationCatalog } from '../src/platform/creation-catalog.ts'

test('song receipt survives response loss; status is read-only and other projects cannot supply audio', async () => {
  const calls: string[] = []
  const saved = new Map<string, string>()
  const task_id = 'task_aabbccddeeff'
  const host = {
    scope: 'user', uuid: () => '10234567-2345-4567-8910-123456789012',
    storage: { getItem: k => saved.get(k) ?? null, setItem: (k,v) => saved.set(k,v), removeItem: k => saved.delete(k) },
    space: { lookup: async () => ({ state: 'ready', projectID: 'mine' }), beginWrite: async () => 'mine' },
    lock: async (_scope, op) => op(),
    list: async () => ['generate','list','result','status'].map(s => ({
      name:'music.'+s, inputSchema: { properties: { project_id:{}, task_id:{}, request_id:{}, creation_spec:{},
        instructions:{}, lyrics:{}, seed:{}, candidate_number:{}, max_duration_seconds:{maximum:100} } }
    })),
    async call(tool,args) {
      if (args.creation_spec) return {operation:'music.generate',engine:'music3',channel:'local',accepting:true,recovery:'request_id',
        text_limits:{ lyrics:5000,instructions:1000 },bounds:{candidate_number:{minimum:1,maximum:99},
          max_duration_seconds:{minimum:15,maximum:200},seed:{minimum:0,maximum:99999}}}
      if (tool === 'music.budget') {
        assert.deepEqual(args, {tool:'music.generate',arguments:{project_id:'mine',lyrics:'Hello',
          instructions:'jazz',candidate_number:1,max_duration_seconds:100}})
        return { tool:'music.generate',status:'free',estimated_at:'2026-12-29T00:00:00Z',points:null,
          items:[],reason:null,basis:{count:1,version_count:1,max_duration_seconds:100} }
      }
      calls.push(tool)
      if (tool === 'music.generate') throw Error('timeout')
      return {project_id:tool==='music.result'?'wrong':'mine',operation:'music.generate',request_id:args.request_id,status:'completed',task_id}
    }
  }
  const call = args => runMusicCreation(args,host)
  const input = {action:'submit',lyrics:'Hello',style:'jazz',candidate:1,seconds:100}
  await assert.rejects(call({...input,seconds:101}),/INVALID_SONG/)
  await assert.rejects(call({...input,project_id:'other'}),/INVALID_CREATION_FIELD/)
  const preview = await call({...input,action:'quote'})
  assert.deepEqual(preview,{status:'quoted',projectId:'mine',lines:['本次免费'],uncertain:false})
  assert.equal(saved.size,0)
  await assert.rejects(call({...input,projectId:'other'}),/SONG_MISMATCH/)
  await assert.rejects(call({...input,projectId:'mine'}),/timeout/)
  await assert.rejects(call({...input,action:'quote'}),/SONG_PENDING/)
  await assert.rejects(call(input),/SONG_PENDING/)
  assert.deepEqual(await call({action:'status'}),{status:'completed',taskId:task_id})
  assert.deepEqual(calls,['music.generate','music.status'])
  await assert.rejects(call({action:'result',taskId:task_id}),/SONG_MISMATCH/)
})

test('catalog keeps fal operations separate and projects no private adapter fields', async () => {
  const capabilities = ['image','camera'].map((id,i) => ({
    model_id:'minimax/h3-max', endpoint_id:'minimax/h3-max/'+id, operation:'video.generate.'+id,
    output_resolutions:[i ? '768P':'1080P'], execution_state:'catalog_only', secret:'private'
  }))
  const rows = await readCreationCatalog('video',async () => [{name:'video.capabilities'}],
    async () => ({routes:[],channel_capabilities:{fal:{capabilities}}}),true)
  assert.deepEqual(rows.map(m=>m.resolutions),[['1080P'],['768P']])
  assert.notEqual(rows[0].revision,rows[1].revision)
  assert.ok(rows.every(m=>m.personalBlockers.length))
  assert.ok(!JSON.stringify(rows).includes('private'))
})

test('music player accepts only the fixed version in the current space', async () => {
  const task_id = 'task_abcdef012345'
  const file = {artifact_id:'vfa1_00000000-0000-7000-8000-000000000001',size:1024,media_type:'audio/wav',sha256:'a'.repeat(64)}
  const host = {space:{lookup: async () => ({state:'ready',projectID:'mine'})},
    call:async () => ({project_id:'mine',operation:'music.generate',status:'completed',task_id,artifacts:[file]})}
  const result = () => runMusicCreation({action:'result',taskId:task_id},host)
  const track = await result()
  assert.equal(track.artifact,file.artifact_id)
  assert.equal(track.projectId,'mine')
  file.artifact_id = 'art_' + '1'.repeat(32)
  await assert.rejects(result(),/SONG_MISMATCH/)
})
