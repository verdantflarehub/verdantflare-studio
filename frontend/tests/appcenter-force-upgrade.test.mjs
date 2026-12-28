import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import { createRenderer, h, markRaw, nextTick, ref } from 'vue'
import { parse, compileScript } from 'vue/compiler-sfc'
import ts from 'typescript'
import { operationFailure, forceReasonText, upgradeBlocked } from '../src/app-center/force-upgrade.ts'
import { managementActions } from '../src/app-center/card-actions.ts'
import { reasonLabel } from '../src/app-center/labels.ts'

// Exercise the actual SFC with Vue's renderer, without a browser or service.
async function component(name) {
  const file = new URL(`../src/app-center/${name}.vue`, import.meta.url)
  const { descriptor } = parse(await readFile(file, 'utf8'), { filename: file.pathname })
  let source = compileScript(descriptor, { id: name, inlineTemplate: true }).content
  source = source.replace("import AppUpdateLog from './AppUpdateLog.vue'", "const AppUpdateLog = () => null")
  source = source.replace(/import AppIcon from '\.\/AppIcon.vue'/, 'const AppIcon = () => null')
  source = source.replace(/from (['"])([^'"]+)\1/g, (match, _quote, path) => {
    if (path === 'vue') return `from '${import.meta.resolve('vue')}'`
    if (path.startsWith('./')) return `from '${new URL(`${path.replace(/\.ts$/, '')}.ts`, file).href}'`
    return match
  })
  const compiled = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  return (await import(`data:text/javascript;base64,${Buffer.from(compiled).toString('base64')}`)).default
}

class Element {
  constructor(tag) { this.tag = tag; this.children = []; this.props = {}; this.parent = null; this.open = false; markRaw(this) }
  contains(node) { return node === this || this.children.some(child => child.contains(node)) }
  querySelectorAll() { return this.children.flatMap(child => [...(child.props.role === 'menuitem' ? [child] : []), ...child.querySelectorAll()]) }
  focus() { document.activeElement = this }
  showModal() { this.open = true }
  close() { this.open = false }
  get textContent() { return this.text ?? this.children.map(child => child.textContent).join('') }
}
const body = new Element('body')
const renderer = createRenderer({
  createElement: tag => new Element(tag), createText: text => Object.assign(new Element('#text'), { text }),
  createComment: text => Object.assign(new Element('#comment'), { text }),
  insert(node, parent, anchor = null) {
    if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1)
    const index = anchor ? parent.children.indexOf(anchor) : -1
    if (index < 0) parent.children.push(node); else parent.children.splice(index, 0, node)
    node.parent = parent
  },
  remove(node) { node.parent?.children.splice(node.parent.children.indexOf(node), 1); node.parent = null },
  setText(node, text) { node.text = text }, setElementText(node, text) { node.text = text; node.children = [] },
  parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
  querySelector: () => body,
  patchProp(node, key, _old, value) { node.props[key] = value },
})
const find = (root, predicate) => predicate(root) ? root : root.children.map(child => find(child, predicate)).find(Boolean)
const digest = `sha256:${'a'.repeat(64)}`
const action = (kind, placement = 'menu', enabled = true, options = undefined) => ({
  kind, placement, variant: 'default', enabled, reasonCode: enabled ? null : 'PERMISSION_DENIED', ...(options ? { options } : {}),
})
const blocked = { forceBasisOperationId: '00000000-0000-7000-8000-0000000000f1', failedAt: '2026-12-05T14:10:00Z', appVersion: '0.5.22', inFlight: 1 }
const lastBusyOp = {
  operationId: blocked.forceBasisOperationId,
  action: 'upgrade',
  result: 'failed',
  reasonCode: 'INSTALLATION_BUSY',
  message: '1 in-flight calls',
  finishedAt: blocked.failedAt,
}
const error = (code, message) => ({ code, message, request_id: 'trace' })

test('operation failures derive force-upgrade reasons from the CONFLICT message prefix', () => {
  const cases = [
    ['FORCE_IN_PROCESS: 1 in-process calls; upgrade was not executed', '仍有 1 笔进程内工作（正在提交或写入结果），请等待完成后重试升级。'],
    ['FORCE_UNVERIFIABLE: 2 unverifiable records; stage=unknown_stage', '存在 2 笔无法判明状态的记录（阶段 unknown_stage），本次更新未执行。'],
    ['FORCE_UNSUPPORTED: force mode applies only to managed app upgrades', '安装正在恢复或接管，更新未执行。'],
    ['FORCE_BASIS_STALE: basis is not the latest operation', '应用状态已变化，请刷新后重试。'],
    ['INSTALLATION_BUSY: 3 in-flight calls', '升级被在途任务阻止（3 笔）。可重新检查任务后更新。'],
  ]
  for (const [message, text] of cases) {
    const failure = operationFailure(error('CONFLICT', message), reasonLabel)
    assert.equal(failure.reason, message.split(':')[0]); assert.equal(failure.text, text)
  }
  assert.equal(operationFailure(error('CONFLICT', 'FORCE_IN_PROCESS'), reasonLabel).text, '仍有进程内工作（正在提交或写入结果），请等待完成后重试升级。')
  assert.deepEqual(operationFailure(error('CONFLICT', 'other conflict FORCE_IN_PROCESS'), reasonLabel), { code: 'CONFLICT', reason: null, text: reasonLabel('CONFLICT') })
  assert.deepEqual(operationFailure(error('SERVICE_UNAVAILABLE', 'FORCE_IN_PROCESS: 1'), reasonLabel), { code: 'SERVICE_UNAVAILABLE', reason: null, text: reasonLabel('SERVICE_UNAVAILABLE') })
  assert.equal(operationFailure(null, reasonLabel), null)
  assert.equal(reasonLabel('FORCE_BASIS_STALE'), forceReasonText('FORCE_BASIS_STALE'))
})

test('legacy force hints cannot add a second update action', () => {
  const card = {state:'running', lastOperation:lastBusyOp, actions:[action('upgrade','menu',true,{forceConfirmation:true})]}
  assert.deepEqual(managementActions(card,false).map(a=>[a.kind,a.label]), [['upgrade','更新']])
  assert.equal(managementActions(card,true)[0].enabled,false)
  card.actions[0].placement = 'inline'
  assert.deepEqual(managementActions(card,false),[])
})

test('a running app can have a rejected upgrade without treating other conflicts as busy', () => {
  const lastOperation = { ...lastBusyOp, reasonCode: 'CONFLICT', message: null }
  const card = { state: 'running', candidateVersion: '0.1.24', installedVersion: '0.1.22', lastOperation }
  for (const message of [null, 'INSTALLATION_BUSY_OTHER', 'FORCE_UNVERIFIABLE: 6 records', 'other INSTALLATION_BUSY']) {
    lastOperation.message = message
    assert.equal(upgradeBlocked(card, false), null)
  }
  lastOperation.message = 'INSTALLATION_BUSY: application has in-flight calls (6 in-flight calls); upgrade was not executed'
  assert.equal(upgradeBlocked(card, false).inFlight, 6)
  assert.equal(upgradeBlocked(card, true), null)
  lastOperation.result = 'succeeded'
  assert.equal(upgradeBlocked(card, false), null)
})

test('card keeps running status after failed upgrade and dispatches one update action from its menu', async () => {
  const originalDocument = globalThis.document
  globalThis.document = { activeElement: null, addEventListener() {}, removeEventListener() {} }
  const AppCard = await component('AppCard')
  const card = {
    cardKey: 'hf', appId: 'hf', revision: digest,
    display: { name: 'Higgsfield', publisherId: null, iconRef: null, description: '', groupId: 'video', resourceTags: [] },
    installedVersion: '0.5.21', candidateVersion: '0.5.22', updateAvailable: true,
    state: 'running', stateReason: null, stateMessage: null, desiredState: 'running', progress: null,
    lastOperation: { ...lastBusyOp, reasonCode: 'CONFLICT', message: 'INSTALLATION_BUSY: application has in-flight calls (6 in-flight calls); upgrade was not executed' }, openBinding: null,
    actions: [action('open', 'primary'), action('upgrade', 'menu', true, { forceConfirmation: true }), action('remove', 'menu')],
  }
  const root = new Element('root'), emitted = []
  const app = renderer.createApp({ setup: () => () => h(AppCard, { card, stale: false, menuOpen: true, onMenu() {}, onAction: (_card, kind) => emitted.push(kind) }) })
  try {
    app.mount(root)
    assert.equal(find(root, node => node.props.class === 'status running').textContent, '运行中')
    assert.doesNotMatch(root.textContent, /强制升级/)
    const update = find(root, node => node.props.role === 'menuitem' && node.textContent.startsWith('更新'))
    update.props.onClick()
    assert.deepEqual(emitted, ['upgrade'])
  } finally { app.unmount(); globalThis.document = originalDocument }
})

test('checking disables update but permits cancellation', async () => {
  const Dialog = await component('AppCommandConfirm')
  const checking = ref(true), events = []
  const app = renderer.createApp({setup:()=>()=>h(Dialog,{title:'更新',name:'Image',version:'1 → 2',installationId:null,impact:'检查任务',busy:false,checking:checking.value,onCancel:()=>events.push('cancel'),onConfirm:()=>events.push('confirm')})})
  try {
    app.mount(new Element('root'))
    const submit = find(body,n=>n.tag==='button' && n.textContent==='确认更新')
    assert.equal(submit.props.disabled,true)
    find(body,n=>n.tag==='button' && n.textContent==='取消').props.onClick()
    checking.value=false
    await nextTick()
    assert.equal(submit.props.disabled,false)
    submit.props.onClick()
    assert.deepEqual(events,['cancel','confirm'])
  } finally {app.unmount()}
})
