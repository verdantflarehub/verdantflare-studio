import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import { createRenderer, h, markRaw, nextTick, ref } from 'vue'
import { parse, compileScript } from 'vue/compiler-sfc'
import ts from 'typescript'
import { operationFailure, forceReasonText, forceUpgradeTarget, upgradeBlocked } from '../src/app-center/force-upgrade.ts'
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
    ['FORCE_UNVERIFIABLE: 2 unverifiable records; stage=unknown_stage', '存在 2 笔无法判明状态的记录（阶段 unknown_stage），不可强制升级。'],
    ['FORCE_UNSUPPORTED: force mode applies only to managed app upgrades', '强制升级不适用于恢复或接管中的安装，升级未执行。'],
    ['FORCE_BASIS_STALE: basis is not the latest operation', '应用状态已变化或已有另一次强制升级，请刷新后重试。'],
    ['INSTALLATION_BUSY: 3 in-flight calls', '升级被在途任务阻止（3 笔）。可等待任务完成后重试升级；管理员也可强制升级，正在执行的任务可能中断。'],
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

test('blocked upgrade offers retry and, with forceConfirmation option, the forced upgrade', () => {
  const card = {
    cardKey: 'hf', appId: 'hf', revision: digest,
    state: 'abnormal', stateReason: 'UPGRADE_FAILED', stateMessage: '更新失败',
    installedVersion: '0.5.21', candidateVersion: '0.5.22', updateAvailable: true,
    lastOperation: lastBusyOp,
    actions: [action('upgrade', 'menu', true, { forceConfirmation: false }), action('stop', 'menu'), action('remove', 'menu')],
  }
  assert.deepEqual(managementActions(card, false).map(item => item.label), ['重试升级', '停止', '移除'])
  card.actions[0] = action('upgrade', 'menu', true, { forceConfirmation: true })
  assert.deepEqual(managementActions(card, false).map(item => [item.kind, item.label]), [
    ['upgrade', '重试升级'], ['force_upgrade', '强制升级…'], ['stop', '停止'], ['remove', '移除'],
  ])
  assert.deepEqual(upgradeBlocked(card, false), blocked)
  assert.equal(upgradeBlocked(card, true), null)
  assert.equal(upgradeBlocked({ ...card, state: 'processing' }, false), null)
})

test('force upgrade is offered on any installed app with a newer release, without an earlier failure', () => {
  const card = {
    cardKey: 'image', appId: 'image-mcp', revision: digest,
    state: 'running', stateReason: null, stateMessage: null,
    installedVersion: '0.2.113', candidateVersion: '0.2.116', updateAvailable: true, lastOperation: null,
    actions: [action('open', 'primary'), action('upgrade', 'inline', true, { forceConfirmation: true }), action('restart', 'menu'), action('remove', 'menu')],
  }
  assert.equal(upgradeBlocked(card, false), null, 'a force-capable card is not shown as blocked')
  assert.deepEqual(forceUpgradeTarget(card, false), { currentVersion: '0.2.113', targetVersion: '0.2.116' })
  assert.deepEqual(managementActions(card, false).map(item => [item.kind, item.label, item.enabled]), [
    ['force_upgrade', '强制升级…', true], ['restart', '重启', true], ['remove', '移除', true],
  ])
  assert.equal(forceUpgradeTarget(card, true), null)
  assert.equal(forceUpgradeTarget({ ...card, state: 'processing' }, false), null)
  assert.equal(forceUpgradeTarget({ ...card, candidateVersion: null }, false), null)
  assert.equal(forceUpgradeTarget({ ...card, actions: [action('upgrade', 'inline', true, { forceConfirmation: false })] }, false), null)
  const member = { ...card, actions: [action('upgrade', 'inline', false, { forceConfirmation: true })] }
  assert.deepEqual(managementActions(member, false).map(item => [item.kind, item.enabled]), [['force_upgrade', false]])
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

test('card keeps running status after failed upgrade and dispatches the force action from its menu', async () => {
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
    const force = find(root, node => node.props.role === 'menuitem' && node.textContent.startsWith('强制升级'))
    assert.match(String(force.props.class), /danger/)
    force.props.onClick()
    assert.deepEqual(emitted, ['force_upgrade'])
  } finally { app.unmount(); globalThis.document = originalDocument }
})

test('force dialog submits only after the mandatory acknowledgement', async () => {
  const Dialog = await component('AppForceUpgradeConfirm')
  const busy = ref(false), events = []
  const root = new Element('root')
  const app = renderer.createApp({ setup: () => () => h(Dialog, { name: 'Image MCP', currentVersion: '0.2.113', targetVersion: '0.2.116', busy: busy.value,
    onConfirm: () => events.push('confirm'), onCancel: () => events.push('cancel') }) })
  try {
    app.mount(root)
    const dialog = find(body, node => node.tag === 'dialog')
    assert.equal(dialog.open, true)
    assert.match(dialog.textContent, /强制升级「Image MCP」？/)
    assert.match(dialog.textContent, /从 v0\.2\.113 升级到 v0\.2\.116。/)
    assert.match(dialog.textContent, /正在处理的任务可能中断/)
    assert.match(dialog.textContent, /保留应用数据卷和已入库任务记录/)
    assert.match(dialog.textContent, /我确认升级期间服务可能暂时中断/)
    assert.equal(find(dialog, node => node.tag === 'ol').children.length, 2)
    const submit = () => find(dialog, node => node.tag === 'button' && node.textContent === '强制升级')
    const checkbox = find(dialog, node => node.tag === 'input' && node.props.type === 'checkbox')
    assert.equal(submit().props.disabled, true)
    submit().props.onClick()
    assert.deepEqual(events, [], 'unacknowledged force never confirms')
    checkbox.props.onChange({ target: { checked: true } }); await nextTick()
    assert.equal(submit().props.disabled, false)
    submit().props.onClick()
    assert.deepEqual(events, ['confirm'])
    checkbox.props.onChange({ target: { checked: false } }); await nextTick()
    assert.equal(submit().props.disabled, true)
    find(dialog, node => node.tag === 'button' && node.textContent === '取消').props.onClick()
    assert.deepEqual(events, ['confirm', 'cancel'])
  } finally { app.unmount() }
  assert.equal(find(body, node => node.tag === 'dialog'), undefined)
})
