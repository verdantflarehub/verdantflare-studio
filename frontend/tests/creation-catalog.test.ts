import test from 'node:test'
import assert from 'node:assert/strict'
import { readCreationCatalog } from '../src/platform/creation-catalog.ts'

const tool = (name: string, properties = {}) => ({ name, inputSchema: { type: 'object', properties } })
const grok = {
  engine: 'grok', provider: 'xai', model: 'grok-imagine-image-2.0', modes: ['generate', 'edit'],
  enabled: true, configured: true, readiness: 'not_checked', project_write_authorization_required: true,
  max_reference_images: 1, aspect_ratios: ['16:9', '9:16', '1:1'], resolutions: ['1k', '2k']
}
const h3 = {
  model: 'minimax-h3-ref2va', route: 'h3-fasth3', modes: ['reference_to_video'], configured: true,
  readiness: 'scaled_to_zero', operator_managed: true, wake_on_task: true,
  aspect_ratios: ['16:9', 'adaptive'], quality_profiles: ['fasth3-nvfp4'],
  duration_seconds: { minimum: 4, maximum: 15 }
}

test('image options stay with their model and action; a generic schema never supplies a missing size', async () => {
  const calls: string[] = []
  const rows = await readCreationCatalog('image', async () => [
    tool('image.capabilities'), tool('image.create', { resolution: { enum: ['1k', '2k', '4k'] } })
  ], async (name, args) => {
    calls.push(name)
    assert.deepEqual(args, {})
    return { engines: [
      grok, { engine: 'codex', supported_models: ['a', 'b'], resolutions: ['4k'] },
      { engine: 'edit-only', model: 'edit', modes: ['edit'] },
      { engine: 'second', model_catalog: [{ model_id: 'a', display_name: 'Another A', resolutions: ['2k'] }] }
    ] }
  })
  assert.deepEqual(calls, ['image.capabilities'])
  assert.deepEqual(rows.map(r => [r.path, r.model, r.resolutions]), [
    ['grok', grok.model, ['1k', '2k']], ['codex', 'a', []], ['codex', 'b', []], ['second', 'a', ['2k']]
  ])
  assert.equal(rows[0].provider, 'xai')
  assert.equal(rows[0].referenceCount, 0)
  assert.ok(rows[0].personalBlockers.includes('需要项目写入权限'))
  assert.ok(rows[0].personalBlockers.includes('缺少工具：image.list'))
  assert.equal(rows[3].label, 'Another A')
})

test('H3 shows route limits, not a synthetic resolution or an alias for video.generate', async () => {
  const [video] = await readCreationCatalog('video', async () => [
    tool('video.capabilities'), tool('video.create'), tool('video.preflight', {
      resolution: { enum: ['1080p'] }, duration_seconds: { minimum: 1, maximum: 45 }
    })
  ], async name => {
    assert.equal(name, 'video.capabilities')
    return { routes: [h3, { ...h3, modes: ['lip_sync'] }] }
  })
  assert.equal(video.path, h3.route)
  assert.deepEqual(video.seconds, h3.duration_seconds)
  assert.deepEqual(video.resolutions, [])
  assert.deepEqual(video.qualityProfiles, ['fasth3-nvfp4'])
  assert.equal(video.readiness, 'scaled_to_zero')
  assert.equal(video.referenceCount, 1)
  assert.ok(video.personalBlockers.includes('缺少工具：video.generate'))
})

test('missing, duplicate and failed discovery are not empty catalogs', async () => {
  const cap = tool('image.capabilities')
  for (const list of [[], [cap, cap]]) {
    await assert.rejects(readCreationCatalog('image', async () => list, async () => assert.fail()), /未找到|重复/)
  }
  for (const reply of [{ isError: true, engines: [] }, { engines: {} }, null]) {
    await assert.rejects(readCreationCatalog('image', async () => [cap], async () => reply), /无法读取/)
  }
})

test('personal discovery needs the exact mode, current scope schema and key recovery', async () => {
  const properties = {
    scope: { type: 'string', enum: ['personal'] }, idempotency_key: { type: 'string' },
    resolution: { type: 'string', enum: ['2k', '4k'] }
  }
  const tools = ['create', 'status', 'list', 'cancel', 'result', 'capabilities'].map(op => tool('image.' + op, properties))
  const mode = { supported_scopes: ['personal'], min_reference_images: 0, max_reference_images: 0 }
  const route = { ...grok, project_write_authorization_required: false, readiness: 'ready' }
  const read = async (action: string) => {
    const [candidate] = await readCreationCatalog('image', async () => tools,
      async () => ({ engines: [{ ...route, mode_constraints: { [action]: mode } }] }))
    return candidate
  }
  assert.ok((await read('edit')).personalBlockers.length)
  const candidate = await read('generate')
  assert.deepEqual(candidate.personalBlockers, [])
  assert.deepEqual(candidate.resolutions, ['2k'])
  tools[1] = tool('image.status', { scope: properties.scope })
  assert.deepEqual((await read('generate')).personalBlockers, ['无法按业务键恢复：image.status'])
  tools[1] = tool('image.status', { ...properties, scope: { type: 'string' } })
  assert.deepEqual((await read('generate')).personalBlockers, ['未支持个人范围：image.status'])
})
