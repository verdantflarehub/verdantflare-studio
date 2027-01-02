import test from 'node:test'
import assert from 'node:assert/strict'
import { ChannelNotAdmitted } from '../src/platform/creation-flow.ts'
import { projectCreation } from '../src/platform/project-creation.ts'

const projectId = '01912345-1234-7123-8100-000000000001',
  revisionId = '01912345-1234-7123-8100-000000000002',
  intentId = '01912345-1234-7123-8100-000000000003'
const context = {
  userId: 'user',
  stationId: 'station',
  organizationId: 'org',
  appId: 'project',
  installationId: 'installation',
  contextRevision: '1',
}
function setup(medium: string) {
  const saved = new Map<string, string>(),
    calls: string[] = []
  const row = {
    prompt: { value: 'test' },
    requirement: { value: '从近处的叶脉拉远，最后才发现整片森林。' },
    lyrics: { value: 'song' },
    lighting: { value: '保留', human: true },
  }
  const manifest = {
    category: medium === 'video' ? 'creative_video' : medium,
    extensions: { 'studio.workbench': { main: row } },
    domain_documents: [],
  }
  const opened = {
    project_id: projectId,
    manifest,
    head_revision_id: revisionId,
    revision_id: revisionId,
    can_write: true,
  }
  const string = { type: 'string' }
  const operations = [
    'capabilities',
    'create',
    'generate',
    'preflight',
    'list',
    'status',
    'result',
    'cancel',
    'import_prepare',
    'import_chunk',
    'import_status',
    'import_commit',
  ]
  const host = {
    authorize: async () => {},
    uuid: () => intentId,
    lock: async (key, run) => run(),
    storage: {
      getItem: (k) => saved.get(k) ?? null,
      setItem: (k, v) => saved.set(k, v),
      removeItem: (k) => saved.delete(k),
    },
    list: async () =>
      operations.map((op) => ({
        name: medium + '.' + op,
        inputSchema: {
          properties: {
            project_id: string,
            idempotency_key: string,
            request_id: string,
            task_id: string,
            creation_spec: {},
            instructions: {},
            lyrics: {},
            seed: {},
            candidate_number: {},
            max_duration_seconds: {},
          },
        },
      })),
    async call(tool, args, id) {
      calls.push(tool)
      assert.notEqual(tool, 'project.creation_space')
      if (tool === 'project.open') return opened
      if (tool === 'project.skill_guide') {
        assert.equal(args.locked, 'lighting=保留；retake=保留原走位')
        return {
          director: 'director-film',
          tasks: [
            {
              role: 'crew-movement',
              stage: 'shoot',
              question: '怎样运动',
              field: 'camera',
              internal: 'hidden',
            },
          ],
        }
      }
      if (tool === 'image.capabilities')
        return {
          engines: [
            {
              engine: 'test',
              model: 'test',
              enabled: true,
              modes: ['generate'],
              aspect_ratios: ['1:1'],
              adapter_version: 'v2',
              project_write_authorization_required: true,
              readiness: 'not_checked',
            },
          ],
        }
      if (tool === 'video.capabilities')
        return {
          routes: [
            {
              route: 'flow',
              model: 'veo',
              enabled: true,
              configured: true,
              can_submit: true,
              readiness: 'not_checked',
              modes: ['text_to_video'],
              aspect_ratios: ['16:9'],
              reference_limits: { images: 3 },
              duration_seconds: { minimum: 4, maximum: 8, enum: [4, 6, 8] },
            },
          ],
        }
      if (args.creation_spec)
        return {
          operation: 'music.generate',
          engine: 'music3',
          channel: 'local',
          accepting: true,
          recovery: 'request_id',
          text_limits: { lyrics: 5000, instructions: 1000 },
          bounds: {
            candidate_number: { minimum: 1, maximum: 99 },
            max_duration_seconds: { minimum: 15, maximum: 200 },
            seed: { minimum: 0, maximum: 99999 },
          },
        }
      assert.equal(id, projectId)
      if (tool.endsWith('.status') && args.task_id) assert.deepEqual(Object.keys(args), ['task_id'])
      else assert.equal(args.project_id, projectId)
      if (tool === 'video.preflight')
        return {
          status: 'validated',
          can_submit: true,
          input_digest: 'sha256:' + 'a'.repeat(64),
          resolved_output: args,
        }
      if (medium === 'music')
        return { status: 'running', operation: 'music.generate', project_id: id, request_id: args.request_id }
      const task_id = medium === 'image' ? 'imgtask-0123456789abcdef' : 'video_task_' + 'a'.repeat(32)
      return {
        status: 'running',
        task_id,
        project_id: id,
        idempotency_key: args.idempotency_key,
        ...(medium === 'video' ? { video_task_id: task_id } : {}),
      }
    },
  }
  const run = (args) =>
    projectCreation({ projectId, revisionId, medium, object: 'main', ...args }, context, host)
  return { run, calls, opened, manifest, saved, host }
}
for (const medium of ['video', 'image', 'music'])
  test(
    'project ' + medium + ' uses existing scope, verifies revision and recovers without repeated generation',
    async () => {
      const { run, calls, opened, manifest, saved, host } = setup(medium)
      const models = await run({ action: 'catalog' })
      const submit =
        medium === 'music'
          ? { action: 'submit', intentId, lyrics: 'song', style: 'test', seconds: 60, candidate: 1 }
          : {
              action: 'submit',
              intentId,
              prompt: medium === 'video' ? 'test\n灯光 · 保留' : 'test',
              model: models[0].model,
              path: models[0].path,
              revision: models[0].revision,
              aspectRatio: models[0].aspectRatios[0],
              ...(medium === 'video' ? { durationSeconds: 6 } : {}),
            }
      const originalCall = host.call
      host.call = async (tool, args, scope) => {
        if (tool !== medium + '.budget') return originalCall(tool,args,scope)
        assert.equal(scope,projectId)
        assert.equal(args.arguments.idempotency_key,undefined)
        assert.equal(args.arguments.request_id,undefined)
        return {tool:args.tool, status:'free', items:[], reason:null, points:null, estimated_at:'2026-12-29T00:00:00Z',
          basis:{ ...Object.fromEntries(Object.entries(args.arguments).filter(([key])=>['engine','model','route','duration_seconds','max_duration_seconds','mode','aspect_ratio','resolution','quality_profile','speed'].includes(key))), count:1, reference_count:0, action:'generate', version_count:1 }}
      }
      const preview = await run({...submit,action:'quote'})
      assert.deepEqual(preview,{status:'quoted',projectId,revisionId,lines:['本次免费'],uncertain:false})
      assert.equal(saved.size,0)
      host.call = originalCall
      const write = medium === 'music' ? 'music.generate' : medium + '.create'
      assert.ok(!calls.includes(write))
      assert.deepEqual(await run({ ...submit, revisionId: intentId }), { intentId, status: 'not_sent' })
      const changed = medium === 'music' ? { lyrics: 'changed' } : { prompt: 'changed' }
      assert.deepEqual(await run({ ...submit, ...changed }), { intentId, status: 'not_sent' })
      const response = await run(submit)
      assert.equal(response.status, 'running')
      assert.equal((await run({ action: 'status', intentId })).status, 'running')
      manifest.extensions['studio.workbench'].main.generation = {
        value: JSON.stringify({ ...response, intentId }),
      }
      saved.clear()
      assert.equal((await run({ action: 'status', intentId })).status, 'running')
      await assert.rejects(run({ action: 'status', intentId: revisionId }))
      assert.equal(calls.filter((v) => v === write).length, 1)
      assert.ok(!calls.includes('project.skill_guide'))
      if (medium === 'video') {
        manifest.extensions['studio.workbench'].main.retake = { value: '保留原走位', human: true }
        assert.equal((await run({ ...submit, intentId: revisionId })).status, 'not_sent')
        await assert.rejects(run({ action: 'status', intentId, object: 'draft/other' }))
        assert.ok(calls.indexOf('video.preflight') < calls.indexOf(write))
        const plan = await run({ action: 'plan' })
        assert.equal(plan.tasks[0].internal, undefined)
        manifest.domain_documents.push({ document_type: 'project-content' })
        assert.equal((await run(submit)).status, 'not_sent')
      }
      opened.can_write = false
      await assert.rejects(run({ action: 'catalog' }))
    },
  )

test('preflight failure permits correction, a lost write receipt never does', async () => {
  const { run, host, calls, saved } = setup('video')
  const [model] = await run({ action: 'catalog' })
  const submit = {
    action: 'submit',
    intentId,
    prompt: 'test\n灯光 · 保留',
    path: model.path,
    model: model.model,
    revision: model.revision,
    aspectRatio: '16:9',
    durationSeconds: 6,
  }
  const original = host.call
  let reject = true
  host.call = async (...args) => {
    const res = await original(...args)
    if (args[0] === 'video.preflight' && reject) return { can_submit: false }
    if (args[0] === 'video.create') throw Error('timeout')
    return res
  }
  assert.deepEqual(await run(submit), { intentId, status: 'not_sent' })
  assert.deepEqual([...saved.values()], [intentId])
  assert.deepEqual(await run({ action: 'status', intentId }), { intentId, status: 'not_sent' })
  assert.ok(!calls.includes('video.status'))
  reject = false
  await assert.rejects(run(submit), /CREATION_RECEIPT_UNKNOWN/)
  await assert.rejects(run(submit), /INTENT_ALREADY_SUBMITTED/)
  assert.equal((await run({ action: 'status', intentId })).status, 'running')
  assert.equal(calls.filter((t) => t === 'video.create').length, 1)
})

test('failed final music permission check releases only the unsent reservation', async () => {
  const { run, host, saved, calls } = setup('music')
  const original = host.call
  host.call = async (...args) => {
    if (saved.size && args[0] === 'project.open') throw Error('revoked')
    return original(...args)
  }
  const submit = { action: 'submit', intentId, lyrics: 'song', style: 'test', seconds: 60, candidate: 1 }
  assert.deepEqual(await run(submit), { intentId, status: 'not_sent' })
  assert.equal(saved.size, 0)
  assert.ok(!calls.includes('music.generate'))
  host.call = original
  assert.equal((await run(submit)).status, 'running')
  await assert.rejects(run(submit), /SONG_PENDING/)
  assert.equal(saved.size, 1)
})

for (const medium of ['image', 'video']) {
  test('project ' + medium + ' obtains the archive order only from the original task result', async () => {
    const { run, manifest, host, opened, saved, calls } = setup(medium)
    const taskId = medium === 'image' ? 'imgtask-0123456789abcdef' : 'video_task_' + 'a'.repeat(32)
    const orderId = medium + '_order_' + 'a'.repeat(32)
    manifest.extensions['studio.workbench'].main.generation = { value: JSON.stringify({ intentId, taskId }) }
    const artifact_id = 'vfa1_' + revisionId, sha256 = 'b'.repeat(64)
    const raw = { task_id: taskId, project_id: projectId, artifact_id, order_id: orderId,
      ...(medium === 'image'
        ? { sha256, received_count: 1, outputs: [{ index: 0, size_bytes: 120, artifact_id, sha256 }] }
        : { status: 'succeeded', media: { mime: 'video/mp4', sha256, size: 120 } }) }
    const initial = host.call
    let revoke = false
    host.call = async (tool, args, scope) => {
      if (tool !== medium + '.result') return initial(tool, args, scope)
      assert.deepEqual(args, { task_id: taskId })
      assert.equal(scope, projectId)
      if (revoke) opened.can_write = false
      return raw
    }
    const read = () => run({ action: 'result', intentId })
    const out = await read()
    assert.equal(out.taskId, taskId)
    assert.equal(out.orderId, orderId)
    assert.equal(out.outputs[0].artifactId, artifact_id)
    raw.order_id = (medium === 'image' ? 'video' : 'image') + '_order_' + 'a'.repeat(32)
    await assert.rejects(read, /INVALID_GENERATION_ORDER/)
    raw.order_id = orderId
    raw.task_id = 'unrelated'
    await assert.rejects(read, /RESULT_MISMATCH/)
    raw.task_id = taskId
    delete raw.order_id
    assert.equal((await read()).orderId, undefined)
    await assert.rejects(run({ action: 'result', intentId, orderId }))
    const bind = value => {
      manifest.extensions['studio.workbench'].main.generation.value = JSON.stringify({ intentId, ...value })
    }
    bind(out)
    await assert.rejects(read, /RESULT_MISMATCH/)
    raw.order_id = medium + '_order_' + 'c'.repeat(32)
    await assert.rejects(read, /RESULT_MISMATCH/)
    raw.order_id = orderId
    assert.deepEqual(await read(), out)
    for (const change of [{ artifactId: 'vfa1_' + intentId }, { sha256: 'c'.repeat(64) }]) {
      bind({ ...out, outputs: [{ ...out.outputs[0], ...change }] })
      await assert.rejects(read, /RESULT_MISMATCH/)
    }
    bind({ taskId })
    const [model] = await run({ action: 'catalog' })
    await run({ action: 'submit', intentId, prompt: medium === 'video' ? 'test\n灯光 · 保留' : 'test',
      model: model.model, path: model.path, revision: model.revision, aspectRatio: model.aspectRatios[0],
      ...(medium === 'video' ? { durationSeconds: 6 } : {}) })
    assert.ok(saved.size)
    bind({ ...out, orderId: medium + '_order_' + 'c'.repeat(32) })
    await assert.rejects(read, /RESULT_MISMATCH/)
    bind(out)
    assert.deepEqual(await read(), out)
    assert.equal(calls.filter(tool => tool === medium + '.create').length, 1)
    revoke = true
    await assert.rejects(read, /PROJECT_CREATION_DENIED/)
    opened.can_write = true
    revoke = false
    if (medium === 'image') {
      raw.outputs.push({ ...raw.outputs[0], index: 1, artifact_id: 'vfa1_' + intentId })
      raw.received_count++
      assert.equal((await read()).outputs.length, 2)
      raw.outputs[0].artifact_id = raw.artifact_id = 'art-0123456789abcdef'
      await assert.rejects(read, /UNVERIFIED_ARTIFACT/)
    }
  })
}

test('director planning reads only the targeted human decisions and preserves routine checks', async () => {
  for (const [category, key] of [['ai_short_drama', 'scene'], ['creative_video', 'brief'], ['video', 'brief']]) {
    const { manifest, host, run } = setup('video')
    manifest.category = category
    const object = category === 'ai_short_drama' ? 'shot/E2/S1/SH003' : 'shot/SH003'
    const human = (value: string) => ({ human: true, value })
    const row = {
      requirement: human('请安排接绳的镜头'),
      prompt: human('露刀后停一拍'),
      [key]: human('接住绳结'),
      board: { human: false, value: '机器建议' },
      camera: human('固定机位'),
      lighting: human('风灯保持亮着'),
      retake: human(''),
      selected: human('unrelated-file'),
    }
    Object.assign(manifest.extensions['studio.workbench'], {
      [object]: row,
      'shot/E1/S1/SH003': { lighting: human('另一集的灯') },
    })
    const original = host.call, before = JSON.stringify(manifest)
    const tasks = [
      { stage: 'frame', role: 'crew-lighting', question: '哪里需要补光', field: 'composition' },
      { stage: 'shoot', role: 'crew-shot', question: '确认接点', field: 'beats', routine: true },
    ]
    const seen = []
    host.call = async (name, args, id) => {
      seen.push(name)
      if (name !== 'project.skill_guide') return original(name, args, id)
      assert.deepEqual(args, {
        stage: 'plan', project_id: projectId, revision: revisionId, problem: row.requirement.value,
        locked: 'prompt=露刀后停一拍；' + key + '=接住绳结；camera=固定机位；lighting=风灯保持亮着；retake=已明确清空',
      })
      return { director: 'director-film', tasks }
    }
    assert.deepEqual((await run({ action: 'plan', object })).tasks, tasks)
    assert.deepEqual(seen, ['project.open', 'project.skill_guide'])
    assert.equal(JSON.stringify(manifest), before)
  }
})

test('a long human decision is never dropped or truncated to request a director plan', async () => {
  const { host, run, manifest } = setup('video')
  const row = manifest.extensions['studio.workbench'].main
  delete row.lighting
  row.prompt = { value: '🌙'.repeat(233), human: true }
  const original = host.call, queries = []
  host.call = async (name, args, id) => {
    if (name !== 'project.skill_guide') return original(name, args, id)
    queries.push(args)
    return { director: 'director-film', tasks: [] }
  }
  await run({ action: 'plan' })
  assert.equal(queries[0].locked, 'prompt=' + row.prompt.value)
  row.prompt.value += '亮'
  await assert.rejects(run({ action: 'plan' }), /SCOPE_TOO_LARGE/)
  row.requirement.value = '改'.repeat(241)
  row.prompt.value = ''
  await assert.rejects(run({ action: 'plan' }), /SCOPE_TOO_LARGE/)
  assert.equal(queries.length, 1)
})

for (const [label, category, object] of [
  ['drama frame', 'ai_short_drama', 'frame/E2/S1/SH003'],
  ['drama appearance', 'ai_short_drama', 'look/E2/S1/SH003/coat'],
  ['drama default portrait', 'ai_short_drama', 'look/coat/day'],
  ['creative frame', 'creative_video', 'frame/SH003'],
  ['legacy frame', 'video', 'frame/SH003'],
]) for (const guide of [true,false]) for (const edit of [true, false]) test(label+' '+(guide?'with a guide ':'')+'binds the saved reference to ' + (edit ? 'image.edit' : 'image.create'), async () => {
  const { host, manifest, run, calls, opened } = setup('image')
  manifest.category = category
  manifest.domain_documents.push({ document_type:'project-content', file_id:projectId })
  manifest.files = [
    { file_id:projectId, path:'content.json', content_ref:{version_id:revisionId} },
    { file_id:revisionId, path:'current.png', content_ref:{version_id:intentId} },
  ]
  const row = manifest.extensions['studio.workbench'][object] = {
    source: { value:revisionId, human:true }, prompt:{value:'改风灯', human:true},
    reference:{ value:revisionId, file_version:intentId, human:true },
  }
  if(object.startsWith('look/')){
    row.look_state={value:'day',human:true}
    row.look_version={value:'v1',human:true}
    for(const field of Object.values(row))field.version=revisionId
  }
  const version = '01900000-0000-7000-8000-000000000049'
  if (guide) {
    for(const field of Object.values(row))field.version=revisionId
    row.guide={value:version,file_version:version,version:revisionId,human:true}
    manifest.files.push({file_id:version,path:'guide.webp',content_ref:{version_id:version}})
  }
  let maximum=1
  const list = host.list, call = host.call
  const string = {type:'string'}
  host.list = async () => [...(await list()).map(t => {
    if (t.name==='image.create') t.inputSchema.properties.reference_artifact_ids = {type:'array'}
    return t
  }), {name:'image.edit',inputSchema:{properties:{engine:string,model:string,source_artifact_id:string,reference_artifact_ids:{type:'array'},
    prompt:string,project_id:string,idempotency_key:string}}}]
  const sent = []
  host.call = async (...args) => {
    const result = await call(...args)
    if (args[0]==='image.capabilities') Object.assign(result.engines[0], {
      modes:edit?['generate','edit']:['generate'],max_reference_images:maximum,accepts_reference_artifacts:true,
    })
    if (['image.edit','image.create'].includes(args[0])) sent.push(args)
    return result
  }
  await assert.rejects(run({action:'catalog'}))
  const [opt] = await run({object, action:'catalog'})
  const submit = {object, action:'submit',intentId, prompt:'改风灯', model:opt.model,path:opt.path,
    revision:opt.revision,aspectRatio:'1:1',...(edit?{edit:true}:{})}
  for (const patch of [{reference:{}},{prompt:'changed'},{object:'shot/E2/S1/SH003'},{revisionId:intentId}])
    assert.equal((await run({...submit,...patch})).status,'not_sent')
  row.source.value = intentId
  assert.equal((await run(submit)).status,'not_sent')
  row.source.value = revisionId
  row.reference.human = false
  assert.equal((await run(submit)).status,'not_sent')
  row.reference.human = true
  opened.production_phase = 'shooting'
  assert.equal((await run(submit)).status,'not_sent')
  delete opened.production_phase
  if (guide) {
    assert.equal((await run(submit)).status,'not_sent')
    maximum=2
    submit.revision=(await run({object,action:"catalog"}))[0].revision
    for(const patch of [{file_version:intentId},{human:false},{version:intentId}]) {
      const saved=row.guide
      row.guide={...saved,...patch}
      assert.equal((await run(submit)).status,'not_sent')
      row.guide=saved
    }
  }
  if (!edit) assert.equal((await run({...submit,edit:true})).status,'not_sent')
  assert.equal((await run(submit)).status,'running')
  assert.equal(sent.length,1)
  assert.equal(sent[0][0],edit?'image.edit':'image.create')
  const body=sent[0][1]
  assert.equal(body.source_artifact_id,edit?'vfa1_'+intentId:undefined)
  assert.deepEqual(body.reference_artifact_ids,guide?[...(edit?[]:['vfa1_'+intentId]),'vfa1_'+version]:edit?undefined:['vfa1_'+intentId])
  assert.equal((await run({object,action:'status',intentId})).status,'running')
  assert.equal(sent.length,1)
  assert.ok(!calls.includes('video.create'))
  opened.can_write=false
  await assert.rejects(run({object,action:'catalog'}))
})

test('a selected frame requires live inpaint support, pinned mask, original and independent guide',async()=>{
  const {host,run,manifest,calls}=setup('image')
  const object='frame/E2/S1/SH003',model='midjourney-v8.2'
  const guide='01912345-1234-7123-8100-000000000005',mask='01912345-1234-7123-8100-000000000006'
  const pin=(value:string)=>({value,human:true,version:revisionId,file_version:value})
  manifest.category='ai_short_drama'
  manifest.domain_documents.push({document_type:'project-content',file_id:projectId})
  manifest.files=[
    {file_id:projectId,path:'doc.json',content_ref:{version_id:revisionId}},
    {file_id:intentId,path:'frame.png',content_ref:{version_id:intentId}},
    {file_id:guide,path:'guide.png',content_ref:{version_id:guide}},
    {file_id:mask,path:'workbench/mask/'+mask+'.png',role:'mask',content_ref:{version_id:mask}},
  ]
  const fields=manifest.extensions['studio.workbench'][object]={
    prompt:pin('只改选区'),source:pin(revisionId),reference:pin(intentId),guide:pin(guide),mask:pin(mask),
    region:pin(JSON.stringify({width:40,height:30,x:11,y:3,w:7,h:15})),
  }
  let selection='enabled',schema=true,engine='midjourney'
  const list=host.list,call=host.call,str={type:'string'},submitted=[]
  host.list=async()=>[
    ...(await list()).map(t=>{if(t.name==='image.create')t.inputSchema.properties.speed=str;return t}),
    {name:'image.inpaint',inputSchema:{properties:{project_id:str,idempotency_key:str,prompt:str,
      wait_seconds:{type:'number'},engine:{...str,enum:[engine]},model:str,source_artifact_id:str,reference_artifact_ids:{type:'array'},...(schema?{mask_artifact_id:str}:{})}}}
  ]
  host.call=async(...args)=>{
    if(args[0]==='image.capabilities')return {engines:[{
      engine:'midjourney',enabled:true,configured:true,project_write_authorization_required:true,adapter_version:'test',
      model_catalog:[{model_id:model,modes:['generate'],operations:['image.generate','image.inpaint'],
        reference_selection:selection,execution_state:'enabled',readiness:'ready',native_candidates:4,
        speeds:['relax'],aspect_ratios:['16:9']}],
    }]}
    if(args[0]==='image.inpaint')submitted.push(args[1])
    return call(...args)
  }
  const catalog=async()=>(await run({object,action:'catalog'}))[0]
  const option=await catalog()
  assert.ok(option.inpaint)
  const submit={object,action:'submit',intentId,prompt:'只改选区',inpaint:true,path:'midjourney',model,revision:option.revision}
  for(const change of [{inpaint:undefined},{edit:true},{mask_artifact_id:'vfa1_'+mask},{aspectRatio:'16:9'}])
    assert.equal((await run({...submit,...change})).status,'not_sent')
  for(const key of ['region','mask','guide','reference']){
    const before=fields[key]
    fields[key]={...before,version:intentId}
    assert.equal((await run(submit)).status,'not_sent')
    fields[key]=before
  }
  selection='validation_only'
  assert.ok(!(await catalog()).inpaint)
  assert.equal((await run(submit)).status,'not_sent')
  selection='enabled'
  schema=false
  assert.equal((await run(submit)).status,'not_sent')
  schema=true
  engine='other'
  assert.equal((await run(submit)).status,'not_sent')
  engine='midjourney'
  assert.equal((await run(submit)).status,'running')
  assert.equal(submitted.length,1)
  assert.deepEqual(submitted[0],{project_id:projectId,engine:'midjourney',model,prompt:'只改选区',wait_seconds:0,
    idempotency_key:submitted[0].idempotency_key,source_artifact_id:'vfa1_'+intentId,
    mask_artifact_id:'vfa1_'+mask,reference_artifact_ids:['vfa1_'+guide]})
  selection='disabled'
  assert.equal((await run({object,action:'status',intentId})).status,'running')
  assert.equal(submitted.length,1)
  assert.ok(!calls.includes('image.edit')&&!calls.includes('image.create'))
})


for (const object of ['look/E2/S1/SH003/coat','look/coat/night']) test('a first costume needs a saved human appearance '+object,async()=>{
  const {manifest,run,calls}=setup('image')
  manifest.category='ai_short_drama'
  manifest.domain_documents.push({document_type:'project-content',file_id:projectId})
  manifest.files=[{file_id:projectId,path:'doc.json',content_ref:{version_id:revisionId}}]
  const pin=(value:string)=>({value,human:true,version:revisionId})
  const row=manifest.extensions['studio.workbench'][object]={
    prompt:pin('船工的深蓝外套'),source:pin(revisionId),reference:pin(''),look_state:pin('night'),look_version:pin('')
  }
  const [m]=await run({object,action:'catalog'})
  const submit={object,action:'submit',intentId,prompt:row.prompt.value,path:m.path,model:m.model,revision:m.revision,aspectRatio:'1:1'}
  if(object==='look/coat/night'){
    row.look_state.value='child'
    assert.equal((await run(submit)).status,'not_sent')
    row.look_state.value='night'
  }
  for(const key of Object.keys(row)){
    row[key].version=projectId
    assert.equal((await run(submit)).status,'not_sent')
    row[key].version=revisionId
  }
  assert.equal((await run({...submit,edit:true})).status,'not_sent')
  assert.equal((await run(submit)).status,'running')
  assert.deepEqual(calls.filter(n=>['image.create','image.edit'].includes(n)),['image.create'])
})

for (const state of ['busy', 'completed', 'failed']) {
  test('project music recovers a lost ' + state + ' reply before the first project save', async () => {
    const { run, host, manifest, saved, opened } = setup('music')
    const submit = { action: 'submit', intentId, lyrics: 'song', style: 'test', seconds: 60, candidate: 1 }
    const read = { action: 'status', intentId }
    const original = host.call
    const requests = []
    let interrupted = false
    host.authorize = async () => {
      if (interrupted) throw Error('closed before delivery')
    }
    host.call = async (name, args, project) => {
      if (!['music.generate', 'music.status'].includes(name) || args.creation_spec)
        return original(name, args, project)
      assert.equal(project, projectId)
      requests.push([name, args.request_id])
      if (name === 'music.generate') {
        if (args.request_id !== intentId) return original(name, args, project)
        interrupted = true
      } else if (args.request_id !== intentId) {
        return original(name, args, project)
      } else if (state === 'busy') {
        throw Error('there is no task to query')
      }
      return { project_id: project, operation: 'music.generate', request_id: args.request_id, status: state,
        ...(state === 'completed' ? { task_id: 'task_123456789abc' } : {}) }
    }
    await assert.rejects(run(submit), /closed before delivery/)
    interrupted = false
    await assert.rejects(run({ ...read, object: 'draft/other' }))
    await assert.rejects(run({ ...read, intentId: revisionId }))
    opened.can_write = false
    await assert.rejects(run(read))
    opened.can_write = true
    const response = await run(read)
    assert.equal(response.status, state)
    assert.equal(response.taskId, state === 'completed' ? 'task_123456789abc' : undefined)
    assert.deepEqual(requests, [['music.generate', intentId], ...(state === 'busy' ? [] : [['music.status', intentId]])])
    assert.ok([...saved.values()].every(v => !v.includes('song') && !v.includes('test')))
    manifest.extensions['studio.workbench'].main.generation = { value: JSON.stringify({ ...response, intentId }) }
    saved.clear()
    assert.equal((await run(read)).status, state)
    assert.equal((await run({ ...submit, intentId: revisionId })).status, 'running')
    await assert.rejects(run(read))
    assert.equal((await run({ ...read, intentId: revisionId })).status, 'running')
    assert.deepEqual(requests.filter(([name]) => name === 'music.generate').map(([, request]) => request), [intentId, revisionId])
  })
}

test('an unknown song reply and a missing status never release a pending request', async () => {
  const { run, host, saved } = setup('music')
  const submit = { action: 'submit', intentId, lyrics: 'song', style: 'test', seconds: 60, candidate: 1 }
  const original = host.call
  let writes = 0
  host.call = async (name, args, project) => {
    if (name === 'music.generate') {
      writes++
      throw Error('timeout')
    }
    if (name === 'music.status' && !args.creation_spec)
      return { project_id: project, request_id: args.request_id, status: 'not_found' }
    return original(name, args, project)
  }
  await assert.rejects(run(submit), /timeout/)
  await assert.rejects(run({ action: 'status', intentId }), /SONG_UNCONFIRMED/)
  await assert.rejects(run({ ...submit, intentId: revisionId }), /SONG_PENDING/)
  assert.deepEqual([...saved.values()], [intentId])
  assert.equal(writes, 1)
})

for (const response of ['structured', 'transport', 'timeout', 'with task']) {
  test('project image channel rejection and recovery: ' + response, async () => {
    const { host, run, manifest, calls, saved } = setup('image')
    const [m] = await run({ action: 'catalog' })
    const submit = { action: 'submit', intentId, prompt: 'test', model: m.model, path: m.path,
      revision: m.revision, aspectRatio: '1:1' }
    const original = host.call
    let attempts = 0
    host.call = async (name, args, project) => {
      if (name !== 'image.create' || ++attempts > 1) return original(name, args, project)
      if (response === 'transport') throw new ChannelNotAdmitted('CHANNEL_UNAVAILABLE')
      if (response === 'timeout') throw Error('CHANNEL_UNAVAILABLE')
      return { isError: true, status: 'failed', error_code: 'APP_STOPPED', code: 'channel_unavailable',
        ...(response === 'with task' ? { task_id: 'imgtask-0123456789abcdef' } : {}) }
    }
    const query = { action: 'status', intentId }
    if (response === 'timeout' || response === 'with task') {
      await assert.rejects(run(submit), /CREATION_RECEIPT_UNKNOWN/)
      await assert.rejects(run(submit), /INTENT_ALREADY_SUBMITTED/)
      assert.equal((await run(query)).status, 'running')
    } else {
      const expected = { intentId, status: 'not_sent' }
      assert.deepEqual(await run(submit), expected)
      assert.deepEqual(await run(query), expected)
      assert.ok(!calls.includes('image.status'))
      await assert.rejects(run({ ...query, object: 'draft/other' }))
      await assert.rejects(run({ ...query, intentId: revisionId }))
      // A task explicitly recorded on another device takes precedence.
      manifest.extensions['studio.workbench'].main.generation = {
        value: JSON.stringify({ intentId, taskId: 'imgtask-0123456789abcdef' }),
      }
      assert.equal((await run(query)).status, 'running')
      saved.clear()
      assert.equal((await run(query)).status, 'running')
    }
    assert.equal(attempts, 1)
  })
}

for (const medium of ['image', 'video']) {
  test('cross-device ' + medium + ' status without project needs the exact task in project history', async () => {
    const { run, host, manifest } = setup(medium)
    const taskId = medium === 'image' ? 'imgtask-0123456789abcdef' : 'video_task_' + 'b'.repeat(32)
    manifest.extensions['studio.workbench'].main.generation = { value: JSON.stringify({ intentId, taskId }) }
    const original = host.call
    const state = { task_id: taskId, status: medium === 'image' ? 'completed' : 'succeeded' }
    let rows = Array.from({ length: 50 }, (_, i) => ({ project_id: projectId, task_id: 'other' + i }))
    rows.push({ project_id: projectId, task_id: taskId })
    const pages = []
    host.call = async (name, args, scope) => {
      if (name === 'project.open') return original(name, args, scope)
      assert.equal(scope, projectId)
      if (name === medium + '.status') {
        assert.deepEqual(args, { task_id: taskId })
        return state
      }
      assert.equal(name, medium + '.list')
      assert.equal(args.project_id, projectId)
      pages.push(args.offset)
      return { tasks: rows.slice(args.offset, args.offset + args.limit), total: rows.length }
    }
    const status = () => run({ action: 'status', intentId })
    assert.deepEqual(await status(), { taskId, status: state.status, cancelPending: false })
    assert.deepEqual(pages, [0, 50])
    rows = [{ project_id: revisionId, task_id: taskId }]
    await assert.rejects(status())
    rows = [{ project_id: projectId, task_id: 'different' }]
    await assert.rejects(status())
    rows = [{ project_id: projectId, task_id: taskId }]
    pages.length = 0
    state.task_id = 'other'
    await assert.rejects(status())
    state.task_id = taskId
    state.project_id = revisionId
    await assert.rejects(status())
    assert.deepEqual(pages, [])
  })
}

test('approved shooting verifies the latest shot, confirms submit pricing and recovers a lost reply on the same attempt',async()=>{
  const {run,host,opened}=setup('video')
  const object='shot/S03', digest='a'.repeat(64), preflight='sha256:'+'b'.repeat(64)
  let accepted=false, submits=0, cancel=true, change=false
  const frame='vfa1_'+revisionId
  opened.manifest.files=[{file_id:projectId,path:'Production/S03/'+intentId+'/start.png',content_ref:{version_id:revisionId}}]
  const production={draft_id:intentId,shot:{shot_id:'S03',schema_version:'vf.shot.nature/1',frame:{artifact_id:frame}},attempt:intentId,approval:'已核对',
    phase:'approved',input_digest:digest,request:{project_id:projectId,prompt:'保持机位',duration_seconds:6,references:{images:[{artifact_id:frame,purpose:'first frame'}]},
      route:'h3-singularity',model:'minimax-h3-ref2va',image_guidance:'first_frame'}}
  opened.production_phase='approved'
  host.confirmShot=msg=>{
    assert.match(msg,/保持机位/)
    if(change)production.input_digest='c'.repeat(64)
    return !cancel
  }
  host.call=async(name,args)=>{
    if(name==='project.open')return opened
    if(name==='project.production_read')return {project_id:projectId,revision:revisionId,production}
    if(name==='video.budget'){
      assert.equal(args.arguments.action,'submit')
      return {tool:args.tool,basis:{count:1,action:'submit',route:'h3-singularity'},status:'free',
        items:[],points:null,reason:null,estimated_at:'2027-01-01T00:00:00Z'}
    }
    assert.equal(name,'video.production_shoot')
    assert.equal(args.input_digest,digest)
    assert.equal(args.attempt,intentId)
    if(args.action==='preflight')return {attempt:intentId,status:'validated',approved_digest:digest,input_digest:preflight,prompt:'保持机位',reference_mapping:[{tag:'<Picture 1>',artifact_id:frame}]}
    if(args.action==='status')return {attempt:intentId,status:accepted?'accepted':'approved'}
    assert.equal(args.preflight_digest,preflight)
    submits++;accepted=true;throw Error('lost')
  }
  assert.deepEqual(await run({action:'shoot_info',object}),{model:'minimax-h3-ref2va',seconds:6,prompt:'保持机位',pending:false,status:'approved',frameFile:projectId,frameVersion:revisionId})
  assert.deepEqual(await run({action:'shoot_info',object:'shot/S04'}),{status:'other_shot'})
  accepted=true
  assert.equal((await run({action:'shoot_info',object})).pending,true)
  accepted=false
  opened.manifest.files[0].content_ref.version_id=intentId
  await assert.rejects(run({action:'shoot',object}))
  opened.manifest.files[0].content_ref.version_id=revisionId
  await assert.rejects(run({action:'shoot_approve',object}))
  await assert.rejects(run({action:'shoot',object:'shot/S04'}))
  await assert.rejects(run({action:'shoot',object,prompt:'替换已审稿'}))
  assert.equal((await run({action:'shoot',object})).status,'cancelled')
  cancel=false;change=true
  await assert.rejects(run({action:'shoot',object}))
  assert.equal(submits,0)
  change=false;production.input_digest=digest
  await assert.rejects(run({action:'shoot',object}),/lost/)
  assert.equal((await run({action:'shoot_info',object})).pending,true)
  assert.equal((await run({action:'shoot',object})).status,'accepted')
  assert.equal(submits,1)
})

for (const category of ['ai_short_drama','creative_video','video']) test(category+' first storyboard generation requires a single saved empty base and matching document',async()=>{
  const {run,host,manifest}=setup('image')
  const object=category==='ai_short_drama'?'frame/E1/S1/SH01':'frame/SH01'
  manifest.category=category
  manifest.domain_documents=[{document_type:'project-content',file_id:projectId}]
  manifest.files=[{file_id:projectId,path:'content.json',content_ref:{version_id:revisionId}}]
  const human=value=>({human:true,value,version:revisionId})
  const row=manifest.extensions['studio.workbench'][object]={source:human(revisionId),prompt:human('风灯'),reference:human('')}
  const other=category==='ai_short_drama'?'frame/SH01':'frame/E1/S1/SH01'
  await assert.rejects(run({action:'catalog',object:other}))
  const [model]=await run({action:'catalog',object})
  const req={action:'submit',object,intentId,prompt:'风灯',path:model.path,model:model.model,revision:model.revision,aspectRatio:model.aspectRatios[0]}
  row.reference.version=intentId
  assert.equal((await run(req)).status,'not_sent')
  row.reference.version=revisionId
  assert.equal((await run({...req,edit:true})).status,'not_sent')
  const call=host.call
  let sent=false
  host.call=async(name,args,...rest)=>{
    if(name==='image.create'){sent=true;assert.equal(args.source_artifact_id,undefined)}
    return call(name,args,...rest)
  }
  await run(req)
  assert.ok(sent)
})


test('review only confirms the current preview and can replay a lost approval without starting a video',async()=>{
  const {run,host,opened}=setup('video')
  const object='shot/S03', digest='d'.repeat(64), frame='vfa1_'+revisionId
  opened.production_phase='preview'
  opened.manifest.files=[{file_id:projectId,path:'Production/S03/'+projectId+'/start.png',content_ref:{version_id:revisionId}}]
  const production={phase:'preview',draft_id:projectId,input_digest:digest,
    shot:{shot_id:'S03',schema_version:'vf.shot.nature/1',frame:{artifact_id:frame}},
    request:{project_id:projectId,prompt:'保留水纹',duration_seconds:6,route:'h3-singularity',model:'minimax-h3-ref2va',
      image_guidance:'first_frame',references:{images:[{artifact_id:frame,purpose:'first frame'}]}}}
  const approvals=[]
  let decision='cancel'
  host.confirmShot=msg=>{
    assert.match(msg,/保留水纹/)
    assert.match(msg,/不会开始拍摄/)
    if(decision==='changed') production.input_digest='b'.repeat(64)
    return decision!=='cancel'
  }
  host.call=async(name,args)=>{
    if(name==='project.open')return opened
    if(name==='project.production_read')return {project_id:projectId,revision:revisionId,production}
    assert.equal(name,'project.production_apply')
    assert.equal(args.action,'approve')
    assert.equal(args.expected_revision_id,revisionId)
    assert.equal(args.input_digest,digest)
    approvals.push(args.operation_id)
    if(approvals.length===1)throw Error('lost')
    return {project_id:projectId,revision:intentId,production:{...production,phase:'approved',attempt:args.operation_id}}
  }
  const review=()=>run({action:'shoot_approve',object})
  assert.equal((await run({action:'shoot_info',object})).status,'preview')
  await assert.rejects(run({action:'shoot',object}))
  await assert.rejects(run({action:'shoot_approve',object,input_digest:digest}))
  await assert.rejects(run({action:'shoot_approve',object:'shot/S04'}))
  assert.deepEqual(await review(),{status:'cancelled'})
  decision='changed'
  await assert.rejects(review())
  assert.equal(approvals.length,0)
  production.input_digest=digest
  decision='approve'
  await assert.rejects(review(),/lost/)
  host.uuid=()=>{throw Error('must reuse the approval')}
  assert.deepEqual(await review(),{status:'reviewed'})
  assert.deepEqual(approvals,[intentId,intentId])
})

for (const [category, object] of [['creative_video','shot/S2'], ['ai_short_drama','shot/E1/C1/S2'], ['video','board/S2']]) {
  test(category + ' binds personal video to one confirmed frame, rechecks at dispatch and resumes only the original', async () => {
    const { run, calls, opened, manifest, host } = setup('video')
    manifest.category = category
    manifest.domain_documents.push({document_type:'project-content',file_id:revisionId})
    const frame = object.replace(/^[^/]+\//, 'frame/')
    const board = manifest.extensions['studio.workbench']
    board[object] = {prompt:{human:true,value:'提灯走近'}}
    board[frame] = {adopted:{human:true,value:projectId,version:revisionId,file_version:intentId}}
    manifest.files = [{path:'frame.png',file_id:projectId,content_ref:{version_id:intentId}}]
    const call = host.call
    let changed = false
    host.call = async (tool, args, scope) => {
      if (tool === 'project.open' && args.shot_object) assert.equal(args.shot_object,object)
      if (tool === 'video.budget') {
        const {route,model,mode,duration_seconds,aspect_ratio,references} = args.arguments
        assert.equal(references.images[0].artifact_id,'vfa1_'+intentId)
        return {tool:args.tool,status:'free',items:[],reason:null,points:null,estimated_at:'2026-12-29T00:00:00Z',
          basis:{route,model,mode,duration_seconds,aspect_ratio,count:1,reference_count:1}}
      }
      const reply = await call(tool,args,scope)
      if (tool === 'video.capabilities') reply.routes[0].modes.push('image_to_video','reference_to_video')
      if (tool === 'video.preflight' && changed) delete opened.independent_shots
      if (tool === 'video.create' || tool === 'video.preflight') {
        assert.equal(args.mode,'image_to_video')
        assert.deepEqual(args.references.images,[{artifact_id:'vfa1_'+intentId,purpose:'first_frame'}])
      }
      return reply
    }
    const catalog = () => run({action:'catalog',object})
    opened.independent_shots = {'shot/other':intentId}
    assert.equal((await catalog()).status,'needs_review')
    opened.independent_shots = {[object]:intentId}
    const models = await catalog()
    assert.deepEqual(models.map(m=>m.mode),['image_to_video','reference_to_video'])
    const {model,path,revision} = models[0]
    const args = {object,action:'submit',intentId,prompt:'提灯走近',model,path,revision,aspectRatio:'16:9',durationSeconds:6}
    assert.equal((await run({...args,action:'quote'})).status,'quoted')
    opened.production_phase = 'approved'
    assert.equal((await run(args)).status,'not_sent')
    delete opened.production_phase
    board[frame].adopted.file_version=revisionId
    assert.equal((await run(args)).status,'not_sent')
    board[frame].adopted.file_version=intentId
    assert.equal((await run({...args,object:'draft/x'})).status,'not_sent')
    changed = true
    assert.equal((await run(args)).status,'not_sent')
    assert.ok(calls.includes('video.preflight'))
    assert.ok(!calls.includes('video.create'))
    changed = false
    opened.independent_shots = {[object]:intentId}
    const retry = {...args,intentId:revisionId}
    assert.equal((await run(retry)).status,'running')
    delete opened.independent_shots
    assert.equal((await run({object,action:'status',intentId:revisionId})).status,'running')
    assert.equal(calls.filter(v=>v==='video.create').length,1)
  })
}

test('one contiguous drama range quotes and preflights all fixed images, or never dispatches',async()=>{
  const {run,opened,manifest,host,calls}=setup('video')
  const object='range/E1/C1/A/B', prompt='连续拍摄，先接绳，再灭灯'
  manifest.category='ai_short_drama'
  manifest.domain_documents=[{document_type:'project-content',file_id:revisionId}]
  const board=manifest.extensions['studio.workbench']
  board[object]={order:{value:'["A","B"]',human:true},requirement:{value:'连续拍摄',human:true}}
  const keys=['A','B'],images=[intentId,revisionId]
  manifest.files=images.map((version_id,i)=>({file_id:version_id,path:'boards/'+i+'.png',content_ref:{version_id}}))
  keys.forEach((key,i)=>{board['frame/E1/C1/'+key]={adopted:{value:images[i],file_version:images[i],human:true}}})
  const action='catalog', catalog=()=>run({action,object})
  assert.equal((await catalog()).status,'needs_review')
  const spec={object,shot_keys:keys,images,seconds:8,prompt,versions:'a'.repeat(64)}
  opened.independent_range=spec
  const list=host.list,call=host.call
  host.list=async()=> (await list()).map(t=>{
    t.inputSchema.properties.references={type:'object'}
    return t
  })
  let limit=1,changed=false
  const verified=[]
  host.call=async(tool,args,scope)=>{
    if(tool==='project.open'&&args.shot_object)assert.equal(args.shot_object,object)
    if(tool==='video.budget'){
      const {route,model,mode,duration_seconds,aspect_ratio,references}=args.arguments
      verified.push(references.images)
      return {tool:args.tool,status:'free',items:[],reason:null,points:null,estimated_at:'2027-01-02T00:00:00Z',
        basis:{route,model,mode,duration_seconds,aspect_ratio,count:1,reference_count:2}}
    }
    const result=await call(tool,args,scope)
    if(tool==='video.capabilities'){
      result.routes[0].modes.push('image_to_video','reference_to_video')
      result.routes[0].reference_limits={images:3,total:limit}
    }
    if(tool==='video.preflight'||tool==='video.create'){
      assert.equal(args.prompt,prompt)
      assert.equal(args.duration_seconds,8)
      assert.equal(args.mode,'reference_to_video')
      verified.push(args.references.images)
      if(changed)delete opened.independent_range
    }
    return result
  }
  assert.deepEqual((await catalog()).models,[])
  limit=2
  spec.seconds=7
  assert.deepEqual((await catalog()).models,[])
  spec.seconds=8
  const result=await catalog()
  assert.equal(result.models.length,1)
  assert.equal(result.imageCount,2)
  const {model,path,revision}=result.models[0]
  const request={object,action:'submit',intentId,prompt,model,path,revision,aspectRatio:'16:9',durationSeconds:8}
  for(const bad of [{prompt:'只拍第一镜'},{durationSeconds:6},{references:[]}]){
    assert.equal((await run({...request,...bad})).status,'not_sent')
  }
  assert.equal((await run({...request,action:'quote'})).status,'quoted')
  changed=true
  assert.equal((await run(request)).status,'not_sent')
  assert.ok(!calls.includes('video.create'))
  changed=false
  opened.independent_range=spec
  assert.equal((await run({...request,intentId:revisionId})).status,'running')
  assert.equal(calls.filter(k=>k==='video.create').length,1)
  assert.equal(verified.length,4)
  for(const batch of verified)assert.deepEqual(batch,images.map(v=>({artifact_id:'vfa1_'+v,purpose:'画面参考'})))
  delete opened.independent_range
  assert.equal((await run({object,action:'status',intentId:revisionId})).status,'running')
})
