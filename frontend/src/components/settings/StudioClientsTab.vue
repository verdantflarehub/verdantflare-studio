<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useHostStore } from '../../platform/hostStore'
import {
  MCPCredentialError,
  createMCPCredentialsClient,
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
const copyingId = ref('')
const copiedId = ref('')

const searchQuery = ref('')
const showExamples = ref(false)
const snippetKind = ref<'json' | 'curl'>('json')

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

const mcpEndpointUrl = computed(() => `${window.location.origin}/mcp`)
const authHeaderTemplate = 'Authorization: Bearer <你的 MCP Key>'

const exampleSnippet = computed(() => {
  if (snippetKind.value === 'json') {
    return JSON.stringify(
      {
        mcpServers: {
          'verdantflare-studio': {
            type: 'streamable-http',
            url: mcpEndpointUrl.value,
            headers: {
              Authorization: 'Bearer <你的 MCP Key>',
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

const filteredItems = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return items.value
  return items.value.filter(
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
  items.value = []
  loading.value = false
  busy.value = false
  copyingId.value = ''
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
  wipeManualSecret()
  draftLabel.value = ''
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

async function writeSecretToClipboardOrFallback(credentialId: string, label: string, secret: string, prefixNotice: string) {
  try {
    await navigator.clipboard.writeText(secret)
    markCopied(credentialId)
    notice.value = prefixNotice
  } catch {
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
    const result = await api.createGeneric(cleanLabel, draftTTL.value, creationKey.value, signal)
    if (current !== epoch) return
    busy.value = false
    closeModal()
    await loadAll(true)
    if (current !== epoch && !items.value.length) return
    if (result.created && result.secret) {
      await writeSecretToClipboardOrFallback(
        result.credential.credential_id,
        result.credential.label,
        result.secret,
        `已创建并复制密钥「${result.credential.label}」到剪贴板；后续也可随时在列表中点击「复制 Key」。`,
      )
    } else if (result.credential.deleted_at || result.credential.revoked_at) {
      notice.value = '该创建请求对应已失效的历史记录，未重复签发新密钥。'
    } else {
      notice.value = '该创建请求已处理，可直接在列表中点击「复制 Key」获取。'
    }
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
    notice.value = `密钥「${target.label}」已吊销并从有效列表移除，使用该 Key 的客户端已立即无法调用 MCP。`
    await loadAll(true)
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

    <section class="card" aria-labelledby="mcp-keys-table-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="mcp-keys-table-heading">MCP 访问密钥 (Keys)</h2>
          <p>管理个人名下的有效通用 MCP 访问密钥；支持随时一键复制 Key 明文或吊销停用。</p>
        </div>
        <div class="head-actions">
          <input
            v-if="canManage"
            v-model="searchQuery"
            type="search"
            class="search-input"
            placeholder="搜索名称或 Key 掩码…"
            aria-label="搜索 MCP Key"
          />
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
          <p v-if="error && !dialog?.open" class="feedback-banner error" role="alert">{{ error }}</p>
          <p v-if="notice && !dialog?.open" class="feedback-banner ok" role="status">{{ notice }}</p>

          <div v-if="loading && !items.length" class="empty-box" role="status">正在读取 MCP 访问密钥…</div>
          <div v-else-if="!filteredItems.length" class="empty-box">
            <strong>{{ searchQuery.trim() ? '没有匹配的密钥记录' : '当前没有有效的 MCP 访问密钥' }}</strong>
            <p>
              {{
                searchQuery.trim()
                  ? '请检查搜索关键词或清空搜索条件。'
                  : '点击右上角「+ 创建 Key」签发一把通用访问密钥，随时复制填入任意 MCP 客户端即可调用。'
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
                  <th class="col-actions">操作</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in filteredItems" :key="item.credential_id" :data-credential-id="item.credential_id">
                  <td class="cell-name">
                    <strong>{{ item.label }}</strong>
                  </td>
                  <td>
                    <code class="mask-pill tabular">{{ formatCredentialMask(item) }}</code>
                  </td>
                  <td class="tabular muted-cell">{{ formatDateTime(item.created_at) }}</td>
                  <td class="tabular muted-cell">{{ formatDateTime(item.expires_at) }}</td>
                  <td class="tabular muted-cell">{{ formatDateTime(item.last_used_at) }}</td>
                  <td class="col-actions">
                    <div class="row-actions">
                      <button
                        v-if="item.can_copy"
                        type="button"
                        class="btn small"
                        :class="{ copied: copiedId === item.credential_id }"
                        :disabled="busy || copyingId === item.credential_id"
                        data-action="copy-mcp-key"
                        @click="copyKeySecret(item)"
                      >
                        {{
                          copyingId === item.credential_id
                            ? '读取中…'
                            : copiedId === item.credential_id
                              ? '已复制 ✓'
                              : '复制 Key'
                        }}
                      </button>
                      <button
                        v-else
                        type="button"
                        class="btn small"
                        disabled
                        data-action="legacy-no-copy"
                        title="旧版仅保存不可逆摘要；如需随时复制，请吊销后重新创建"
                      >
                        旧版不可复制
                      </button>
                      <button
                        type="button"
                        class="btn small danger"
                        :disabled="busy"
                        data-action="revoke-mcp-key"
                        @click="openRevokeModal(item)"
                      >
                        吊销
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
        <span class="tabular">有效配额：{{ items.length }} / 20 把</span>
        <span>「最近调用」记录真实 MCP 业务鉴权时间（60 秒节流更新）；点击「复制 Key」或「吊销」均不会改写最近调用时间。</span>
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
                manualCopy: '手动复制 MCP 密钥',
                unknown: '请核对密钥列表',
              }[dialogMode]
            }}
          </h2>
          <button type="button" class="btn small" aria-label="关闭" @click="closeModal">关闭</button>
        </div>

        <form v-if="dialogMode === 'create'" @submit.prevent="submitCreate">
          <p class="modal-desc">签发通用 MCP 访问密钥，继承你当前账号在 Studio 中的业务权限；签发后可随时在有效列表中点击「复制 Key」。</p>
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

        <template v-else-if="dialogMode === 'manualCopy'">
          <p class="modal-desc">
            当前浏览器环境阻止了自动剪贴板写入，请全选复制下方「<strong>{{ manualCopyLabel }}</strong>」的明文 Key（关闭弹窗、切换标签页或退出登录将立即清空）：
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
          <p class="modal-desc">网络中断导致创建结果未能即时确认，系统已刷新有效密钥列表；如已签发成功，可直接点击该行「复制 Key」。</p>
          <div class="dialog-actions">
            <button type="button" class="btn primary" @click="closeModal">查看密钥列表</button>
          </div>
        </template>

        <template v-else>
          <p class="modal-desc">
            吊销后，使用「<strong>{{ actionTarget?.label }}</strong>」（<code>{{ actionTarget ? formatCredentialMask(actionTarget) : '' }}</code>）的所有外部客户端将立即无法调用 Studio MCP，且该密钥将从有效列表中移除。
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
.tab-stack { display: flex; flex-direction: column; gap: 20px; }
.tabular { font-variant-numeric: tabular-nums; font-feature-settings: "tnum" 1; }
.card { border-radius: 13px; background: var(--shell-panel); box-shadow: var(--vf-shadow-card); overflow: hidden; }
.card-head { padding: 16px 22px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; }
.card-head-copy h2 { margin: 0; font-size: 15px; font-weight: 650; }
.card-head-copy p { margin: 3px 0 0; font-size: 12.5px; color: var(--muted); }
.head-actions { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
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

.search-input { width: 220px; padding: 6.5px 11px; border-radius: 7px; border: 1px solid var(--line-strong, var(--vf-hairline-outer)); background: var(--panel); color: var(--ink); font-size: 12.5px; }

.table-wrap { overflow-x: auto; border-radius: 10px; border: 0.5px solid var(--vf-hairline-outer); background: var(--panel); }
.data-table { width: 100%; border-collapse: collapse; font-size: 12.5px; text-align: left; }
.data-table th { padding: 10px 14px; font-size: 11.5px; font-weight: 650; color: var(--muted); border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); white-space: nowrap; }
.data-table td { padding: 12px 14px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); vertical-align: middle; }
.data-table tbody tr:last-child td { border-bottom: 0; }
.cell-name strong { font-weight: 620; color: var(--ink); overflow-wrap: anywhere; }
.muted-cell { color: var(--muted); white-space: nowrap; }
.mask-pill { padding: 2.5px 7px; border-radius: 5px; background: var(--shell-button); font: 12px/1.4 ui-monospace, SFMono-Regular, Consolas, monospace; white-space: nowrap; }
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
.btn.copied { color: var(--accent); border-color: var(--accent); background: var(--selected, rgba(8, 126, 96, .10)); }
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
