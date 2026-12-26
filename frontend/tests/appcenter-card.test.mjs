import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import { createRenderer, h, markRaw, nextTick, ref } from 'vue'
import { parse, compileScript } from 'vue/compiler-sfc'
import ts from 'typescript'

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
  constructor(tag) { this.tag = tag; this.children = []; this.props = {}; this.parent = null; markRaw(this) }
  contains(node) { return node === this || this.children.some(child => child.contains(node)) }
  querySelectorAll() {
    return this.children.flatMap(child => [...(child.props.role === 'menuitem' ? [child] : []), ...child.querySelectorAll()])
  }
  focus() { document.activeElement = this; for (const listener of listeners.get('focusin') ?? []) listener({ target: this }) }
  get textContent() { return this.text ?? this.children.map(child => child.textContent).join('') }
}
const listeners = new Map()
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
  patchProp(node, key, _old, value) { node.props[key] = value },
})
const find = (root, predicate) => predicate(root) ? root : root.children.map(child => find(child, predicate)).find(Boolean)
const digest = `sha256:${'a'.repeat(64)}`
const action = (kind, placement, enabled = true, variant = 'default') => ({
  kind, placement, variant, enabled, reasonCode: enabled ? null : 'PERMISSION_DENIED',
})

test('uninstalled card shows disabled install and visible denial, then enables the same v2 action', async () => {
  const originalDocument = globalThis.document
  globalThis.document = { addEventListener() {}, removeEventListener() {} }
  const AppCard = await component('AppCard')
  const card = ref({
    cardKey: 'sample', appId: 'sample', revision: digest,
    display: { name: 'Sample', description: '', groupId: 'system', publisherId: null, iconRef: null, resourceTags: [] },
    installedVersion: null, candidateVersion: '1.0.0', updateAvailable: false,
    state: 'not_installed', stateReason: null, stateMessage: null, desiredState: null, progress: null, lastOperation: null, openBinding: null,
    actions: [{ ...action('install', 'primary', false), reasonCode: 'RELEASE_UNVERIFIED' }],
  })
  const root = new Element('root'), emitted = []
  const app = renderer.createApp({ setup: () => () => h(AppCard, { card: card.value, stale: false, menuOpen: false,
    onAction: (_card, kind) => emitted.push(kind) }) })
  try {
    app.mount(root)
    const button = () => find(root, node => node.tag === 'button' && node.text === '安装')
    assert.equal(button().props.disabled, true)
    assert.equal(find(root, node => node.props.role === 'status').text, '此版本尚未完成发行校验。')
    card.value.actions[0].enabled = true
    card.value.actions[0].reasonCode = null
    await nextTick()
    assert.equal(button().props.disabled, false)
    assert.equal(find(root, node => node.props.role === 'status'), undefined)
    button().props.onClick()
    assert.deepEqual(emitted, ['install'])
  } finally {
    app.unmount()
    globalThis.document = originalDocument
  }
})

test('card menu dispatches v2 actions, supports focus navigation, denies stale actions, and handles stopped inline start', async () => {
  const originalDocument = globalThis.document
  globalThis.document = { activeElement: null,
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, new Set()); listeners.get(type).add(fn) },
    removeEventListener(type, fn) { listeners.get(type)?.delete(fn) },
  }
  const AppCard = await component('AppCard')
  const card = ref({
    cardKey: 'example', appId: 'example', revision: digest,
    display: { name: 'Example', publisherId: null, iconRef: null, description: '', groupId: 'system', resourceTags: [] },
    installedVersion: '1.0.0', candidateVersion: '2.0.0', updateAvailable: true,
    state: 'running', stateReason: null, stateMessage: null, desiredState: 'running', progress: null, lastOperation: null,
    openBinding: {
      installationId: '01980000-0000-7000-8000-000000000001', appVersion: '1.0.0', entryId: 'dashboard', transport: 'dashboard',
      bindingRevision: digest, installationRevision: 1, releaseRevision: digest, artifactDigest: digest,
    },
    actions: [action('open', 'primary'), action('stop', 'menu'), action('remove', 'menu', false)],
  })
  const submitting = ref(false), stale = ref(false), menuOpen = ref(false), emitted = []
  const root = new Element('root')
  const app = renderer.createApp({ setup: () => () => h(AppCard, { card: card.value, stale: stale.value, submitting: submitting.value, menuOpen: menuOpen.value,
    onMenu: key => { menuOpen.value = key === card.value.cardKey }, onAction: (target, kind) => emitted.push([target.cardKey, kind]) }) })
  try {
    app.mount(root)
    const trigger = () => find(root, node => node.props['aria-haspopup'] === 'menu')
    const menu = () => find(root, node => node.props.role === 'menu')
    submitting.value = true
    await nextTick()
    assert.equal(trigger(), undefined)
    assert.equal(find(root, node => node.props.role === 'status').textContent, '提交中…')
    assert.ok(find(root, node => node.props.class === 'app-title'))
    submitting.value = false
    await nextTick()
    await trigger().props.onClick(); await nextTick()
    assert.equal(menuOpen.value, true)
    assert.equal(document.activeElement, menu().querySelectorAll()[0])
    const key = value => ({ key: value, preventDefault() {}, stopPropagation() {} })
    menu().props.onKeydown(key('ArrowDown'))
    assert.equal(document.activeElement, menu().querySelectorAll()[1])
    assert.equal(menu().querySelectorAll()[0].textContent, '日志')
    menu().querySelectorAll()[2].props.onClick()
    assert.deepEqual(emitted, [], 'disabled remove never emits a command')
    menu().props.onKeydown(key('Escape')); await nextTick()
    assert.equal(menuOpen.value, false); assert.equal(document.activeElement, trigger())
    await trigger().props.onClick(); await nextTick()
    menu().querySelectorAll()[1].props.onClick(); await nextTick()
    assert.deepEqual(emitted, [['example', 'stop']])
    assert.equal(menuOpen.value, false)
    assert.equal(document.activeElement, trigger())
    stale.value = true; await nextTick()
    assert.equal(find(root, node => node.props.class?.includes('status')).textContent, '运行中', 'stale snapshot keeps last known card status instead of 待刷新')
    assert.equal(find(root, node => node.tag === 'button' && node.text === '打开').props.disabled, false, 'stale snapshot keeps primary open clickable to refresh-then-open')
    await trigger().props.onClick(); await nextTick()
    assert.ok(menu().querySelectorAll().slice(1).every(node => node.props['aria-disabled'] === true))
    menu().querySelectorAll()[1].props.onClick()
    assert.equal(emitted.length, 1)
    for (const listener of listeners.get('pointerdown')) listener({ target: new Element('outside') })
    await nextTick(); assert.equal(menuOpen.value, false)
    stale.value = false
    card.value.state = 'stopped'
    card.value.desiredState = 'stopped'
    card.value.actions = [action('open', 'primary'), action('start', 'inline'), action('remove', 'menu', false)]
    await nextTick()
    const openBtn = find(root, node => node.tag === 'button' && node.text === '打开')
    assert.equal(openBtn.props.disabled, false, 'stopped app keeps primary open enabled for interstitial')
    find(root, node => node.tag === 'button' && node.text === '启动').props.onClick()
    assert.deepEqual(emitted[1], ['example', 'start'])
    card.value.actions = [action('open', 'primary')]
    await nextTick()
    await trigger().props.onClick(); await nextTick()
    assert.equal(menu().querySelectorAll().length, 1)
    menu().querySelectorAll()[0].props.onClick(); await nextTick()
    assert.equal(menuOpen.value, false)
    assert.equal(emitted.length, 2, 'reading logs sends no lifecycle command')
  } finally {
    app.unmount()
    assert.ok([...listeners.values()].every(set => set.size === 0))
    globalThis.document = originalDocument
  }
})

test('StoppedAppInterstitial offers start-and-open for managers and contact-admin message for members', async () => {
  const StoppedAppInterstitial = await component('StoppedAppInterstitial')
  const canManage = ref(true), starting = ref(false), events = []
  const root = new Element('root')
  const app = renderer.createApp({
    setup: () => () => h(StoppedAppInterstitial, {
      appName: 'ImageSR 2.0',
      canManage: canManage.value,
      starting: starting.value,
      onStart: () => events.push('start'),
      onBack: () => events.push('back'),
    }),
  })
  try {
    app.mount(root)
    assert.match(root.textContent, /ImageSR 2\.0 已停止/)
    const startBtn = () => find(root, node => node.tag === 'button' && node.textContent.includes('启动'))
    assert.equal(startBtn().props.disabled, false)
    startBtn().props.onClick()
    assert.deepEqual(events, ['start'])

    starting.value = true; await nextTick()
    assert.equal(startBtn().props.disabled, true)
    assert.match(startBtn().textContent, /启动中/)

    canManage.value = false; starting.value = false; await nextTick()
    assert.equal(startBtn(), undefined)
    assert.match(root.textContent, /请联系管理员/)
    find(root, node => node.tag === 'button' && node.textContent === '返回应用中心').props.onClick()
    assert.deepEqual(events, ['start', 'back'])
  } finally {
    app.unmount()
  }
})

test('AppRuntimeNotice shows real abnormal message with restart for managers and contact-admin hint for members', async () => {
  const AppRuntimeNotice = await component('AppRuntimeNotice')
  const canManage = ref(true), events = []
  const makeAbnormalCard = (manage) => ({
    cardKey: 'speech-cosyvoice3',
    appId: 'speech-cosyvoice3',
    revision: 'sha256:' + 'a'.repeat(64),
    installedVersion: '0.1.0',
    candidateVersion: '0.1.0',
    updateAvailable: false,
    state: 'abnormal',
    stateReason: 'START_TIMEOUT',
    stateMessage: '应用启动超时，请检查日志或重启',
    desiredState: 'running',
    progress: null,
    lastOperation: null,
    display: { name: 'CosyVoice 3', description: '', groupId: 'music', publisherId: 'vf', iconRef: null, resourceTags: [] },
    openBinding: null,
    actions: [
      { kind: 'open', enabled: true, reasonCode: null, placement: 'primary', variant: 'default' },
      { kind: 'restart', enabled: manage, reasonCode: manage ? null : 'PERMISSION_DENIED', placement: 'inline', variant: 'default' },
    ],
  })
  const root = new Element('root')
  const app = renderer.createApp({
    setup: () => () => h(AppRuntimeNotice, {
      card: makeAbnormalCard(canManage.value),
      onStart: kind => events.push(kind),
    }),
  })
  try {
    app.mount(root)
    assert.match(root.textContent, /应用启动超时，请检查日志或重启/)
    const restartBtn = () => find(root, node => node.tag === 'button' && node.textContent === '重启')
    assert.ok(restartBtn(), 'admin sees executable restart button in abnormal top bar')
    restartBtn().props.onClick()
    assert.deepEqual(events, ['restart'])

    canManage.value = false
    await nextTick()
    assert.equal(restartBtn(), undefined, 'member must not see executable restart button')
    assert.match(root.textContent, /应用启动超时，请检查日志或重启/)
    assert.match(root.textContent, /请联系管理员处理/)
  } finally {
    app.unmount()
  }
})
