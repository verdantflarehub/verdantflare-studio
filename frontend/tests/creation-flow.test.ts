import { unsupportedMediaQuote } from '../src/platform/creation-budget.ts'
import test from 'node:test'
import assert from 'node:assert/strict'
import { runCreation } from '../src/platform/creation-flow.ts'
import { creationSpaceClient } from '../src/platform/creation-space.ts'
import { digest } from '../src/platform/creation-reference.ts'

const project = '01980000-0000-7000-8000-000000000011'
const intentId = '01980000-0000-7000-8000-000000000012'
const uuid = () => '01980000-0000-7000-8000-000000000013'
const prompt = '  雨后街道  '
const imageId = 'imgtask-1234567890abcdef'
const videoId = 'vec-20261201000000-0012'
const imageArtifact = 'art-1234567890abcdef'
const videoArtifact = 'vfa1_' + uuid()
const hash = 'd'.repeat(64)
const local = new File([new TextEncoder().encode('fixture')], 'private.png')
const image = { action: 'submit', intentId, path: 'moss-image', model: 'moss-image-sft-int8-convrot',
  prompt, resolution: '1k', aspectRatio: '16:9' }
const video = { action: 'submit', intentId, path: 'h3-fasth3', model: 'minimax-h3-ref2va',
  prompt, qualityProfile: 'fasth3-nvfp4', durationSeconds: 5, aspectRatio: '16:9', reference: { source: 'upload' } }

type Row = Record<string, any>
function fixture(medium: 'image' | 'video' = 'image') {
  const data = new Map<string, string>()
  const calls: [string, Row, string?][] = []
  const context = { stationId: 's', organizationId: 'o', userId: 'u', installationId: 'i', appId: medium + '-mcp' }
  const task = medium === 'image' ? imageId : videoId
  let state = 'absent'
  let key = ''
  const overrides: Record<string, (args: Row) => unknown> = {}
  async function call(name: string, args: Row, id?: string) {
    calls.push([name, structuredClone(args), id])
    if (name !== 'project.creation_space') assert.equal(id, project)
    if (overrides[name]) return overrides[name](args)
    if (name === 'project.creation_space') {
      if (args.action === 'ensure') state = 'ready'
      return state === 'ready' ? { state, project_id: project } : { state }
    }
    if (name.endsWith('.list')) return { tasks: [], total: 0 }
    if (name === 'video.preflight') return {
      status: 'validated', operator_app_id: 'video-engine-cluster', wake_on_task: true, submission_lookup: true,
      prompt: prompt.trim(), input_digest: 'sha256:' + hash,
      reference_mapping: [{ tag: '<Picture 1>', role: 'images', artifact_id: videoArtifact }],
      resolved_output: { requested_seconds: 5, requested_aspect_ratio: '16:9', width: 1344, height: 768,
        frames: 124, fps: 24, video_duration_seconds: 124 / 24 }
    }
    if (name.endsWith('.create')) {
      key = args.idempotency_key
      assert.ok([...data.entries()].some(([k,v]) => k.startsWith('vf.creation.v1:') && v.includes(key)))
      return { task_id: task, status: 'queued' }
    }
    if (name.endsWith('.status') || name.endsWith('.cancel')) {
      return { task_id: task, ...(medium === 'video' ? { video_task_id: task } : {}),
        status: 'running', project_id: project, idempotency_key: key, cancel_pending: name.endsWith('.cancel') }
    }
    throw new Error(name)
  }

  const deps = {
    async writeReference(meta: Row, bytes: ArrayBuffer) {
      assert.equal(meta.source.project_id,project)
      assert.equal(meta.sha256,await digest(bytes))
      assert.equal(meta.size,bytes.byteLength)
      assert.equal(meta.mime,'image/png')
      if (overrides.write) return overrides.write(meta)
      return {status:'hit',artifact_id:videoArtifact,sha256:meta.sha256,size:meta.size,mime:meta.mime}
    },
    context, storage: { getItem: (k: string) => data.get(k) ?? null, setItem: (k: string, v: string) => data.set(k,v) },
    call, space: creationSpaceClient(call, async () => []), uuid, pick: async () => local,
    lock: async <T,>(_: string, op: () => Promise<T>) => op(),
    catalog: async () => [{ ...(medium === 'image' ? image : video), mode: medium === 'image' ? 'generate' : 'reference_to_video',
      aspectRatios: ['16:9'], seconds: { minimum: 4, maximum: 15 }, provider: 'local', readiness: 'ready',
      acceptsUpload: true, qualityProfiles: [video.qualityProfile], resolutions: ['1k'], personalBlockers: [] }]
  }
  const op = (input: Row) => runCreation(medium, input, deps)
  return { op, overrides, context, calls, deps, data }
}

test('personal image originals bind the space, fixed candidate and digest without accepting caller projects', async()=>{
  const f=fixture()
  const file=new Blob(['image'],{type:'image/png'})
  const sha256=await digest(await file.arrayBuffer())
  const request={action:'imageOriginal',taskId:imageId,artifactId:videoArtifact,index:2,sha256}
  const reads:unknown[][]=[]
  Object.assign(f.deps,{imageOriginal:async (...args:unknown[])=>{reads.push(args);return file}})
  await assert.rejects(f.op(request),/REFERENCE_UNAVAILABLE/)
  f.overrides['project.creation_space']=()=>({state:'ready',project_id:project})
  for (const patch of [{project_id:project},{index:-1},{index:1.5},{artifactId:imageArtifact},{taskId:videoId}])
    await assert.rejects(f.op({...request,...patch}),/INVALID_/)
  assert.equal(await f.op(request),file)
  assert.deepEqual(reads,[[project,imageId,videoArtifact,sha256,2]])
  const detail={...request,action:'imageTaskOriginal'}
  await assert.rejects(f.op({...detail,project_id:project}),/INVALID_/)
  f.overrides['project.creation_space']=()=>{throw Error('unexpected space lookup')}
  assert.equal(await f.op(detail),file)
  assert.deepEqual(reads[1],['',imageId,videoArtifact,sha256,2])
  await assert.rejects(f.op({...detail,sha256:hash}),/REFERENCE_MISMATCH/)
  f.overrides['project.creation_space']=()=>({state:'ready',project_id:project})
  await assert.rejects(f.op({...request,sha256:hash}),/REFERENCE_MISMATCH/)
})

test('image: a proven pre-dispatch rejection does not survive as an unresolved intent', async () => {
  const f=fixture()
  f.overrides['image.create']=()=>({isError:true,status:'failed',code:'channel_unavailable',error_code:'APP_STOPPED'})
  await assert.rejects(f.op(image), /CHANNEL_UNAVAILABLE/)
  assert.deepEqual((await f.op({action:'history'})).intents, [])
  delete f.overrides['image.create']
  assert.equal((await f.op(image)).taskId,imageId)
  assert.equal(f.calls.filter(([name])=>name==='image.create').length,2)
})

test('image: selected candidate is checked on a new browser and only edit uses the base artifact', async () => {
  for (const edit of [true,false]) {
    const f=fixture()
    await f.deps.space.beginWrite()
    const other = 'vfa1_' + project
    const sha = '3'.repeat(64)
    const group = {project_id:project,task_id:imageId,artifact_id:imageArtifact,sha256:hash,received_count:2,
      outputs:[{index:0,artifact_id:imageArtifact,sha256:hash,size_bytes:42},{index:2,artifact_id:other,sha256:sha,size_bytes:38}]}
    f.overrides['image.result']=()=>group
    assert.equal((await f.op({action:'imageResult',taskId:imageId})).outputs[1].index,2)
    const args={...image,...(edit?{edit}:{}), references:[{source:'history',taskId:imageId,index:2,sha256:sha}]}
    const options=await f.deps.catalog()
    Object.assign(options[0],{maxImages:3,edit:{max:2,scene:true,inheritAspect:false}})
    f.deps.catalog=async()=>options
    await assert.rejects(f.op({...args,references:[{...args.references[0],index:0}]}),/REFERENCE_MISMATCH/)
    f.overrides['image.edit']=()=>({task_id:imageId,status:'queued'})
    await f.op(args)
    const sent=f.calls.filter(([n])=>['image.create','image.edit'].includes(n))
    assert.equal(sent.length,1)
    assert.equal(sent[0][0],edit?'image.edit':'image.create')
    assert.equal(sent[0][1].source_artifact_id,edit?other:undefined)
    assert.equal(sent[0][1].moss_mode,edit?'edit':undefined)
    assert.deepEqual(sent[0][1].reference_artifact_ids,edit?undefined:[other])
    group.project_id='unrelated'
    await assert.rejects(f.op({action:'imageResult',taskId:imageId}), /RESULT_MISMATCH/)
  }
})

test('mixed edit rechecks history after upload and keeps the selected base on retry', async () => {
  for (const historyFirst of [true, false]) {
    const {deps, calls, overrides} = fixture()
    const options = await deps.catalog()
    Object.assign(options[0], {edit:{max:2, scene:true, inheritAspect:false}})
    const host = {...deps, catalog:async () => options, pickedImages:new Map([[intentId, local]])}
    const fixed = 'vfa1_' + project
    const output = {index:0, artifact_id:fixed, sha256:hash, size_bytes:42}
    overrides['image.result'] = () => ({project_id:project, task_id:imageId, received_count:1,
      artifact_id:output.artifact_id, sha256:hash, outputs:[output]})
    overrides['image.edit'] = () => ({task_id:imageId, status:'queued'})
    const references = [{source:'history', taskId:imageId, index:0, sha256:hash}, {source:'picked', handle:intentId}]
    if (!historyFirst) references.reverse()
    const submit = () => runCreation('image', {...image, edit:true, references}, host)
    overrides.write = meta => {
      output.artifact_id = 'vfa1_' + intentId
      return {status:'hit', artifact_id:videoArtifact, sha256:meta.sha256, size:meta.size, mime:meta.mime}
    }
    await assert.rejects(submit(), /REFERENCE_MISMATCH/)
    assert.equal(calls.some(([name]) => name === 'image.edit'), false)
    output.artifact_id = fixed
    delete overrides.write
    await submit()
    const sent = calls.filter(([name]) => name === 'image.edit')
    assert.equal(sent.length, 1)
    assert.equal(sent[0][1].source_artifact_id, historyFirst ? fixed : videoArtifact)
    assert.deepEqual(sent[0][1].reference_artifact_ids, [historyFirst ? videoArtifact : fixed])
  }
})

test('image: reject missing base, unsupported edit and caller supplied file paths before writing', async () => {
  const f=fixture()
  await assert.rejects(f.op({...image,edit:true}),/EDIT_UNAVAILABLE/)
  const options=await f.deps.catalog()
  Object.assign(options[0],{maxImages:0,edit:{max:1,inheritAspect:true,scene:false}})
  f.deps.catalog=async()=>options
  const base={...image,edit:true,aspectRatio:undefined}
  await assert.rejects(f.op(base),/INVALID_REFERENCE_COUNT/)
  await assert.rejects(f.op({...base,references:[{source:'picked',handle:intentId,path:'x'}]}),/INVALID_CREATION_FIELD/)
  await assert.rejects(f.op({...base,aspectRatio:'16:9'}),/INHERITED_ASPECT/)
  assert.equal(f.calls.some(([n,args])=>n.endsWith('create')||args.action==='ensure'),false)
})

test('batch picks validate the full selection before issuing handles and preserve the single-file contract', async t => {
  const { deps, calls } = fixture('image')
  const pickedImages = new Map<string, File>()
  const files = [local, new File(['other'], 'second.webp')]
  const select = {action: 'pick', multiple: true}
  const host = { ...deps, pickedImages, uuid: () => crypto.randomUUID(), pickImages: async () => files }
  const previous = Object.getOwnPropertyDescriptors(globalThis)
  t.after(() => {
    for (const key of ['createImageBitmap', 'document']) {
      if (previous[key]) Object.defineProperty(globalThis, key, previous[key])
      else Reflect.deleteProperty(globalThis, key)
    }
  })
  Object.assign(globalThis, {
    createImageBitmap: async () => ({ width: 1, height: 1, close() {} }),
    document: { createElement: () => ({ getContext: () => ({ drawImage() {} }), toDataURL: () => 'preview' }) }
  })
  const result = await runCreation('image', select, host)
  assert.ok(Array.isArray(result))
  assert.deepEqual(result.map(item => pickedImages.get(item.handle)), files)
  assert.deepEqual(result.map(item => item.sha256), await Promise.all(files.map(async file => digest(await file.arrayBuffer()))))
  const single = await runCreation('image', { action: 'pick' }, host)
  assert.deepEqual(Object.keys(single as object).sort(), ['handle', 'thumbnail'])
  const prior = [...pickedImages]
  await assert.rejects(runCreation('image', { ...select, taskId: imageId, index: 0 }, host), /INVALID_CREATION_FIELD/)
  await assert.rejects(runCreation('image', { ...select, multiple: 'true' }, host), /INVALID_CREATION_FIELD/)
  await assert.rejects(runCreation('image', select, { ...host, pickImages: async () => [] }), /REQUEST_CANCELLED/)
  await assert.rejects(runCreation('image', select, { ...host, pickImages: async () => [local, new File([], 'bad.png')] }), /INVALID_REFERENCE_IMAGE/)
  await assert.rejects(runCreation('image', select, { ...host, pickImages: async () => Array(10).fill(local) }), /REFERENCE_LIMIT/)
  await assert.rejects(runCreation('image', select, { ...host, verifyPicker: async () => { throw Error('REVOKED') } }), /REVOKED/)
  assert.deepEqual([...pickedImages], prior)
  assert.equal(calls.length, 0)
})

test('video: references are read only, confined to personal MOSS output, never return prompts or paths', async () => {
  const { op, overrides, calls, deps } = fixture('video')
  assert.deepEqual(await op({ action: 'references' }), [])
  overrides['project.creation_space'] = () => ({ state: 'ready', project_id: project })
  const item = { project_id: project, engine: 'moss-image', status: 'completed', task_id: imageId, prompt }
  overrides['image.list'] = () => ({ tasks: [item] })
  const output = { artifact_id: 'vfa1_'+project, sha256: hash, index: 0, size_bytes: 8 }
  overrides['image.result'] = () => ({ ...item, ...output, received_count: 1, outputs: [output] })
  assert.deepEqual(await op({ action: 'references' }), [{ taskId: imageId, sha256: hash }])
  const imageThumbnail = async (id: string, scope: string, sha: string, task: string) => {
    assert.deepEqual([id, scope, sha, task], [output.artifact_id, project, hash, imageId])
    return 'preview'
  }
  const preview = (previewTaskId: string) => runCreation('video', { action:'references', previewTaskId }, { ...deps, imageThumbnail })
  assert.deepEqual(await preview(imageId), [{taskId: imageId, sha256: hash, thumbnail: 'preview'}])
  assert.deepEqual(await preview('imgtask-abcdef1234567890'), [])
  await assert.rejects(preview('not-a-task'), /INVALID_REFERENCE/)
  item.project_id = 'different'
  await assert.rejects(preview(imageId), /REFERENCE_MISMATCH/)
  await assert.rejects(op({ action: 'references' }), /REFERENCE_MISMATCH/)
  await assert.rejects(op({ action: 'references', projectId: project }), /INVALID_CREATION_FIELD/)
  assert.ok(calls.every(([, args]) => args.action !== 'ensure'))
})

test('image: only user submission ensures, exact key survives reload; cancellation is not instant success', async () => {
  const { op, overrides, calls, data } = fixture()
  await op({ action: 'history' })
  assert.deepEqual(calls, [['project.creation_space', { action: 'lookup' }, undefined]])
  await op(image)
  const submitted = calls.find(([name]) => name === 'image.create')![1]
  assert.deepEqual(submitted, { project_id: project, engine: image.path, model: image.model,
    prompt, aspect_ratio: '16:9', resolution: '1k', wait_seconds: 0, idempotency_key: submitted.idempotency_key })
  assert.match(submitted.idempotency_key, /^[a-f0-9-]{36}:[a-f0-9]{64}$/)
  assert.ok(![...data.entries()].find(([k])=>k.startsWith('vf.creation.v1:'))![1].includes(prompt))
  await assert.rejects(op(image), /ALREADY_SUBMITTED/)
  await op({ action: 'status', intentId })
  const result = await op({ action: 'cancel', intentId })
  assert.equal(result.cancelPending, true)
  overrides['image.result'] = () => ({ project_id: project, task_id: imageId, artifact_id: imageArtifact,
    sha256: hash, received_count: 1, outputs: [{ index: 0, artifact_id: imageArtifact, sha256: hash,
      size_bytes: 12, download_path: '/private' }] })
  assert.deepEqual(await op({ action: 'result', intentId }),
    { taskId: imageId, outputs: [{ index: 0, artifactId: imageArtifact, sha256: hash, bytes: 12 }] })
  assert.equal(calls.filter(([name]) => name.endsWith('.create')).length, 1)
})

test('lost response: readonly recovery checks exact project and business key; no resubmission', async () => {
  const { op, overrides, calls, data, context } = fixture()
  overrides['image.create'] = () => { throw new Error('network') }
  await assert.rejects(op(image), /RECEIPT_UNKNOWN/)
  const saved = JSON.parse([...data.entries()].find(([k])=>k.startsWith('vf.creation.v1:'))![1])[0]
  assert.equal(saved.taskId, undefined)
  await assert.rejects(op({ action: 'recover', intentId }), /MISMATCH/)
  overrides['image.status'] = args => ({ ...args, task_id: imageId, status: 'completed' })
  await op({ action: 'recover', intentId })
  overrides['image.status'] = args => ({ ...args, task_id: 'imgtask-0000000000000001', status: 'completed' })
  await assert.rejects(op({ action: 'cancel', intentId }), /INVALID_CREATION_RECEIPT/)
  context.userId = 'switched'
  await assert.rejects(op({ action: 'recover', intentId }), /NO_CREATION_RECEIPT/)
  assert.equal(calls.filter(([name]) => name.endsWith('.create') || name.endsWith('.cancel')).length, 1)
})

test('video: removing or replacing the selected frame stops before recording a generation intent', async () => {
  for (const stage of ['lock', 'write', 'preflight', 'confirm']) {
    const { deps, calls, data, overrides } = fixture('video')
    const pickedImages = new Map([[intentId, local]])
    const options = await deps.catalog()
    options[0].mode = 'image_to_video'
    const args = { ...video, reference: { source: 'picked', handle: intentId } }
    const writes: string[] = []
    let ready = false
    let retry = false
    const host = {
      ...deps, pickedImages, catalog: async () => options,
      async lock<T>(key: string, op: () => Promise<T>) {
        if (!retry && stage === 'lock' && key.startsWith('vf.reference.v1:')) pickedImages.delete(intentId)
        return op()
      },
      async writeReference(meta: Row, bytes: ArrayBuffer) {
        writes.push(meta.write_id)
        if (!retry && stage === 'write') pickedImages.delete(intentId)
        return deps.writeReference(meta, bytes)
      },
      async call(name: string, input: Row, id?: string) {
        const result = await deps.call(name, input, id)
        if (!retry && stage === 'preflight' && name === 'video.preflight') {
          pickedImages.set(intentId, new File([local], local.name))
        }
        return result
      }
    }
    overrides['project.creation_space'] = input => {
      if (input.action === 'ensure') ready = true
      else if (!retry && ready && stage === 'confirm') pickedImages.delete(intentId)
      return ready ? { state: 'ready', project_id: project } : { state: 'absent' }
    }
    await assert.rejects(runCreation('video', args, host), /REFERENCE_EXPIRED/)
    assert.equal(writes.length, stage === 'lock' ? 0 : 1)
    assert.equal(calls.filter(([name]) => name === 'video.preflight').length, ['lock', 'write'].includes(stage) ? 0 : 1)
    assert.equal(calls.some(([name]) => name === 'video.create'), false)
    assert.equal([...data.keys()].some(key => key.startsWith('vf.creation.v1:')), false)
    retry = true
    pickedImages.set(intentId, local)
    await runCreation('video', args, host)
    assert.equal(new Set(writes).size, 1)
    assert.equal(calls.filter(([name]) => name === 'video.create').length, 1)
  }
})

test('a viewer can select a verified history file for a new video without writing to the source project', async () => {
  const source = fixture('image'), target = fixture('video')
  source.context.userId = target.context.userId = 'viewer'
  const original = new Blob(['source bytes'], { type: 'image/png' })
  const sha256 = await digest(await original.arrayBuffer())
  const fixed = 'vfa1_01980000-0000-7000-8000-000000000099'
  Object.assign(source.deps, { imageOriginal: async (pid: string, task: string, artifact: string) => {
    assert.deepEqual([pid, task, artifact], ['', imageId, fixed])
    return original
  } })
  const fromDetail = await source.op({action:'imageTaskOriginal', taskId:imageId, artifactId:fixed, index:0, sha256})
  assert.ok(fromDetail instanceof Blob)
  assert.equal(source.calls.length, 0)
  // Simulate the user's explicit file choice. The direct MOSS transfer has a separate scope.
  target.deps.pick = async () => new File([fromDetail], 'selected.png', {type:'image/png'})
  target.overrides.write = meta => {
    assert.deepEqual(meta.source, {kind:'user_import', project_id:project})
    assert.equal(meta.sha256, sha256)
    return {status:'hit',artifact_id:videoArtifact,sha256,size:meta.size,mime:meta.mime}
  }
  await target.op(video)
  const creates = target.calls.filter(([name]) => name === 'video.create')
  assert.equal(creates.length, 1)
  assert.equal(creates[0][2], project)
  assert.equal(creates[0][1].references.images[0].artifact_id, videoArtifact)
  assert.equal(JSON.stringify(target.calls).includes(fixed), false)
  assert.equal(await digest(await original.arrayBuffer()), sha256)
})

test('video: staged file is consumed without another picker, expired handles cannot dispatch', async () => {
  const { deps, calls } = fixture('video')
  const pickedImages = new Map([[intentId, await deps.pick()]])
  const host = { ...deps, pickedImages, pick: async (): Promise<File> => { throw Error('DUPLICATE_PICKER') } }
  const args = { ...video, reference:{ source:'picked', handle:intentId } }
  await assert.rejects(runCreation('video', args, { ...host, pickedImages:new Map() }), /INVALID_HANDLE/)
  assert.equal(calls.some(([name]) => name === 'video.create' || name === 'video.import_chunk'), false)
  await runCreation('video', args, host)
  assert.equal(calls.filter(([name]) => name === 'video.create').length, 1)
  await runCreation('video', {action:'release',handle:intentId}, host)
  assert.equal(pickedImages.size, 0)
})

test('video: host-selected reference, preflight and create use identical inputs; report measured duration', async () => {
  const { op, overrides, calls } = fixture('video')
  await op(video)
  const preflight = calls.find(([name]) => name === 'video.preflight')![1]
  const { idempotency_key, ...args } = calls.find(([name]) => name === 'video.create')![1]
  assert.ok(idempotency_key)
  assert.deepEqual(args, preflight)
  assert.equal(args.references.images[0].artifact_id, videoArtifact)
  assert.equal(JSON.stringify(calls).includes('private.png'), false)
  assert.equal(calls.filter(([name]) => name.includes('.import_')).length, 0)
  overrides['video.result'] = () => ({
    project_id: project, task_id: videoId, video_task_id: videoId, artifact_id: 'vfa1_' + intentId,
    status: 'succeeded', media: { duration_ms: 5167, mime: 'video/mp4', size: 128, sha256: hash }
  })
  assert.deepEqual(await op({ action: 'result', intentId }),
    { taskId: videoId, outputs: [{ artifactId: 'vfa1_' + intentId, sha256: hash, duration: 5.167 }] })
  const final = {project_id: project, task_id: videoId, status:'succeeded', artifact_id:'vfa1_' + intentId,
    media:{mime:'video/mp4', size:128, sha256:hash}}
  overrides['video.result'] = () => final
  assert.deepEqual(await op({action:'result', intentId}),
    {taskId:videoId, outputs:[{artifactId:final.artifact_id,sha256:hash}]})
  for (const change of [{artifact_id:'art_'+'b'.repeat(32)}, {output_artifact_id:'vfa1_' + project},
    {media:{...final.media, size:0}}, {media:{...final.media, mime:'image/png'}}, {video_task_id:'other'}]) {
    overrides['video.result'] = () => ({...final, ...change})
    await assert.rejects(op({action:'result',intentId}), /RESULT_MISMATCH|UNVERIFIED_ARTIFACT/)
  }
  overrides['video.result'] = () => ({ task_id: videoId, project_id: 'other' })
  await assert.rejects(op({ action: 'result', intentId }), /RESULT_MISMATCH/)
})

test('a verified MOSS handoff feeds H3 once; lost response recovery never imports or submits again', async () => {
  const { op, deps, overrides, data, calls } = fixture('video')
  const tool = (name: string, keys: string) => ({
    name, inputSchema: { properties: Object.fromEntries(keys.split(' ').map(k => [k, {}])) }
  })
  deps.space = creationSpaceClient(deps.call, async () => [
    tool('image.archive_for_video', 'project_id task_id expected_sha256'),
  ])
  const fixed = 'vfa1_' + intentId
  overrides['image.archive_for_video'] = () => ({
    status: 'archived', artifact_id: fixed, media_type: 'image/png', size: 120, sha256: hash
  })
  const catalog = deps.catalog
  deps.catalog = async () => (await catalog()).map(row => ({ ...row, acceptsUpload: false, referenceCount: 1 }))
  overrides['video.preflight'] = args => {
    assert.equal(args.references.images[0].artifact_id, fixed)
    return { status:'validated', operator_app_id:'video-engine-cluster', wake_on_task:true, submission_lookup:true,
      prompt:prompt.trim(), input_digest:'sha256:'+hash, reference_mapping:[{tag:'<Picture 1>',role:'images',artifact_id:fixed}],
      resolved_output:{requested_seconds:5, requested_aspect_ratio:'16:9', width:1344,height:768,frames:124,fps:24,video_duration_seconds:124/24} }
  }
  overrides['video.create'] = () => { throw new Error('network lost') }
  await assert.rejects(op({ ...video, reference: { source: 'moss', taskId: imageId, sha256: hash } }), /RECEIPT_UNKNOWN/)
  const saved = JSON.parse([...data.entries()].find(([k])=>k.startsWith('vf.creation.v1:'))![1])[0]
  overrides['video.status'] = args => {
    assert.deepEqual(args, { project_id: project, idempotency_key: saved.key })
    return { ...args, task_id: videoId, video_task_id: videoId, status: 'warming' }
  }
  const count = calls.length
  assert.equal((await op({ action: 'recover', intentId })).taskId, videoId)
  assert.deepEqual(calls.slice(count).map(([name]) => name), ['project.creation_space', 'video.status'])
  assert.deepEqual(calls.filter(([name]) => !name.startsWith('project.')).map(([name]) => name),
    ['image.archive_for_video', 'video.preflight', 'video.create', 'video.status'])
})

test('schema, service readiness and preflight failures all prevent generation', async () => {
  for (const patch of [{ projectId: 'other' }, { tool: 'video.create' }, { durationSeconds: 3 },
    { reference: { source: 'upload', url: 'https://example.invalid' } }, { path: 'fal' }]) {
    const { op, calls } = fixture('video')
    await assert.rejects(op({ ...video, ...patch }))
    assert.equal(calls.some(([name, args]) => name.endsWith('.create') || args.action === 'ensure'), false)
  }
  const { op, calls, overrides } = fixture('video')
  overrides['video.preflight'] = () => ({ status: 'validated', resolved_output: {}, reference_mapping: [] })
  await assert.rejects(op(video), /PREFLIGHT_MISMATCH/)
  overrides.write = () => ({ status: 'committed', project_id: 'other' })
  await assert.rejects(op(video), /REFERENCE_MISMATCH/)
  assert.equal(calls.some(([name]) => name === 'video.create'), false)
})

test('MJ is one native group, no fallback or default budget', async () => {
  const { deps, op, calls } = fixture()
  const [base] = await deps.catalog()
  const group = { path: 'midjourney', model: 'midjourney-v9', nativeCandidates: 4 }
  deps.catalog = async () => [{ ...base, ...group }]
  const input = { action: 'submit', intentId, prompt, path: group.path, model: group.model, aspectRatio: '16:9' }
  await assert.rejects(op({ ...input, budgetLimit: '1.5' }), /INVALID_CREATION_FIELD/)
  await op(input)
  const writes = calls.filter(([name]) => name === 'image.create')
  assert.equal(writes.length, 1)
  assert.equal(writes[0][1].engine, 'midjourney')
  assert.equal('budget_unit' in writes[0][1], false)
  assert.equal('budget_limit' in writes[0][1], false)
  assert.equal(writes[0][1].speed, 'relax')
  assert.equal('resolution' in writes[0][1], false)
})

test('recovery rejects journal entries with a shared key or a coerced intent id', async () => {
  const { op, calls, data } = fixture()
  await op(image)
  const [key, raw] = [...data.entries()][0]
  const [row] = JSON.parse(raw)
  data.set(key, JSON.stringify([row, { ...row, intentId: uuid() }]))
  await assert.rejects(op({ action: 'recover', intentId }), /INVALID_CREATION_JOURNAL/)
  data.set(key, JSON.stringify([{ ...row, intentId: [intentId] }]))
  await assert.rejects(op({ action: 'history' }), /INVALID_CREATION_JOURNAL/)
  assert.equal(calls.filter(([name]) => name === 'image.create').length, 1)
})

test('malformed storage, failed lookup or stale project never dispatch create', async () => {
  const { op, deps, overrides, calls } = fixture()
  deps.storage.setItem = () => { throw new Error('quota') }
  await assert.rejects(op(image), /quota/)
  overrides['project.creation_space'] = ({ action }) => ({
    state: 'ready', project_id: action === 'ensure' ? uuid() : project
  })
  await assert.rejects(op(image), /SPACE_CHANGED/)
  overrides['project.creation_space'] = () => ({ error: 'offline' })
  await assert.rejects(op(image))
  assert.equal(calls.some(([name]) => name.endsWith('.create')), false)
})

test('lost upload receipt keeps the write ID across rename and never submits on uncertain state', async () => {
  const { op, calls, overrides, deps, data } = fixture('video')
  const ids: string[] = []
  let serial = 20
  deps.uuid = () => project.slice(0,-2) + (++serial)
  overrides.write = meta => {
    ids.push(meta.write_id)
    if (ids.length === 1) throw Error('lost')
    if (ids.length <= 3) return {status:ids.length === 2 ? 'pending' : 'ambiguous'}
    return {status:'hit',artifact_id:videoArtifact,sha256:meta.sha256,size:meta.size,mime:meta.mime}
  }
  await assert.rejects(op(video), /lost/)
  deps.pick = async () => new File([local],'renamed.PNG')
  for (let i = 0; i < 2; i++) await assert.rejects(op(video), /REFERENCE_NOT_READY/)
  assert.equal(calls.some(([n]) => n.startsWith('video.')),false)
  await op(video)
  assert.equal(new Set(ids).size,1)
  assert.equal(calls.filter(([n]) => n === 'video.create').length,1)
  assert.doesNotMatch(JSON.stringify([...data]), /private|renamed|fixture/)
  deps.context.userId = 'other'
  await op(video)
  assert.notEqual(ids[4],ids[0])
})

test('invalid fixed receipts cannot reach preflight', async () => {
  const {op, overrides, calls} = fixture('video')
  for (const patch of [{size:99},{sha256:hash},{mime:'image/jpeg'},{artifact_id:imageArtifact},{upload_id:project}]) {
    overrides.write = m => ({status:'hit',artifact_id:videoArtifact,sha256:m.sha256,size:m.size,mime:m.mime,...patch})
    await assert.rejects(op(video), /REFERENCE_MISMATCH/)
  }
  assert.equal(calls.some(([n]) => n.startsWith('video.')),false)
})

test('image to video uses one selected first frame without a tail', async () => {
  const {deps, op, calls} = fixture('video')
  const options = await deps.catalog()
  options[0].mode = 'image_to_video'
  deps.catalog = async () => options
  await op(video)
  for (const tool of ['video.preflight','video.create']) {
    const args = calls.find(([name]) => name === tool)![1]
    assert.equal(args.mode,'image_to_video')
    assert.deepEqual(args.references,{images:[{artifact_id:videoArtifact,purpose:'first_frame'}]})
  }
})

test('video history selection verifies the preview and reuses the same fixed ID without an upload', async t => {
  const previous = Object.getOwnPropertyDescriptors(globalThis)
  t.after(() => {
    for (const key of ['createImageBitmap', 'document']) {
      if (previous[key]) Object.defineProperty(globalThis, key, previous[key])
      else Reflect.deleteProperty(globalThis, key)
    }
  })
  Object.assign(globalThis, {
    createImageBitmap: async () => ({ width: 1, height: 1, close() {} }),
    document: { createElement: () => ({ getContext: () => ({ drawImage() {} }), toDataURL: () => 'preview' }) }
  })
  const {deps,overrides,calls}=fixture()
  const fixed='vfa1_'+project, sha256=await digest(await local.arrayBuffer())
  const entry={role:'images',artifact_id:fixed,sha256}
  const task={project_id:project,task_id:videoId,video_task_id:videoId,reference_mapping:[entry]}
  overrides['video.list']=()=>({tasks:[task],total:1})
  overrides['video.status']=()=>task
  overrides.write=()=>assert.fail('must not re-upload history images')
  const options=await deps.catalog()
  Object.assign(options[0],{maxImages:2})
  await deps.space.beginWrite()
  let file=new File(['wrong'],'wrong.png')
  const host={...deps,catalog:async()=>options,pickedImages:new Map<string,File>(),
    videoFile:async(...args:unknown[])=>{
      assert.deepEqual(args,[fixed,project,videoId,sha256,0])
      return file
    }}
  const run=(args:Row)=>runCreation('image',args,host)
  assert.deepEqual(await run({action:'videoReferences'}),{items:[{taskId:videoId,index:0}],total:1,unavailable:false})
  const select={action:'pick',taskId:videoId,index:0}
  await assert.rejects(run(select),/REFERENCE_MISMATCH/)
  assert.equal(host.pickedImages.size,0)
  file=new File([local],'preview.png')
  const picked=await run(select) as Row
  assert.deepEqual(Object.keys(picked).sort(),['handle','thumbnail'])
  const submit={...image,references:[{source:'picked',handle:picked.handle}]}
  task.reference_mapping=[{...entry,artifact_id:'vfa1_'+intentId}]
  await assert.rejects(run(submit),/REFERENCE_MISMATCH/)
  task.reference_mapping=[{...entry,artifact_id:'art_'+'b'.repeat(32)}]
  await assert.rejects(run(submit),/REFERENCE_MISMATCH/)
  task.reference_mapping=[entry]
  await run(submit)
  const created=calls.filter(([tool])=>tool==='image.create')
  assert.equal(created.length,1)
  assert.deepEqual(created[0][1].reference_artifact_ids,[fixed])
})

test('image quote uses lookup only, validates native specifications and leaves no intent', async () => {
  const { op, overrides, calls, data } = fixture()
  const query = { ...image, action: 'quote' }
  assert.deepEqual(await op(query), { status: 'needsSpace' })
  assert.deepEqual(calls.map(([, args]) => args.action), ['lookup'])
  await op({ ...image, action: 'prepareReferences' })
  const basis = { count: 1, engine: image.path, action: 'generate', model: image.model, resolution: '1k',
    reference_count: 0, aspect_ratio: '16:9' }
  overrides['image.budget'] = ({tool,arguments:args}) => {
    assert.equal(tool, 'image.create')
    assert.equal(args.project_id, project)
    assert.equal(args.idempotency_key, undefined)
    return { tool, basis, items: [], estimated_at: '2026-12-29T00:00:00Z', status: 'free', points: null, reason: null }
  }
  assert.deepEqual(await op(query), { status:'quoted', project, lines:['本次免费'], uncertain:false })
  basis.model = 'other'
  await assert.rejects(op(query), /INVALID_CREATION_QUOTE/)
  await assert.rejects(op({ ...image, expectedProject: intentId }), /CREATION_SPACE_CHANGED/)
  assert.equal(data.size, 0)
  assert.equal(calls.some(([name]) => name === 'image.create'), false)
})

test('video only prepares a selected frame on explicit request, and quotes without preflight', async () => {
  const { op, deps, overrides, data, calls } = fixture('video')
  const files = new Map([[intentId, local]])
  Object.assign(deps, { pickedImages: files })
  overrides['project.creation_space'] = () => ({ state: 'ready', project_id: project })
  const input = { ...video, action: 'quote', reference: { source: 'picked', handle: intentId } }
  assert.deepEqual(await op(input), { status: 'needsReferences' })
  assert.equal(data.size, 0)
  await op({ ...input, action: 'prepareReferences' })
  overrides.write = () => assert.fail('re-upload')
  overrides['video.budget'] = ({tool,arguments:args}) => {
    assert.equal(tool, 'video.create')
    assert.equal(args.references.images[0].artifact_id,videoArtifact)
    assert.equal(args.idempotency_key, undefined)
    return { tool, basis:{ count:1, model:video.model, route:video.path, mode:'reference_to_video',
      duration_seconds:5, reference_count:1, aspect_ratio:'16:9', quality_profile:video.qualityProfile },
      items:[], estimated_at:'2026-12-29T00:00:00Z', status:'free', points:null, reason:null }
  }
  assert.deepEqual(await op(input), { status:'quoted', project, lines:['本次免费'], uncertain:false })
  assert.equal(calls.some(([n])=>n==='video.preflight'||n==='video.create'),false)
  files.set(intentId,new File([local], 'different.png'))
  await assert.rejects(op({...input, action:'submit',expectedProject:project}), /REFERENCE_PREPARATION_REQUIRED/)
  assert.equal(calls.some(([n])=>n==='video.create'), false)
  files.set(intentId,local)
  await op({...input, action:'submit',expectedProject:project})
  const sent=calls.find(([n])=>n==='video.create')![1]
  assert.equal(sent.expectedProject,undefined)
  assert.equal(sent.references.images[0].artifact_id,videoArtifact)
})

test('only media quotes identify unsupported options by the structured code', () => {
  const body = { error: { code: 'capability_not_supported' } }
  assert.ok(unsupportedMediaQuote('image.budget', body))
  assert.ok(unsupportedMediaQuote('video.budget', body))
  assert.equal(unsupportedMediaQuote('video.create', body), false)
  for (const detail of [null, [], {message:'capability_not_supported'}, {code:'forbidden'}, {code:'estimate_unavailable'}])
    assert.equal(unsupportedMediaQuote('video.budget', {error:detail}), false)
})
