import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import { stripTypeScriptTypes } from 'node:module'
import { ref, shallowReactive } from 'vue'
import { AppCenterError } from '../src/app-center/controller.ts'

// Run the page handler and store command with a deferred transport, without a host session.
async function fixture() {
  async function section(file, start, end) {
    const source = await readFile(new URL('../src/app-center/' + file, import.meta.url), 'utf8')
    const from = source.indexOf(start), to = source.indexOf(end, from)
    assert.ok(from >= 0 && to > from)
    return stripTypeScriptTypes(source.slice(from, to))
  }
  const requests = [], notices = [], commandState = ref({ preparing: false })
  const confirmation = ref(null)
  const saved = new Map()
  const deps = {
    state: ref({ value: { scope: {} } }),
    sessionStorage: { getItem: k=>saved.get(k), setItem: (k,v)=>saved.set(k,v), removeItem:k=>saved.delete(k) },
    upgradeStatus: async () => null,
    confirmation, commandState, shallowReactive, AppCenterError,
    controller: { canExecute: () => true },
    createInMemoryIdempotencyKey: () => crypto.randomUUID(),
    LIFECYCLE_ACTIONS: new Set(['upgrade']),
    baseTransport: { submitCommand(req, signal) {
      const deferred = Promise.withResolvers()
      requests.push({ ...deferred, req, signal })
      return deferred.promise
    } },
    sharedRefresh: { refreshLatest: async () => {} }, schedule() {},
    noticeScope: { captureOrigin() {}, applyAsyncOutcome(_, message) { notices.push(message) } },
    syncNoticesFromController() {}, reasonLabel: code => code,
  }
  const commands = await section('store.ts', 'const submissions =', 'async function resumeCommand')
  const handler = await section('AppCenterPage.vue', 'async function confirmCommand', 'const manualRefreshing')
  const setup = new Function(...Object.keys(deps), commands + `
    const store = { execute, isSubmitting, canExecute: controller.canExecute, state: { value: { scope: {} } } }
    ${handler}
    return { store, confirmCommand }
  `)
  function select(key) {
    confirmation.value = { kind: 'upgrade', preview: {previewToken:'test', expiresAt:new Date(Date.now()+60000).toISOString()}, scope: '{}', card: {
      cardKey: key, display: { name: key }, revision: '1', candidateVersion: '0.1.24',
    } }
  }
  return { ...setup(...Object.values(deps)), select, requests, confirmation, commandState, notices }
}

test('slow upgrade releases modal immediately and only locks its own card', async () => {
  const { store, select, confirmCommand, requests, confirmation, commandState, notices } = await fixture()
  select('APIMart')
  const card = confirmation.value.card
  const first = confirmCommand()
  assert.equal(confirmation.value, null)
  assert.equal(store.isSubmitting('APIMart'), true)
  await confirmCommand()
  await assert.rejects(store.execute(card, 'upgrade', {previewToken:'test'}), /OPERATION_IN_PROGRESS/)
  assert.equal(requests.length, 1)
  select('B')
  const second = confirmCommand()
  assert.equal(requests.length, 2)
  select('C')
  requests[1].reject(new AppCenterError(409, 'STALE_REVISION'))
  await second
  assert.equal(store.isSubmitting('B'), false)
  assert.equal(commandState.value.preparing, true)
  requests[0].resolve()
  await first
  assert.equal(commandState.value.preparing, false)
  assert.equal(confirmation.value.card.cardKey, 'C')
  assert.equal(notices.at(-1), 'B：STALE_REVISION')
})

test('lost acknowledgement releases the card without automatically resubmitting', async () => {
  const { store, select, confirmCommand, requests, notices } = await fixture()
  select('APIMart')
  const pending = confirmCommand()
  assert.ok(requests[0].signal instanceof AbortSignal)
  requests[0].reject(new DOMException('timeout', 'TimeoutError'))
  await pending
  assert.equal(requests.length, 1)
  assert.equal(store.isSubmitting('APIMart'), false)
  assert.equal(notices.at(-1), 'APIMart：APPCENTER_SUBMISSION_UNKNOWN')
  select('APIMart')
  await confirmCommand()
  assert.equal(requests.length, 1, 'unverified operation must only be queried')
})
