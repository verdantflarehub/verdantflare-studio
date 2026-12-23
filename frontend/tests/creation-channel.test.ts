import test from 'node:test'
import assert from 'node:assert/strict'
import { readCreationCatalog } from '../src/platform/creation-catalog.ts'
import { creationInput, verifiedChannel } from '../src/platform/creation-request.ts'

function tools(type: string) {
  const string = { type: 'string' }
  return ['capabilities','create','preflight','list','status','result','cancel','import_prepare','import_chunk',
    'import_status','import_commit'].map(op => type + '.' + op).concat('project.creation_space').map(name => ({
    name, inputSchema: { properties: { project_id: string, idempotency_key: string, speed: string,
      budget_unit: string, budget_limit: string, action: { ...string, enum: ['lookup','ensure'] } } }
  }))
}

test('organization engine needs no personal allowlist; reject stale revisions, account injection and disabled engines', async () => {
  const item = {engine: 'another', model: 'model', enabled: true, modes: ['generate'], aspect_ratios: ['1:1'],
    adapter_version: 'v2', project_write_authorization_required: true, readiness: 'not_checked'}
  const read = (extra = {}) => readCreationCatalog('image', async () => tools('image'),
    async () => ({engines: [{...item, ...extra}]}), true)
  const rows = await read()
  const local = {engine:'local', model:'private', enabled:true, modes:['generate'], aspect_ratios:['1:1'], readiness:'ready'}
  const ordered = await readCreationCatalog('image', async () => tools('image'),
    async () => ({engines:[item, local]}), true)
  assert.deepEqual(ordered.map(c => c.path), ['local','another'])
  const input = {revision: rows[0].revision, model: 'model', path: 'another', aspectRatio: '1:1', prompt: 'test'}
  assert.deepEqual(creationInput('image', input, rows).args,
    {engine: 'another', model: 'model', aspect_ratio: '1:1', prompt: 'test', wait_seconds: 0})
  assert.throws(() => creationInput('image', {...input, channel_account_id: 'other'}, rows), /FIELD/)
  for (const change of [{enabled:false},{can_submit:false},{execution_state:'catalog_only'}]) {
    const changed = await read(change)
    assert.throws(() => creationInput('image', input, changed), /OPTIONS_CHANGED/)
    assert.throws(() => creationInput('image', {...input, revision: changed[0].revision}, changed), /UNAVAILABLE/)
  }
})

test('remote preflight must admit this mode; no image or unsupported seconds on text-only video', async () => {
  const route = {route: 'flow', model: 'veo', enabled: true, configured: true, can_submit: true,
    readiness:'not_checked', modes:['text_to_video','reference_to_video'], aspect_ratios:['16:9'],
    reference_limits:{images:3}, duration_seconds:{minimum:4, maximum:8, enum:[4,6,8]}}
  const rows = await readCreationCatalog('video', async () => tools('video'), async () => ({routes:[route]}), true)
  assert.equal(rows.length, 2)
  const input = {revision:rows[0].revision, path:'flow', model:'veo', prompt:'test', aspectRatio:'16:9', durationSeconds:6}
  const {args} = creationInput('video',input,rows)
  assert.equal(args.mode,'text_to_video')
  assert.throws(() => creationInput('video',{...input, reference:{source:'upload'}},rows), /REFERENCE/)
  assert.throws(() => creationInput('video',{...input, durationSeconds:5},rows), /DURATION/)
  assert.throws(() => creationInput('video',{...input, revision:rows[1].revision},rows))
  const reply = {status:'validated', can_submit:true, input_digest:'sha256:'+'d'.repeat(64), resolved_output:args}
  verifiedChannel(reply,args)
  assert.throws(() => verifiedChannel({...reply,can_submit:false},args), /DENIED/)
  assert.throws(() => verifiedChannel({...reply,resolved_output:{...args,mode:'image_to_video'}},args), /MISMATCH/)
})
