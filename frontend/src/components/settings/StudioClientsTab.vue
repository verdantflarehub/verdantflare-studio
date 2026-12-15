<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AssistantMark from './AssistantMark.vue'
import {
  assistants,
  assistantNames,
  checkPrompt,
  clientSetup,
  credentialClient,
  type Assistant,
} from '../../platform/clientSetup'
import { useHostStore } from '../../platform/hostStore'
import {
  MCPCredentialError,
  createMCPCredentialsClient,
  formatCredentialMask,
  uiTTLDays,
} from '../../platform/mcpCredentials'
import type { MCPCredential } from '../../platform/mcpCredentials'

const host = useHostStore()
const api = createMCPCredentialsClient((url, init) =>
  fetch(url, {
    ...init,
    signal: AbortSignal.any([...(init?.signal ? [init.signal] : []), AbortSignal.timeout(15000)]),
  }),
)

const isWeb = new URLSearchParams(window.location.search).get('host') !== 'desktop'
const canManage = computed(() => isWeb && host.connected && host.sessionStatus === 'authenticated')

const items = ref<readonly MCPCredential[]>([])
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const copyingId = ref('')
const copiedId = ref('')

const searchQuery = ref('')
const selected = ref<Assistant>('codex')
const guide = computed(() => clientSetup(selected.value, window.location.origin))
const connections = computed(() => items.value.filter((item) => item.client_id !== 'mcp'))
const managed = ref('')
const showChoices = ref(false)
const advanced = ref<HTMLDetailsElement>()
const steps = ref<HTMLElement>()
const keyList = ref<HTMLElement>()
const listFailed = ref(false)
const locked = computed(() => loading.value || busy.value || !!copyingId.value)
const checking = ref('')
const checked = ref('')
const probeMessage = ref('')

async function configure(app: Assistant) {
  selected.value = app
  if (advanced.value) advanced.value.open = true
  await nextTick()
  steps.value?.focus({ preventScroll: true })
  steps.value?.scrollIntoView({ block: 'nearest' })
}

async function check(item: MCPCredential) {
  if (locked.value || !canManage.value) return
  const current = epoch
  busy.value = true
  checking.value = item.credential_id
  checked.value = error.value = notice.value = ''
  try {
    const result = await api.probe(item, controller.signal)
    if (current !== epoch) return
    checked.value = item.credential_id
    probeMessage.value =
      result.tools_count > 0
        ? '密钥有效，服务提供 ' + result.tools_count + ' 个工具。请在助手内查询项目，确认客户端已接入。'
        : '密钥有效，暂未发现可用工具。请稍后重试。'
  } catch (err) {
    if (current !== epoch) return
    if (err instanceof MCPCredentialError && err.code === 'conflict') {
      error.value = '连接已失效，请重新配置。'
      await loadAll(true)
    } else {
      checked.value = item.credential_id
      probeMessage.value = mapError(err)
    }
  } finally {
    if (current === epoch) {
      checking.value = ''
      busy.value = false
    }
  }
}

const manualCopySecret = ref('')
const manualCopyLabel = ref('')

const dialog = ref<HTMLDialogElement>()
const dialogMode = ref<'create' | 'revoke' | 'manualCopy' | 'unknown'>('create')
const draftLabel = ref('')
const draftTTL = ref<number>(90)
const creationKey = ref('')
const actionTarget = ref<MCPCredential | null>(null)

let epoch = 0
let controller = new AbortController()
let copiedTimer: ReturnType<typeof setTimeout> | null = null
let disposed = false

const filteredItems = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return items.value
  return items.value.filter(
    (item) => item.label.toLowerCase().includes(q) || formatCredentialMask(item).toLowerCase().includes(q),
  )
})

function mapError(err: unknown): string {
  if (err instanceof MCPCredentialError) {
    const map: Record<MCPCredentialError['code'], string> = {
      login: '登录会话已失效，请重新登录 Studio。',
      denied: '当前账号无权操作此密钥，请核对成员权限。',
      conflict: '该密钥已吊销、已过期或属升级前无密文旧记录，已自动刷新列表。',
      limit: 'MCP 访问密钥已达签发上限（有效上限 20 把，24 小时签发上限 50 把），请先吊销闲置密钥。',
      locked: '当前账号处于安全锁定期，请稍后重试。',
      unavailable: '暂时无法连接密钥服务，请稍后重试。',
    }
    return map[err.code]
  }
  return '操作结果尚未确认，请刷新密钥列表核对。'
}

function wipeManualSecret() {
  manualCopySecret.value = ''
  manualCopyLabel.value = ''
  if (dialogMode.value === 'manualCopy' && dialog.value?.open) {
    dialog.value.close()
  }
}

function clearCopiedFeedback() {
  if (copiedTimer !== null) {
    clearTimeout(copiedTimer)
    copiedTimer = null
  }
  copiedId.value = ''
}

function markCopied(credentialId: string) {
  clearCopiedFeedback()
  copiedId.value = credentialId
  copiedTimer = setTimeout(() => {
    copiedId.value = ''
    copiedTimer = null
  }, 2000)
}

function invalidateAll() {
  epoch++
  controller.abort()
  controller = new AbortController()
  clearCopiedFeedback()
  wipeManualSecret()
  selected.value = 'codex'
  searchQuery.value = managed.value = draftLabel.value = ''
  showChoices.value = false
  if (advanced.value) advanced.value.open = false
  items.value = []
  loading.value = false
  busy.value = false
  copyingId.value = ''
  creationKey.value = ''
  checked.value = checking.value = probeMessage.value = ''
  listFailed.value = false
  actionTarget.value = null
  dialog.value?.close()
}

async function loadAll(preserveMessages = false) {
  if (!canManage.value || document.hidden || disposed) return
  const current = ++epoch
  controller.abort()
  controller = new AbortController()
  const signal = controller.signal
  checking.value = checked.value = ''
  busy.value = false
  copyingId.value = ''
  listFailed.value = false
  loading.value = true
  error.value = ''
  if (!preserveMessages) {
    notice.value = ''
  }
  try {
    const collected: MCPCredential[] = []
    let cursor = ''
    for (let pageIdx = 0; pageIdx < 20; pageIdx++) {
      const page = await api.list(signal, cursor)
      if (current !== epoch) return
      collected.push(...page.items)
      if (!page.next) break
      cursor = page.next
    }
    if (current !== epoch) return
    items.value = Object.freeze(collected)
  } catch (err) {
    if (current === epoch && !signal.aborted) {
      listFailed.value = true
      items.value = []
      error.value = mapError(err)
    }
  } finally {
    if (current === epoch) loading.value = false
  }
}

function openCreateModal() {
  if (!canManage.value || busy.value) return
  wipeManualSecret()
  draftLabel.value = selected.value === 'other' ? '' : assistantNames[selected.value]
  draftTTL.value = 90
  creationKey.value = crypto.randomUUID()
  dialogMode.value = 'create'
  error.value = ''
  notice.value = ''
  dialog.value?.showModal()
}

function openRevokeModal(target: MCPCredential) {
  if (!canManage.value || busy.value) return
  wipeManualSecret()
  actionTarget.value = target
  dialogMode.value = 'revoke'
  error.value = ''
  dialog.value?.showModal()
}

function openManualCopyFallback(label: string, secret: string) {
  if (document.hidden || disposed || !canManage.value) return
  manualCopyLabel.value = label
  manualCopySecret.value = secret
  dialogMode.value = 'manualCopy'
  error.value = ''
  dialog.value?.showModal()
}

function closeModal() {
  creationKey.value = ''
  actionTarget.value = null
  manualCopySecret.value = ''
  manualCopyLabel.value = ''
  error.value = ''
  dialog.value?.close()
}

async function writeSecretToClipboardOrFallback(
  credentialId: string,
  label: string,
  secret: string,
  prefixNotice: string,
) {
  const current = epoch
  try {
    await navigator.clipboard.writeText(secret)
    if (current !== epoch || document.hidden) return
    markCopied(credentialId)
    notice.value = prefixNotice
  } catch {
    if (current !== epoch || document.hidden) return
    notice.value = `浏览器限制自动写入剪贴板，请在弹窗内手动复制密钥「${label}」。`
    openManualCopyFallback(label, secret)
  }
}

async function submitCreate() {
  if (busy.value || !canManage.value || !creationKey.value) return
  const cleanLabel = draftLabel.value.trim()
  if (!cleanLabel || [...cleanLabel].length > 80 || /[\x00-\x1f\x7f]/.test(cleanLabel)) {
    error.value = '请输入 1–80 个字符的密钥名称（不能包含控制字符）。'
    return
  }
  const current = epoch
  const signal = controller.signal
  busy.value = true
  error.value = ''
  try {
    const result = await api.create(
      credentialClient(selected.value),
      cleanLabel,
      draftTTL.value,
      creationKey.value,
      signal,
    )
    if (current !== epoch) return
    busy.value = false
    closeModal()
    searchQuery.value = ''
    if (result.credential.deleted_at || result.credential.revoked_at) {
      notice.value = '这条连接已失效，请重新创建。'
    } else {
      managed.value = result.credential.credential_id
      notice.value = '已签发。请复制密钥到客户端，再用第 4 步的指令验证。'
    }
    await loadAll(true)
  } catch (err) {
    if (current === epoch && !signal.aborted) {
      error.value = mapError(err)
      if (!(err instanceof MCPCredentialError) || err.code === 'unavailable') {
        dialogMode.value = 'unknown'
        await loadAll(true)
      }
    }
  } finally {
    if (current === epoch) busy.value = false
  }
}

async function copyKeySecret(item: MCPCredential) {
  if (!item.can_copy || busy.value || copyingId.value || !canManage.value) return
  const current = epoch
  const signal = controller.signal
  copyingId.value = item.credential_id
  error.value = ''
  try {
    const revealed = await api.revealSecret(item, signal)
    if (current !== epoch || document.hidden || disposed || !canManage.value) return
    await writeSecretToClipboardOrFallback(
      item.credential_id,
      item.label,
      revealed.secret,
      `已复制密钥「${item.label}」（${formatCredentialMask(item)}）到剪贴板。`,
    )
  } catch (err) {
    if (current !== epoch || signal.aborted) return
    error.value = mapError(err)
    if (err instanceof MCPCredentialError && err.code === 'conflict') {
      await loadAll(true)
    }
  } finally {
    if (current === epoch) copyingId.value = ''
  }
}

async function confirmRevoke() {
  if (busy.value || !canManage.value || dialogMode.value !== 'revoke' || !actionTarget.value) return
  const current = epoch
  const signal = controller.signal
  const target = actionTarget.value
  busy.value = true
  error.value = ''
  try {
    await api.revoke(target, signal)
    if (current !== epoch) return
    busy.value = false
    closeModal()
    managed.value = ''
    notice.value = '已断开，使用这把密钥的客户端将无法继续调用 MCP。'
    await loadAll(true)
  } catch (err) {
    if (current === epoch && !signal.aborted) {
      error.value = mapError(err)
      if (err instanceof MCPCredentialError && err.code === 'conflict') {
        closeModal()
        notice.value = '这条连接已变更，请重新核对列表。'
        await loadAll(true)
      }
    }
  } finally {
    if (current === epoch) busy.value = false
  }
}

async function copyText(value: string, successText: string) {
  if (!value) return
  const current = epoch
  try {
    await navigator.clipboard.writeText(value)
    if (current !== epoch) return
    notice.value = successText
  } catch {
    if (current !== epoch) return
    notice.value = '浏览器限制自动复制，请手动选中文本复制。'
  }
}

function formatDateTime(iso: string | null): string {
  if (!iso) return '尚未使用'
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return '—'
  return new Date(ts).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
}

function onVisibilityChange() {
  if (document.hidden) {
    wipeManualSecret()
    clearCopiedFeedback()
  } else if (canManage.value && !busy.value && !copyingId.value && !dialog.value?.open) {
    void loadAll(true)
  }
}

watch(
  () =>
    [
      host.connected,
      host.sessionStatus,
      host.identity.station_id,
      host.identity.user_id,
      host.identity.organization_id,
      host.identity.session_id,
      host.identity.revocation_version,
    ].join(':'),
  () => {
    invalidateAll()
    error.value = ''
    notice.value = ''
    void loadAll()
  },
)

onMounted(() => {
  void loadAll()
  document.addEventListener('visibilitychange', onVisibilityChange)
})

onBeforeUnmount(() => {
  disposed = true
  invalidateAll()
  document.removeEventListener('visibilitychange', onVisibilityChange)
})
</script>

<template>
  <div class="access">
    <section class="card" aria-labelledby="connections-title">
      <header class="bar">
        <h2 id="connections-title">我的连接</h2>
        <button
          v-if="connections.length"
          class="link"
          :aria-expanded="showChoices"
          @click="showChoices = !showChoices"
        >
          {{ showChoices ? '收起' : '＋ 添加' }}
        </button>
      </header>
      <div v-if="!canManage" class="bar">
        <span>{{ isWeb ? '登录后管理个人连接。' : '请通过浏览器打开 Studio 管理个人连接。' }}</span>
        <button v-if="isWeb" class="btn primary" @click="host.loginOpen = true">登录 Studio</button>
      </div>
      <p v-else-if="loading && !items.length" class="bar" role="status">正在读取个人连接…</p>
      <div v-if="error && !dialog?.open" class="bar feedback-banner error" role="alert">
        {{ error }} <button class="btn" :disabled="locked" @click="loadAll()">重新读取</button>
      </div>
      <template v-for="item in connections" :key="item.credential_id">
        <div v-if="item.client_id !== 'mcp'" class="bar live">
          <AssistantMark :app="item.client_id" />
          <div class="grow">
            <strong>{{ assistantNames[item.client_id] }}</strong>
            <span class="badge" :class="{ used: item.last_used_at }">{{
              item.last_used_at ? '已使用' : '待验证'
            }}</span>
            <p>{{ item.label }} · 最近调用 {{ formatDateTime(item.last_used_at) }}</p>
          </div>
          <button
            class="btn"
            :aria-expanded="managed === item.credential_id"
            @click="managed = managed === item.credential_id ? '' : item.credential_id"
          >
            管理
          </button>
        </div>
        <div v-if="managed === item.credential_id && item.client_id !== 'mcp'" class="controls">
          <span>{{ formatDateTime(item.expires_at) }} 到期</span>
          <button class="link" @click="configure(item.client_id)">手动配置</button>
          <button v-if="item.can_copy" class="link" :disabled="locked" @click="copyKeySecret(item)">
            {{ copiedId === item.credential_id ? '已复制 ✓' : '复制密钥' }}
          </button>
          <button class="link warn" :disabled="locked" @click="openRevokeModal(item)">断开连接</button>
          <button class="btn" :disabled="locked" @click="check(item)">
            {{ checking === item.credential_id ? '检查中…' : '检查连接' }}
          </button>
          <p v-if="checked === item.credential_id" role="status">{{ probeMessage }}</p>
        </div>
      </template>
      <div v-if="canManage && !listFailed && ((!connections.length && !loading) || showChoices)" class="choices">
        <button v-for="app in assistants.slice(0, 4)" :key="app" @click="configure(app)">
          <AssistantMark :app="app" />{{ assistantNames[app] }}<span>›</span>
        </button>
      </div>
      <a class="bar row" href="https://hub.verdantflare.ai/skills" target="_blank" rel="noopener noreferrer">
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M10 4Q11 12 18 13Q11 14 10 22Q9 14 2 13Q9 12 10 4ZM19 2v6m-3-3h6" />
        </svg>
        <strong>获取技能</strong><span>Hub ↗</span>
      </a>
      <details ref="advanced">
        <summary class="bar row">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m7 7-5 5 5 5m10-10 5 5-5 5M14 4l-4 16" /></svg>
          <strong>高级接入</strong><span>手动配置与密钥 <b>⌄</b></span>
        </summary>
        <div ref="steps" tabindex="-1" class="tools">
          <div class="switches" aria-label="手动配置">
            <button v-for="app in assistants" :key="app" :aria-pressed="app === selected" @click="selected = app">
              {{ assistantNames[app] }}
            </button>
          </div>
          <ol :key="selected">
            <li>
              {{ guide.instructions[0] }}
              <div class="copy">
                <code id="mcp-server-url">{{ guide.url }}</code
                ><button class="link" @click="copyText(guide.url, '已复制服务地址。')">复制地址</button>
              </div>
            </li>
            <li>
              {{ guide.instructions[1] }}
              <p>
                已有 vf-studio 时请编辑原项，保留其他服务。密钥只填在客户端设置中。<button
                  v-if="canManage && !listFailed"
                  class="link"
                  @click="keyList?.scrollIntoView({ block: 'center' })"
                >
                  查看访问密钥 ↓
                </button>
              </p>
              <details
                v-if="selected !== 'claude'"
                class="sample"
                :open="selected === 'antigravity' || selected === 'workbuddy'"
              >
                <summary>{{ selected === 'codex' ? '使用环境变量与 config.toml' : 'JSON 配置模板' }}</summary>
                <p v-if="selected === 'codex'">
                  让启动 Codex 的环境提供 STUDIO_MCP_BEARER_TOKEN，值只填密钥。合并到用户级
                  config.toml，移除同一服务的静态鉴权请求头。
                </p>
                <div class="copy">
                  <code>{{ selected === 'codex' ? guide.toml : guide.json }}</code>
                  <button
                    class="link"
                    @click="copyText(selected === 'codex' ? guide.toml : guide.json, '已复制配置模板。')"
                  >
                    复制模板
                  </button>
                </div>
              </details>
              <details v-if="selected === 'other'" class="sample">
                <summary>使用 cURL 检查工具目录</summary>
                <p>先在本机设置 STUDIO_MCP_BEARER_TOKEN。</p>
                <div class="copy">
                  <code>{{ guide.curl }}</code
                  ><button class="link" @click="copyText(guide.curl, '已复制命令。')">复制命令</button>
                </div>
              </details>
            </li>
            <li>{{ guide.instructions[2] }}</li>
            <li>
              新对话中验证
              <div class="copy">
                <code>{{ checkPrompt }}</code
                ><button class="link" @click="copyText(checkPrompt, '已复制验证指令。')">复制指令</button>
              </div>
              <p>返回项目或空列表均表示已连通。缺少项目时请核对工作区与权限。未授权时请检查密钥及 Bearer 前缀。</p>
            </li>
          </ol>
          <template v-if="canManage">
            <div ref="keyList" class="controls keys">
              <strong>访问密钥 · {{ items.length }} / 20</strong>
              <input type="search" v-model="searchQuery" aria-label="查找密钥" placeholder="搜索名称或掩码" />
              <button class="link" :disabled="locked" @click="loadAll()">刷新</button>
              <button
                id="create-mcp-key-btn"
                class="btn primary"
                :disabled="locked || listFailed"
                @click="openCreateModal"
              >
                ＋ 创建密钥
              </button>
            </div>
            <p v-if="selected === 'claude'">Claude 使用通用密钥，在此管理。</p>
            <p v-if="listFailed">列表读取失败，请刷新后再操作。</p>
            <p v-else-if="!filteredItems.length && !loading">
              {{ searchQuery ? '未找到匹配的密钥。' : '暂无有效密钥，请创建个人密钥。' }}
            </p>
            <div
              v-for="item in filteredItems"
              :key="item.credential_id"
              class="controls key"
              :data-credential-id="item.credential_id"
            >
              <div class="grow">
                {{ item.label }}
                <p>
                  {{ item.client_id === 'mcp' ? '通用' : assistantNames[item.client_id] }} ·
                  {{ formatCredentialMask(item) }} · {{ formatDateTime(item.expires_at) }} 到期
                </p>
                <p>
                  创建于 {{ formatDateTime(item.created_at) }} · 最近调用 {{ formatDateTime(item.last_used_at) }}
                </p>
              </div>
              <button
                v-if="item.can_copy"
                class="link"
                :disabled="locked"
                data-action="copy-mcp-key"
                @click="copyKeySecret(item)"
              >
                {{ copiedId === item.credential_id ? '已复制 ✓' : '复制密钥' }}
              </button>
              <span v-else>旧密钥不可复制，请新建</span>
              <button class="link" :disabled="locked" @click="check(item)">
                {{ checking === item.credential_id ? '检查中…' : '检查' }}
              </button>
              <button
                class="link warn"
                :disabled="locked"
                data-action="revoke-mcp-key"
                @click="openRevokeModal(item)"
              >
                吊销
              </button>
              <p v-if="checked === item.credential_id" role="status">{{ probeMessage }}</p>
            </div>
          </template>
        </div>
      </details>
    </section>
    <p v-if="notice && !dialog?.open" class="feedback-banner ok" role="status">{{ notice }}</p>
    <Teleport to="body">
      <dialog
        ref="dialog"
        class="modal-dialog"
        aria-labelledby="mcp-key-modal-title"
        @cancel.prevent="!busy && closeModal()"
      >
        <div class="dialog-head">
          <h2 id="mcp-key-modal-title">
            {{
              {
                create: '创建 MCP 访问密钥',
                revoke: '断开连接并吊销密钥？',
                manualCopy: '手动复制 MCP 密钥',
                unknown: '请核对密钥列表',
              }[dialogMode]
            }}
          </h2>
          <button type="button" class="btn small" aria-label="关闭" :disabled="busy" @click="closeModal">
            关闭
          </button>
        </div>

        <form v-if="dialogMode === 'create'" @submit.prevent="submitCreate">
          <p class="modal-desc">
            用于 {{ assistantNames[selected] }}，沿用当前账号权限。仅粘贴到客户端设置，请勿发到聊天中。
          </p>
          <div class="modal-field">
            <label for="mcp-key-label">名称（备注用途，1–80 字符）</label>
            <input
              id="mcp-key-label"
              v-model="draftLabel"
              type="text"
              maxlength="80"
              required
              autocomplete="off"
              :disabled="busy"
              placeholder="例如：办公电脑 Claude / 自动化流水线"
            />
          </div>
          <div class="modal-field">
            <label for="mcp-key-ttl">有效期</label>
            <select id="mcp-key-ttl" v-model.number="draftTTL" :disabled="busy">
              <option v-for="d in uiTTLDays" :key="d" :value="d">
                {{ d }} 天{{ d === 90 ? '（推荐）' : '' }}
              </option>
            </select>
          </div>
          <p v-if="error" class="modal-error" role="alert">{{ error }}</p>
          <div class="dialog-actions">
            <button type="button" class="btn" :disabled="busy" @click="closeModal">取消</button>
            <button type="submit" class="btn primary" :disabled="busy">
              {{ busy ? '正在签发…' : '创建密钥' }}
            </button>
          </div>
        </form>

        <template v-else-if="dialogMode === 'manualCopy'">
          <p class="modal-desc">
            当前浏览器环境阻止了自动剪贴板写入，请全选复制下方「<strong>{{ manualCopyLabel }}</strong
            >」的明文 Key（关闭弹窗、切换标签页或退出登录将立即清空）：
          </p>
          <div class="modal-field">
            <input
              id="manual-copy-mcp-secret"
              type="text"
              readonly
              :value="manualCopySecret"
              aria-label="MCP Key 明文"
              @focus="($event.target as HTMLInputElement)?.select()"
            />
          </div>
          <div class="dialog-actions">
            <button type="button" class="btn primary" @click="closeModal">我已复制并关闭</button>
          </div>
        </template>

        <template v-else-if="dialogMode === 'unknown'">
          <p class="modal-desc">
            网络中断导致创建结果未能即时确认，系统已刷新有效密钥列表；如已签发成功，可直接点击该行「复制密钥」。
          </p>
          <div class="dialog-actions">
            <button type="button" class="btn primary" @click="closeModal">查看密钥列表</button>
          </div>
        </template>

        <template v-else>
          <p class="modal-desc">
            吊销后，使用「<strong>{{ actionTarget?.label }}</strong
            >」（<code>{{ actionTarget ? formatCredentialMask(actionTarget) : '' }}</code
            >）的所有外部客户端将立即无法调用 Studio MCP，且该密钥将从有效列表中移除。
          </p>
          <p v-if="error" class="modal-error" role="alert">{{ error }}</p>
          <div class="dialog-actions">
            <button type="button" class="btn" :disabled="busy" @click="closeModal">取消</button>
            <button type="button" class="btn danger-solid" :disabled="busy" @click="confirmRevoke">
              {{ busy ? '正在吊销…' : '确认吊销' }}
            </button>
          </div>
        </template>
      </dialog>
    </Teleport>
  </div>
</template>

<style scoped>
.access {
  container-type: inline-size;
  font-size: 14px;
  line-height: 1.6;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.card {
  background: var(--shell-panel);
  box-shadow: var(--vf-shadow-card);
  border-radius: 16px;
  overflow: hidden;
}
.bar,
.controls,
.copy,
.choices button,
.switches {
  display: flex;
  gap: 14px;
  align-items: center;
}
.bar {
  padding: 17px 24px;
  justify-content: space-between;
}
h2 {
  margin: 0;
  font-size: 18px;
  font-weight: 650;
}
p,
.controls {
  font-size: 13px;
  color: var(--muted);
  margin: 0;
}
.grow,
.row strong {
  flex: 1;
  min-width: 0;
  color: var(--ink);
}
.live,
.row,
.key,
.tools {
  border-top: 1px solid var(--line, var(--vf-hairline-outer));
}
.live strong {
  font-size: 17px;
}
.badge {
  font-size: 12px;
  margin-left: 10px;
  border-radius: 20px;
  padding: 3px 9px;
  background: var(--shell-button);
  color: var(--muted);
  white-space: nowrap;
}
.used,
.access .switches [aria-pressed='true'] {
  background: var(--selected);
  color: var(--accent);
}
.controls,
.switches {
  flex-wrap: wrap;
}
.controls {
  padding: 0 24px 18px;
  justify-content: flex-end;
}
.controls > p {
  flex-basis: 100%;
  text-align: right;
  color: var(--ink);
}
.controls > span:first-child,
.keys strong {
  margin-right: auto;
}
.choices {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
  padding: 6px 24px 24px;
}
.choices button,
.copy,
.switches,
.keys input {
  border-radius: 10px;
  background: var(--shell-button);
  padding: 12px;
  color: var(--ink);
}
.choices button {
  font-size: 14px;
  font-weight: 600;
  gap: 10px;
}
.choices span:last-child {
  margin-left: auto;
  color: var(--muted);
  font-size: 20px;
}
.choices button:hover {
  box-shadow: inset 0 0 0 1px var(--accent);
}
.row,
summary {
  cursor: pointer;
  color: var(--ink);
  text-decoration: none;
}
.row {
  list-style: none;
}
.row::-webkit-details-marker {
  display: none;
}
.row svg {
  width: 38px;
  height: 38px;
  padding: 9px;
  box-sizing: border-box;
  background: var(--shell-button);
  color: var(--muted);
  border-radius: 11px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.7;
  stroke-linejoin: round;
  stroke-linecap: round;
}
.row span,
.link,
.sample summary {
  color: var(--accent);
  font-size: 13px;
  font-weight: 550;
}
.row b {
  display: inline-block;
}
details[open] > .row b {
  transform: rotate(180deg);
}
.link,
.switches button {
  padding: 6px 9px;
  border-radius: 7px;
  min-height: 34px;
}
button {
  cursor: pointer;
  white-space: nowrap;
}
button:disabled {
  opacity: 0.55;
  cursor: default;
}
.row:hover,
.link:hover {
  background: var(--shell-button);
}
.warn {
  color: var(--danger);
}
.tools {
  padding: 20px 24px;
  outline: none;
  scroll-margin: 18px;
}
.switches {
  padding: 5px;
  gap: 4px;
  width: fit-content;
}
.switches button {
  font-size: 13px;
  color: var(--muted);
  font-weight: 550;
}
.switches button:hover {
  color: var(--ink);
}
ol {
  padding-left: 22px;
}
li {
  padding-left: 5px;
  margin: 16px 0;
  max-width: 86ch;
}
li::marker {
  font-weight: 650;
  color: var(--accent);
}
.copy {
  margin-top: 8px;
  justify-content: space-between;
  padding: 7px 12px;
}
code {
  white-space: pre-wrap;
  font-size: 12.5px;
  min-width: 0;
}
.sample {
  margin-top: 8px;
}
.keys,
.key {
  padding: 14px 0;
  gap: 8px;
}
.keys strong {
  color: var(--ink);
  font-size: 15px;
}
.keys input {
  padding: 8px 12px;
  min-width: 0;
  max-width: 100%;
}
.key .grow {
  flex-basis: 240px;
}
.key p {
  font-size: 12px;
}
@container (max-width:850px) {
  .choices {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@container (max-width:480px) {
  .choices {
    grid-template-columns: 1fr;
  }
  .bar,
  .copy {
    flex-wrap: wrap;
  }
  .grow {
    flex-basis: 140px;
  }
}
.feedback-banner {
  margin: 0 0 14px;
  padding: 10px 14px;
  border-radius: 9px;
  font-size: 12.5px;
  background: var(--shell-button);
  color: var(--ink);
}
.feedback-banner.ok {
  background: var(--selected, rgba(8, 126, 96, 0.1));
  color: var(--accent);
}
.feedback-banner.error {
  background: var(--danger-soft, rgba(201, 87, 67, 0.12));
  color: var(--danger, #c95743);
}

.btn {
  border: 1px solid var(--line-strong, var(--vf-hairline-outer));
  border-radius: 7px;
  padding: 7px 14px;
  font-size: 12.5px;
  font-weight: 550;
  background: transparent;
  color: var(--ink);
  white-space: nowrap;
}
.btn.small {
  padding: 4.5px 10px;
  font-size: 12px;
}
.btn.copied {
  color: var(--accent);
  border-color: var(--accent);
  background: var(--selected, rgba(8, 126, 96, 0.1));
}
.btn:hover:not(:disabled) {
  background: var(--shell-button);
}
.btn.primary {
  background: var(--accent);
  color: var(--button-ink, #fff);
  border-color: var(--accent);
}
.btn.danger {
  color: var(--danger, #c95743);
  border-color: var(--danger, #c95743);
}
.btn.danger-solid {
  background: var(--danger, #c95743);
  color: #fff;
  border-color: var(--danger, #c95743);
}
.btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.modal-dialog {
  box-sizing: border-box;
  width: min(480px, calc(100vw - 32px));
  padding: 24px 26px;
  border: 0;
  border-radius: 14px;
  background: var(--panel);
  color: var(--ink);
  box-shadow: var(--vf-shadow-modal, var(--vf-shadow-popover));
}
.modal-dialog::backdrop {
  background: rgba(17, 19, 16, 0.36);
  backdrop-filter: blur(3px);
}
.dialog-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 16px;
  margin-bottom: 12px;
}
.dialog-head h2 {
  margin: 0;
  font-size: 18px;
  font-weight: 650;
}
.modal-desc {
  margin: 0 0 14px;
  font-size: 13px;
  line-height: 1.65;
  color: var(--muted);
}
.modal-field {
  margin-bottom: 14px;
}
.modal-field label {
  display: block;
  font-size: 12.5px;
  font-weight: 600;
  margin-bottom: 6px;
}
.modal-field input,
.modal-field select {
  box-sizing: border-box;
  width: 100%;
  padding: 9px 11px;
  border-radius: 7.5px;
  border: 1px solid var(--line-strong, var(--vf-hairline-outer));
  background: var(--subtle, var(--panel));
  color: var(--ink);
  font-size: 13px;
}
.modal-error {
  margin: 8px 0 0;
  font-size: 12.5px;
  color: var(--danger, #c95743);
}
.dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 20px;
}
</style>
