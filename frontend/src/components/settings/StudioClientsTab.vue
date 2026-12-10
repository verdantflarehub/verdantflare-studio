<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useHostStore } from '../../platform/hostStore'
import {
  MCPCredentialError,
  createMCPCredentialsClient,
  credentialStatus,
  formatCredentialMask,
  uiTTLDays,
} from '../../platform/mcpCredentials'
import type { MCPCredential } from '../../platform/mcpCredentials'

const host = useHostStore()
const api = createMCPCredentialsClient()

const isWeb = new URLSearchParams(window.location.search).get('host') !== 'desktop'
const canManage = computed(() => isWeb && host.connected && host.sessionStatus === 'authenticated')

const items = ref<readonly MCPCredential[]>([])
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const probeMessage = ref('')
const probingId = ref('')

const filterSegment = ref<'active' | 'inactive'>('active')
const searchQuery = ref('')
const showExamples = ref(false)
const snippetKind = ref<'json' | 'curl'>('json')

const newlyIssuedSecret = ref('')
const newlyIssuedLabel = ref('')

const dialog = ref<HTMLDialogElement>()
const dialogMode = ref<'create' | 'revoke' | 'delete' | 'clearInactive' | 'unknown'>('create')
const draftLabel = ref('')
const draftTTL = ref<number>(90)
const creationKey = ref('')
const actionTarget = ref<MCPCredential | null>(null)

let epoch = 0
let controller = new AbortController()
let disposed = false

const mcpEndpointUrl = computed(() => `${window.location.origin}/mcp`)
const authHeaderTemplate = 'Authorization: Bearer <你的 MCP Key>'

const exampleSnippet = computed(() => {
  const tokenPlaceholder = newlyIssuedSecret.value || '<你的 MCP Key>'
  if (snippetKind.value === 'json') {
    return JSON.stringify(
      {
        mcpServers: {
          'verdantflare-studio': {
            type: 'streamable-http',
            url: mcpEndpointUrl.value,
            headers: {
              Authorization: `Bearer ${tokenPlaceholder}`,
            },
          },
        },
      },
      null,
      2,
    )
  }
  return `curl -X POST "${mcpEndpointUrl.value}" \\\n  -H "Content-Type: application/json" \\\n  -H "Authorization: Bearer <你的 MCP Key>" \\\n  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'`
})

const activeItems = computed(() => items.value.filter(item => credentialStatus(item) === 'active'))
const inactiveItems = computed(() => items.value.filter(item => credentialStatus(item) !== 'active'))

const filteredItems = computed(() => {
  const base = filterSegment.value === 'active' ? activeItems.value : inactiveItems.value
  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return base
  return base.filter(
    item =>
      item.label.toLowerCase().includes(q) ||
      formatCredentialMask(item).toLowerCase().includes(q),
  )
})

function mapError(err: unknown): string {
  if (err instanceof MCPCredentialError) {
    const map: Record<MCPCredentialError['code'], string> = {
      login: '登录会话已失效，请重新登录 Studio。',
      denied: '当前账号无权操作此密钥，请核对成员权限。',
      conflict: '密钥状态或版本已变化，已自动刷新列表，请核对后再操作。',
      limit: 'MCP 访问密钥已达签发上限（有效上限 20 把，24 小时签发上限 50 把），请先吊销或删除闲置密钥。',
      locked: '当前账号处于安全锁定期，请稍后重试。',
      unavailable: '暂时无法连接密钥服务，请稍后重试。',
    }
    return map[err.code]
  }
  return '操作结果尚未确认，请刷新密钥列表核对。'
}

function wipeOneTimeSecret() {
  newlyIssuedSecret.value = ''
  newlyIssuedLabel.value = ''
}

function invalidateAll() {
  epoch++
  controller.abort()
  controller = new AbortController()
  wipeOneTimeSecret()
  items.value = []
  loading.value = false
  busy.value = false
  probingId.value = ''
  creationKey.value = ''
  actionTarget.value = null
  dialog.value?.close()
}

async function loadAll(preserveMessages = false) {
  if (!canManage.value || document.hidden || disposed) return
  const current = ++epoch
  controller.abort()
  controller = new AbortController()
  const signal = controller.signal
  loading.value = true
  error.value = ''
  if (!preserveMessages) {
    notice.value = ''
    probeMessage.value = ''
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
      error.value = mapError(err)
    }
  } finally {
    if (current === epoch) loading.value = false
  }
}

function openCreateModal() {
  if (!canManage.value || busy.value) return
  wipeOneTimeSecret()
  draftLabel.value = ''
  draftTTL.value = 90
  creationKey.value = crypto.randomUUID()
  dialogMode.value = 'create'
  error.value = ''
  notice.value = ''
  probeMessage.value = ''
  dialog.value?.showModal()
}

function openConfirmModal(mode: 'revoke' | 'delete' | 'clearInactive', target?: MCPCredential) {
  if (!canManage.value || busy.value) return
  actionTarget.value = target ?? null
  dialogMode.value = mode
  error.value = ''
  dialog.value?.showModal()
}

function closeModal() {
  creationKey.value = ''
  actionTarget.value = null
  error.value = ''
  dialog.value?.close()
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
    const result = await api.createGeneric(cleanLabel, draftTTL.value, creationKey.value, signal)
    if (current !== epoch) return
    busy.value = false
    closeModal()
    if (result.created && result.secret) {
      newlyIssuedSecret.value = result.secret
      newlyIssuedLabel.value = result.credential.label
      filterSegment.value = 'active'
      notice.value = `已签发新密钥「${result.credential.label}」，请立即复制保存下方明文 Key。`
    } else if (result.credential.deleted_at) {
      notice.value = '该创建请求对应已删除的历史记录，未重复签发新密钥。'
    } else {
      notice.value = '该创建请求已处理，未重复签发新明文密钥。'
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

async function runProbe(item: MCPCredential) {
  if (busy.value || probingId.value || !canManage.value) return
  const current = epoch
  const signal = controller.signal
  probingId.value = item.credential_id
  probeMessage.value = ''
  error.value = ''
  try {
    const res = await api.probe(item, signal)
    if (current !== epoch) return
    probeMessage.value = `密钥「${item.label}」（${formatCredentialMask(item)}）只读探针验证通过：状态有效，当前已装配可用 MCP 工具 ${res.tools_count} 项（不计入最近调用时间）。`
  } catch (err) {
    if (current !== epoch || signal.aborted) return
    if (err instanceof MCPCredentialError && err.code === 'conflict') {
      error.value = `密钥「${item.label}」已过期或已吊销，已刷新列表。`
      await loadAll(true)
    } else {
      error.value = mapError(err)
    }
  } finally {
    if (current === epoch) probingId.value = ''
  }
}

async function confirmAction() {
  if (busy.value || !canManage.value) return
  const current = epoch
  const signal = controller.signal
  busy.value = true
  error.value = ''
  try {
    if (dialogMode.value === 'revoke' && actionTarget.value) {
      const label = actionTarget.value.label
      await api.revoke(actionTarget.value, signal)
      if (current !== epoch) return
      busy.value = false
      closeModal()
      notice.value = `密钥「${label}」已吊销，使用该 Key 的客户端将立即无法调用 MCP。`
      await loadAll(true)
    } else if (dialogMode.value === 'delete' && actionTarget.value) {
      const label = actionTarget.value.label
      await api.remove(actionTarget.value, signal)
      if (current !== epoch) return
      busy.value = false
      closeModal()
      notice.value = `已删除失效密钥记录「${label}」。`
      await loadAll(true)
    } else if (dialogMode.value === 'clearInactive') {
      const targets = [...inactiveItems.value]
      let deletedCount = 0
      let failedCount = 0
      for (const item of targets) {
        try {
          await api.remove(item, signal)
          if (current !== epoch) return
          deletedCount++
        } catch {
          failedCount++
        }
      }
      busy.value = false
      closeModal()
      notice.value =
        failedCount === 0
          ? `已清空 ${deletedCount} 条失效密钥记录。`
          : `已删除 ${deletedCount} 条失效记录，另有 ${failedCount} 条因状态变化未删除，已刷新列表。`
      await loadAll(true)
    }
  } catch (err) {
    if (current === epoch && !signal.aborted) {
      error.value = mapError(err)
      if (err instanceof MCPCredentialError && err.code === 'conflict') {
        await loadAll(true)
      }
    }
  } finally {
    if (current === epoch) busy.value = false
  }
}

async function copyText(value: string, successText: string) {
  if (!value) return
  try {
    await navigator.clipboard.writeText(value)
    notice.value = successText
  } catch {
    notice.value = '浏览器限制自动复制，请手动选中文本框内容复制。'
  }
}

function copyIssuedMcpJson() {
  if (!newlyIssuedSecret.value) return
  const cfg = JSON.stringify(
    {
      mcpServers: {
        'verdantflare-studio': {
          type: 'streamable-http',
          url: mcpEndpointUrl.value,
          headers: {
            Authorization: `Bearer ${newlyIssuedSecret.value}`,
          },
        },
      },
    },
    null,
    2,
  )
  void copyText(cfg, '已复制包含当前明文 Key 的 mcp.json 配置。')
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

function statusLabel(item: MCPCredential): string {
  const s = credentialStatus(item)
  return s === 'active' ? '有效' : s === 'expired' ? '已过期' : '已吊销'
}

function onVisibilityChange() {
  if (document.hidden) {
    wipeOneTimeSecret()
  } else if (canManage.value) {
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
    probeMessage.value = ''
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
  <div class="tab-stack">
    <section class="card" aria-labelledby="mcp-endpoint-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="mcp-endpoint-heading">MCP 服务端点与接入协议</h2>
          <p>支持任意兼容 Streamable HTTP 的 MCP 客户端；签发通用 Key 后填入 Authorization 请求头即可调用你在 Studio 内的授权工具。</p>
        </div>
        <button type="button" class="btn" @click="showExamples = !showExamples">
          {{ showExamples ? '收起配置示例' : '查看 mcp.json / cURL 示例' }}
        </button>
      </div>
      <div class="card-body">
        <div class="endpoint-grid">
          <div class="endpoint-box">
            <div>
              <small>MCP Server URL（Streamable HTTP）</small>
              <code id="mcp-server-url">{{ mcpEndpointUrl }}</code>
            </div>
            <button type="button" class="btn small" @click="copyText(mcpEndpointUrl, '已复制 MCP Server 地址。')">
              复制地址
            </button>
          </div>
          <div class="endpoint-box">
            <div>
              <small>HTTP 鉴权请求头</small>
              <code>{{ authHeaderTemplate }}</code>
            </div>
            <button type="button" class="btn small" @click="copyText(authHeaderTemplate, '已复制 HTTP 鉴权请求头格式。')">
              复制格式
            </button>
          </div>
        </div>

        <div v-if="showExamples" class="snippet-bar">
          <div class="snippet-head">
            <div class="snippet-tabs" role="tablist" aria-label="接入配置示例">
              <button
                type="button"
                role="tab"
                class="snippet-tab"
                :class="{ active: snippetKind === 'json' }"
                :aria-selected="snippetKind === 'json'"
                @click="snippetKind = 'json'"
              >
                通用 mcp.json
              </button>
              <button
                type="button"
                role="tab"
                class="snippet-tab"
                :class="{ active: snippetKind === 'curl' }"
                :aria-selected="snippetKind === 'curl'"
                @click="snippetKind = 'curl'"
              >
                cURL 连通验证
              </button>
            </div>
            <button type="button" class="btn small" @click="copyText(exampleSnippet, '已复制示例配置。')">
              复制代码
            </button>
          </div>
          <pre class="snippet-pre"><code>{{ exampleSnippet }}</code></pre>
        </div>
      </div>
    </section>

    <section v-if="newlyIssuedSecret" class="secret-reveal-card" role="region" aria-label="新签发密钥一次性明文">
      <div class="secret-reveal-head">
        <div>
          <strong>请立即复制保存新密钥「{{ newlyIssuedLabel }}」</strong>
          <small>出于安全保护，服务端仅保存 SHA-256 摘要；离开或隐藏当前页面后将无法再次查看完整明文 Key。</small>
        </div>
        <button type="button" class="btn small" @click="wipeOneTimeSecret">我已保存并隐藏</button>
      </div>
      <div class="secret-value-row">
        <code id="issued-mcp-secret">{{ newlyIssuedSecret }}</code>
        <button type="button" class="btn primary" @click="copyText(newlyIssuedSecret, '已复制新签发的 MCP Key。')">
          复制 Key
        </button>
        <button type="button" class="btn" @click="copyIssuedMcpJson">复制含此 Key 的 mcp.json</button>
      </div>
    </section>

    <section class="card" aria-labelledby="mcp-keys-table-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="mcp-keys-table-heading">MCP 访问密钥 (Keys)</h2>
          <p>管理个人名下的通用 MCP 访问密钥；可随时执行只读连通测试、吊销在用密钥或清理历史失效记录。</p>
        </div>
        <div class="head-actions">
          <button v-if="canManage" type="button" class="btn" :disabled="loading || busy" @click="loadAll()">
            {{ loading ? '刷新中…' : '刷新' }}
          </button>
          <button
            v-if="canManage"
            id="create-mcp-key-btn"
            type="button"
            class="btn primary"
            :disabled="busy"
            @click="openCreateModal"
          >
            + 创建 Key
          </button>
          <button v-else-if="isWeb" type="button" class="btn primary" @click="host.loginOpen = true">
            登录 Studio
          </button>
        </div>
      </div>

      <div class="card-body">
        <p v-if="!isWeb" class="feedback-banner" role="status">请通过浏览器打开 Studio 网页管理 MCP 访问密钥。</p>
        <p v-else-if="!host.connected" class="feedback-banner" role="status">
          请先登录当前工作区账号，再创建或管理你自己的 MCP 访问密钥。
        </p>
        <template v-else>
          <div class="toolbar">
            <div class="segmented" role="tablist" aria-label="密钥状态筛选">
              <button
                type="button"
                role="tab"
                class="seg-btn tabular"
                :aria-selected="filterSegment === 'active'"
                @click="filterSegment = 'active'"
              >
                有效 ({{ activeItems.length }})
              </button>
              <button
                type="button"
                role="tab"
                class="seg-btn tabular"
                :aria-selected="filterSegment === 'inactive'"
                @click="filterSegment = 'inactive'"
              >
                已过期／已吊销 ({{ inactiveItems.length }})
              </button>
            </div>

            <div class="toolbar-right">
              <input
                v-model="searchQuery"
                type="search"
                class="search-input"
                placeholder="搜索名称或 Key 掩码…"
                aria-label="搜索 MCP Key"
              />
              <button
                v-if="filterSegment === 'inactive' && inactiveItems.length > 0"
                type="button"
                class="btn danger"
                :disabled="busy"
                @click="openConfirmModal('clearInactive')"
              >
                清空失效记录
              </button>
            </div>
          </div>

          <p v-if="error && !dialog?.open" class="feedback-banner error" role="alert">{{ error }}</p>
          <p v-if="probeMessage" class="feedback-banner ok" role="status">{{ probeMessage }}</p>
          <p v-if="notice && !dialog?.open" class="feedback-banner" role="status">{{ notice }}</p>

          <div v-if="loading && !items.length" class="empty-box" role="status">正在读取 MCP 访问密钥…</div>
          <div v-else-if="!filteredItems.length" class="empty-box">
            <strong>{{
              searchQuery.trim()
                ? '没有匹配的密钥记录'
                : filterSegment === 'active'
                  ? '当前没有有效的 MCP 访问密钥'
                  : '没有已过期或已吊销的历史密钥记录'
            }}</strong>
            <p>
              {{
                filterSegment === 'active'
                  ? '点击右上角「+ 创建 Key」签发一把通用访问密钥，配置到任意 MCP 客户端即可调用。'
                  : '吊销或自然过期的密钥会归入此处，可随时删除清理。'
              }}
            </p>
          </div>
          <div v-else class="table-wrap">
            <table class="data-table" aria-label="MCP 访问密钥列表">
              <thead>
                <tr>
                  <th>名称（备注）</th>
                  <th>Key 掩码</th>
                  <th>创建时间</th>
                  <th>到期时间</th>
                  <th>最近调用</th>
                  <th>状态</th>
                  <th class="col-actions">操作</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in filteredItems" :key="item.credential_id">
                  <td class="cell-name">
                    <strong>{{ item.label }}</strong>
                  </td>
                  <td>
                    <code class="mask-pill tabular">{{ formatCredentialMask(item) }}</code>
                  </td>
                  <td class="tabular muted-cell">{{ formatDateTime(item.created_at) }}</td>
                  <td class="tabular muted-cell">{{ formatDateTime(item.expires_at) }}</td>
                  <td class="tabular muted-cell">{{ formatDateTime(item.last_used_at) }}</td>
                  <td>
                    <span class="badge" :class="credentialStatus(item)">{{ statusLabel(item) }}</span>
                  </td>
                  <td class="col-actions">
                    <div class="row-actions">
                      <template v-if="credentialStatus(item) === 'active'">
                        <button
                          type="button"
                          class="btn small"
                          :disabled="busy || probingId === item.credential_id"
                          @click="runProbe(item)"
                        >
                          {{ probingId === item.credential_id ? '测试中…' : '测试' }}
                        </button>
                        <button
                          type="button"
                          class="btn small danger"
                          :disabled="busy"
                          @click="openConfirmModal('revoke', item)"
                        >
                          吊销
                        </button>
                      </template>
                      <button
                        v-else
                        type="button"
                        class="btn small danger"
                        :disabled="busy"
                        @click="openConfirmModal('delete', item)"
                      >
                        删除
                      </button>
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </div>
      <div class="card-foot">
        <span class="tabular">有效配额：{{ activeItems.length }} / 20 把</span>
        <span>「最近调用」记录真实 MCP 业务鉴权时间（60 秒节流更新）；只读「测试」不扣费且不改写最近调用时间。</span>
      </div>
    </section>

    <Teleport to="body">
      <dialog ref="dialog" class="modal-dialog" aria-labelledby="mcp-key-modal-title" @cancel="closeModal">
        <div class="dialog-head">
          <h2 id="mcp-key-modal-title">
            {{
              {
                create: '创建 MCP 访问密钥',
                revoke: '吊销此 MCP 密钥？',
                delete: '删除历史密钥记录？',
                clearInactive: '清空全部失效密钥记录？',
                unknown: '请核对密钥列表',
              }[dialogMode]
            }}
          </h2>
          <button type="button" class="btn small" aria-label="关闭" @click="closeModal">关闭</button>
        </div>

        <form v-if="dialogMode === 'create'" @submit.prevent="submitCreate">
          <p class="modal-desc">签发通用 MCP 访问密钥，继承你当前账号在 Studio 中的业务权限；明文 Key 仅在创建成功当次显示一次。</p>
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
              <option v-for="d in uiTTLDays" :key="d" :value="d">{{ d }} 天{{ d === 90 ? '（推荐）' : '' }}</option>
            </select>
          </div>
          <p v-if="error" class="modal-error" role="alert">{{ error }}</p>
          <div class="dialog-actions">
            <button type="button" class="btn" :disabled="busy" @click="closeModal">取消</button>
            <button type="submit" class="btn primary" :disabled="busy">
              {{ busy ? '正在签发…' : '签发 Key' }}
            </button>
          </div>
        </form>

        <template v-else-if="dialogMode === 'unknown'">
          <p class="modal-desc">网络中断导致创建结果未能即时确认。系统已为你刷新密钥列表；如列表中已出现但未取回明文，请将其吊销后重新创建。</p>
          <div class="dialog-actions">
            <button type="button" class="btn primary" @click="closeModal">查看密钥列表</button>
          </div>
        </template>

        <template v-else>
          <p v-if="dialogMode === 'revoke'" class="modal-desc">
            吊销后，使用「<strong>{{ actionTarget?.label }}</strong>」（<code>{{ actionTarget ? formatCredentialMask(actionTarget) : '' }}</code>）的所有外部客户端将立即无法调用 Studio MCP。已生成的项目与资产不受影响。
          </p>
          <p v-else-if="dialogMode === 'delete'" class="modal-desc">
            从列表中永久移除「<strong>{{ actionTarget?.label }}</strong>」的失效历史记录。此操作不可恢复。
          </p>
          <p v-else class="modal-desc">
            将从列表中永久删除当前全部 <strong>{{ inactiveItems.length }}</strong> 条已过期或已吊销的历史密钥记录。有效密钥不受影响。
          </p>
          <p v-if="error" class="modal-error" role="alert">{{ error }}</p>
          <div class="dialog-actions">
            <button type="button" class="btn" :disabled="busy" @click="closeModal">取消</button>
            <button type="button" class="btn danger-solid" :disabled="busy" @click="confirmAction">
              {{
                busy
                  ? '正在执行…'
                  : dialogMode === 'revoke'
                    ? '确认吊销'
                    : dialogMode === 'delete'
                      ? '确认删除'
                      : '确认清空'
              }}
            </button>
          </div>
        </template>
      </dialog>
    </Teleport>
  </div>
</template>

<style scoped>
.tab-stack { display: flex; flex-direction: column; gap: 20px; }
.tabular { font-variant-numeric: tabular-nums; font-feature-settings: "tnum" 1; }
.card { border-radius: 13px; background: var(--shell-panel); box-shadow: var(--vf-shadow-card); overflow: hidden; }
.card-head { padding: 16px 22px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; }
.card-head-copy h2 { margin: 0; font-size: 15px; font-weight: 650; }
.card-head-copy p { margin: 3px 0 0; font-size: 12.5px; color: var(--muted); }
.head-actions { display: flex; gap: 8px; align-items: center; }
.card-body { padding: 20px 22px; }
.card-foot { padding: 12px 22px; border-top: 0.5px solid var(--line, var(--vf-hairline-outer)); font-size: 12px; color: var(--muted); display: flex; justify-content: space-between; gap: 12px; flex-wrap: wrap; }

.endpoint-grid { display: grid; grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr); gap: 14px; }
.endpoint-box { padding: 13px 15px; border-radius: 10px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-outer); display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.endpoint-box small { display: block; font-size: 11.5px; color: var(--muted); margin-bottom: 3px; }
.endpoint-box code { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; font-size: 12.5px; font-weight: 600; color: var(--ink); overflow-wrap: anywhere; }

.snippet-bar { margin-top: 14px; border-radius: 10px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-outer); overflow: hidden; }
.snippet-head { padding: 8px 14px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); display: flex; justify-content: space-between; align-items: center; gap: 10px; }
.snippet-tabs { display: flex; gap: 6px; }
.snippet-tab { padding: 4px 10px; border-radius: 5px; font-size: 11.5px; font-weight: 550; color: var(--muted); }
.snippet-tab.active { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); font-weight: 650; }
.snippet-pre { margin: 0; padding: 12px 14px; font: 12px/1.55 ui-monospace, SFMono-Regular, Consolas, monospace; color: var(--ink); overflow-x: auto; }

.secret-reveal-card { padding: 16px 20px; border-radius: 12px; background: var(--selected, rgba(8, 126, 96, .09)); box-shadow: inset 0 0 0 1px rgba(8, 126, 96, .35), var(--vf-shadow-card); }
.secret-reveal-head { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; }
.secret-reveal-head strong { font-size: 14px; color: var(--accent); display: block; margin-bottom: 2px; }
.secret-reveal-head small { font-size: 12px; color: var(--muted); }
.secret-value-row { margin-top: 12px; display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.secret-value-row code { flex: 1; min-width: 240px; padding: 9px 12px; border-radius: 8px; background: var(--panel); border: 1px solid var(--line-strong, var(--vf-hairline-outer)); font: 600 12.5px/1.4 ui-monospace, SFMono-Regular, Consolas, monospace; user-select: all; overflow-wrap: anywhere; }

.toolbar { display: flex; justify-content: space-between; align-items: center; gap: 12px; flex-wrap: wrap; margin-bottom: 14px; }
.toolbar-right { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.segmented { display: inline-flex; gap: 3px; padding: 3px; border-radius: 8px; background: var(--shell-button); border: 0.5px solid var(--vf-hairline-outer); }
.seg-btn { padding: 5px 12px; border-radius: 6px; font-size: 12px; font-weight: 550; color: var(--muted); }
.seg-btn[aria-selected="true"] { background: var(--panel); color: var(--ink); font-weight: 650; box-shadow: var(--vf-shadow-card); }
.search-input { width: 220px; padding: 6.5px 11px; border-radius: 7px; border: 1px solid var(--line-strong, var(--vf-hairline-outer)); background: var(--panel); color: var(--ink); font-size: 12.5px; }

.table-wrap { overflow-x: auto; border-radius: 10px; border: 0.5px solid var(--vf-hairline-outer); background: var(--panel); }
.data-table { width: 100%; border-collapse: collapse; font-size: 12.5px; text-align: left; }
.data-table th { padding: 10px 14px; font-size: 11.5px; font-weight: 650; color: var(--muted); border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); white-space: nowrap; }
.data-table td { padding: 12px 14px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); vertical-align: middle; }
.data-table tbody tr:last-child td { border-bottom: 0; }
.cell-name strong { font-weight: 620; color: var(--ink); overflow-wrap: anywhere; }
.muted-cell { color: var(--muted); white-space: nowrap; }
.mask-pill { padding: 2.5px 7px; border-radius: 5px; background: var(--shell-button); font: 12px/1.4 ui-monospace, SFMono-Regular, Consolas, monospace; white-space: nowrap; }
.badge { display: inline-flex; align-items: center; padding: 2.5px 8.5px; border-radius: 999px; font-size: 11.5px; font-weight: 600; white-space: nowrap; }
.badge.active { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.badge.expired { background: var(--amber-soft, rgba(181, 128, 50, .13)); color: var(--amber, #b58032); }
.badge.revoked { background: var(--shell-button); color: var(--muted); }
.col-actions { text-align: right !important; white-space: nowrap; }
.row-actions { display: inline-flex; gap: 6px; justify-content: flex-end; }

.empty-box { padding: 28px 20px; border-radius: 10px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-outer); text-align: center; }
.empty-box strong { display: block; font-size: 13.5px; margin-bottom: 5px; }
.empty-box p { margin: 0; font-size: 12.5px; color: var(--muted); }

.feedback-banner { margin: 0 0 14px; padding: 10px 14px; border-radius: 9px; font-size: 12.5px; background: var(--shell-button); color: var(--ink); }
.feedback-banner.ok { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.feedback-banner.error { background: var(--danger-soft, rgba(201, 87, 67, .12)); color: var(--danger, #c95743); }

.btn { border: 1px solid var(--line-strong, var(--vf-hairline-outer)); border-radius: 7px; padding: 7px 14px; font-size: 12.5px; font-weight: 550; background: transparent; color: var(--ink); white-space: nowrap; }
.btn.small { padding: 4.5px 10px; font-size: 12px; }
.btn:hover:not(:disabled) { background: var(--shell-button); }
.btn.primary { background: var(--accent); color: var(--button-ink, #fff); border-color: var(--accent); }
.btn.danger { color: var(--danger, #c95743); border-color: var(--danger, #c95743); }
.btn.danger-solid { background: var(--danger, #c95743); color: #fff; border-color: var(--danger, #c95743); }
.btn:disabled { opacity: 0.55; cursor: not-allowed; }

.modal-dialog { box-sizing: border-box; width: min(480px, calc(100vw - 32px)); padding: 24px 26px; border: 0; border-radius: 14px; background: var(--panel); color: var(--ink); box-shadow: var(--vf-shadow-modal, var(--vf-shadow-popover)); }
.modal-dialog::backdrop { background: rgba(17, 19, 16, .36); backdrop-filter: blur(3px); }
.dialog-head { display: flex; justify-content: space-between; align-items: center; gap: 16px; margin-bottom: 12px; }
.dialog-head h2 { margin: 0; font-size: 18px; font-weight: 650; }
.modal-desc { margin: 0 0 14px; font-size: 13px; line-height: 1.65; color: var(--muted); }
.modal-field { margin-bottom: 14px; }
.modal-field label { display: block; font-size: 12.5px; font-weight: 600; margin-bottom: 6px; }
.modal-field input, .modal-field select { box-sizing: border-box; width: 100%; padding: 9px 11px; border-radius: 7.5px; border: 1px solid var(--line-strong, var(--vf-hairline-outer)); background: var(--subtle, var(--panel)); color: var(--ink); font-size: 13px; }
.modal-error { margin: 8px 0 0; font-size: 12.5px; color: var(--danger, #c95743); }
.dialog-actions { display: flex; justify-content: flex-end; gap: 10px; margin-top: 20px; }

@media (max-width: 900px) {
  .endpoint-grid { grid-template-columns: 1fr; }
}
</style>
