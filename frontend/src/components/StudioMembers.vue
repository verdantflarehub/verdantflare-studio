<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useHostStore } from '../platform/hostStore'
import { createLocalMembersClient, LocalMemberError } from '../platform/localMembers'
import type { LocalMember } from '../platform/localMembers'

interface MemberRow {
  user_id: string
  username: string
  role: 'admin' | 'member'
  status: LocalMember['status']
  isSelf: boolean
  activation_expires_at?: string
  raw?: LocalMember
}

const host = useHostStore()
const api = createLocalMembersClient()

const isWeb = new URLSearchParams(window.location.search).get('host') !== 'desktop'
const allowed = computed(() => isWeb && host.connected && host.identity.roles?.includes('admin') === true)

const items = ref<readonly LocalMember[]>([])
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const statusFilter = ref<'all' | 'active' | 'pending' | 'disabled'>('all')
const searchQuery = ref('')

const dialog = ref<HTMLDialogElement>()
const mode = ref<'create' | 'secret' | 'reissue' | 'disable' | 'unknown'>('create')
const name = ref('')
const secret = ref('')
const target = ref<LocalMember>()
const creationKey = ref('')
const opener = ref<HTMLElement>()

let epoch = 0
let controller = new AbortController()
let disposed = false

const labels: Record<LocalMember['status'], string> = {
  pending: '待激活',
  expired: '激活码已过期',
  active: '正常在用',
  disabled: '已停用',
}

const invitation = computed(() =>
  secret.value && target.value
    ? `Studio 地址：${window.location.origin}/\n用户名：${target.value.username}\n激活码：${secret.value}`
    : '',
)

const allRows = computed<readonly MemberRow[]>(() => {
  const rows: MemberRow[] = []
  const selfId = host.identity.user_id || ''
  const selfUsername = host.identity.username || ''
  const hasSelfInLocal = selfId !== '' && items.value.some(m => m.user_id === selfId)
  if (allowed.value && selfId && selfUsername && !hasSelfInLocal) {
    rows.push({
      user_id: selfId,
      username: selfUsername,
      role: 'admin',
      status: 'active',
      isSelf: true,
    })
  }
  for (const m of items.value) {
    const isSelf = selfId !== '' && m.user_id === selfId
    rows.push({
      user_id: m.user_id,
      username: m.username,
      role: isSelf ? 'admin' : 'member',
      status: m.status,
      isSelf,
      activation_expires_at: m.activation_expires_at,
      raw: m,
    })
  }
  return rows
})

const summaryCounts = computed(() => {
  let active = 0
  let pending = 0
  let disabled = 0
  for (const r of allRows.value) {
    if (r.status === 'active') active++
    else if (r.status === 'pending' || r.status === 'expired') pending++
    else if (r.status === 'disabled') disabled++
  }
  return { total: allRows.value.length, active, pending, disabled }
})

const filteredRows = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  return allRows.value.filter(row => {
    if (statusFilter.value === 'active' && row.status !== 'active') return false
    if (statusFilter.value === 'pending' && row.status !== 'pending' && row.status !== 'expired') return false
    if (statusFilter.value === 'disabled' && row.status !== 'disabled') return false
    if (q && !row.username.toLowerCase().includes(q)) return false
    return true
  })
})

function failure(e: unknown) {
  return e instanceof LocalMemberError
    ? {
        login: '请重新登录 Studio。',
        denied: '当前账号不能管理成员（或不能停用本人账号）。',
        conflict:
          mode.value === 'create'
            ? '该用户名不可用，或请求结果已变化。请先查看成员列表。'
            : '成员状态已变化，已为你刷新列表，请核对后重试。',
        activation: '激活信息无效。',
        invalid: '请检查用户名格式（3–64 位字母数字及 _.@-，以字母或数字开头）。',
        unavailable: '暂时无法确认操作结果，请先重新读取成员列表。',
      }[e.code]
    : '暂时无法连接，请先重新读取成员列表。'
}

function clearSecret() {
  secret.value = ''
  const box = document.getElementById('member-invitation') as HTMLTextAreaElement | null
  if (box) box.value = ''
}

function onClose() {
  const uncertain = busy.value
  epoch++
  controller.abort()
  controller = new AbortController()
  busy.value = false
  loading.value = false
  clearSecret()
  target.value = undefined
  creationKey.value = ''
  error.value = ''
  if (uncertain) notice.value = '操作结果需要核对，请查看成员列表；未取回的激活码可重新生成。'
  opener.value?.focus()
  if (allowed.value && !disposed) void loadAll(true)
}

function close() {
  clearSecret()
  dialog.value?.close()
}

async function loadAll(preserveNotice = false) {
  if (!allowed.value || document.hidden || disposed) return
  const current = ++epoch
  controller.abort()
  controller = new AbortController()
  const signal = controller.signal
  loading.value = true
  error.value = ''
  if (!preserveNotice) notice.value = ''
  try {
    const collected: LocalMember[] = []
    let cursor = ''
    for (let pageIdx = 0; pageIdx < 40; pageIdx++) {
      const page = await api.list(signal, cursor)
      if (current !== epoch) return
      collected.push(...page.items)
      if (!page.next) break
      cursor = page.next
    }
    if (current !== epoch) return
    items.value = Object.freeze(collected)
  } catch (e) {
    if (current === epoch && !signal.aborted) error.value = failure(e)
  } finally {
    if (current === epoch) loading.value = false
  }
}

function begin(kind: 'create' | 'reissue' | 'disable', event: Event, m?: LocalMember) {
  if (!allowed.value || busy.value) return
  opener.value = event.currentTarget as HTMLElement
  clearSecret()
  target.value = m
  mode.value = kind
  name.value = ''
  error.value = ''
  notice.value = ''
  creationKey.value = crypto.randomUUID()
  dialog.value?.showModal()
}

async function save() {
  if (busy.value || !allowed.value) return
  const current = epoch
  const signal = controller.signal
  busy.value = true
  error.value = ''
  try {
    const result =
      mode.value === 'create'
        ? await api.create(name.value.trim().toLowerCase(), creationKey.value, signal)
        : await api.update(target.value!, mode.value === 'reissue' ? 'activation' : 'disable', signal)
    if (current !== epoch || document.hidden || !dialog.value?.open) return
    target.value = result.member
    if (result.activation_code) {
      secret.value = result.activation_code
      mode.value = 'secret'
    } else if (mode.value === 'disable') {
      busy.value = false
      close()
      notice.value = '成员已停用，其本工作区会话与 MCP 访问密钥均已失效。'
    } else {
      mode.value = 'unknown'
      notice.value = '账号已添加，激活码未取回。请在列表中明确生成新激活码。'
    }
    await loadAll(true)
  } catch (e) {
    if (current === epoch && !signal.aborted) {
      error.value = failure(e)
      if (!(e instanceof LocalMemberError) || e.code === 'unavailable') {
        mode.value = 'unknown'
        await loadAll(true)
      } else if (e.code === 'conflict') {
        await loadAll(true)
      }
    }
  } finally {
    if (current === epoch) busy.value = false
  }
}

async function copy() {
  const current = epoch
  try {
    await navigator.clipboard.writeText(invitation.value)
    if (current === epoch && secret.value) notice.value = '已复制激活信息，请通过团队私密渠道交给成员。'
  } catch {
    if (current === epoch) notice.value = '复制未成功，请在上方文本框中手动选择复制。'
  }
}

function reset() {
  epoch++
  controller.abort()
  controller = new AbortController()
  clearSecret()
  dialog.value?.close()
  items.value = []
  busy.value = false
  loading.value = false
  error.value = ''
  notice.value = ''
  target.value = undefined
  creationKey.value = ''
}

async function hidden() {
  if (document.hidden) {
    clearSecret()
    if (mode.value === 'secret') dialog.value?.close()
  } else if (allowed.value) {
    await host.fetchSession(() => false)
    if (allowed.value) void loadAll(true)
  }
}

function rowNote(row: MemberRow): string {
  if (row.isSelf) return '当前登录的组织管理员账号'
  if (row.status === 'pending' && row.activation_expires_at) {
    return `一次性激活码于 ${new Date(row.activation_expires_at).toLocaleString('zh-CN')} 到期`
  }
  if (row.status === 'expired') return '原激活码已过期，需重新生成 24 小时激活码'
  if (row.status === 'disabled') return '已停用，工作区会话与 MCP Key 均已撤销'
  return '已完成首次激活并设置本地密码'
}

watch(
  () => [host.identity.user_id, host.identity.organization_id, host.identity.session_id, host.connected, allowed.value].join(':'),
  () => {
    reset()
    if (allowed.value) void loadAll()
  },
)

onMounted(() => {
  if (allowed.value) void loadAll()
  document.addEventListener('visibilitychange', hidden)
})

onBeforeUnmount(() => {
  disposed = true
  reset()
  document.removeEventListener('visibilitychange', hidden)
})
</script>

<template>
  <div v-if="allowed" class="tab-stack" aria-label="团队成员管理">
    <div class="metrics-grid">
      <div class="metric-card">
        <small>正常在用成员</small>
        <strong class="tabular accent">{{ summaryCounts.active }}</strong>
      </div>
      <div class="metric-card">
        <small>待激活／需重发激活码</small>
        <strong class="tabular amber">{{ summaryCounts.pending }}</strong>
      </div>
      <div class="metric-card">
        <small>已停用账号</small>
        <strong class="tabular muted">{{ summaryCounts.disabled }}</strong>
      </div>
    </div>

    <section class="card" aria-labelledby="members-table-heading">
      <div class="card-head">
        <div class="card-head-copy">
          <h2 id="members-table-heading">本地工作区团队成员</h2>
          <p>添加本工作区本地成员并签发 24 小时一次性激活码，由成员自行设置登录密码；停用成员将即时吊销其会话与全部 MCP Key。</p>
        </div>
        <div class="head-actions">
          <button type="button" class="btn" :disabled="loading || busy" @click="loadAll()">
            {{ loading ? '读取中…' : '刷新' }}
          </button>
          <button id="add-member-btn" type="button" class="btn primary" :disabled="busy" @click="begin('create', $event)">
            + 添加成员
          </button>
        </div>
      </div>

      <div class="card-body">
        <div class="toolbar">
          <div class="segmented" role="tablist" aria-label="成员状态筛选">
            <button
              type="button"
              role="tab"
              class="seg-btn tabular"
              :aria-selected="statusFilter === 'all'"
              @click="statusFilter = 'all'"
            >
              全部 ({{ summaryCounts.total }})
            </button>
            <button
              type="button"
              role="tab"
              class="seg-btn tabular"
              :aria-selected="statusFilter === 'active'"
              @click="statusFilter = 'active'"
            >
              正常在用 ({{ summaryCounts.active }})
            </button>
            <button
              type="button"
              role="tab"
              class="seg-btn tabular"
              :aria-selected="statusFilter === 'pending'"
              @click="statusFilter = 'pending'"
            >
              待激活 ({{ summaryCounts.pending }})
            </button>
            <button
              type="button"
              role="tab"
              class="seg-btn tabular"
              :aria-selected="statusFilter === 'disabled'"
              @click="statusFilter = 'disabled'"
            >
              已停用 ({{ summaryCounts.disabled }})
            </button>
          </div>
          <input
            v-model="searchQuery"
            type="search"
            class="search-input"
            placeholder="搜索成员用户名…"
            aria-label="搜索成员用户名"
          />
        </div>

        <div v-if="error && !dialog?.open" class="feedback-banner error" role="alert">
          <span>{{ error }}</span>
          <button type="button" class="btn small" @click="loadAll()">重新读取</button>
        </div>
        <p v-if="notice && !dialog?.open" class="feedback-banner ok" role="status">{{ notice }}</p>

        <div v-if="loading && !items.length" class="empty-box" role="status">正在读取工作区成员列表…</div>
        <div v-else-if="!filteredRows.length" class="empty-box">
          <strong>没有匹配的成员记录</strong>
          <p>可切换状态筛选或点击右上角「+ 添加成员」邀请新成员加入本工作区。</p>
        </div>
        <div v-else class="table-wrap">
          <table class="data-table" aria-label="团队成员数据表">
            <thead>
              <tr>
                <th>成员</th>
                <th>角色</th>
                <th>状态</th>
                <th>说明</th>
                <th class="col-actions">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in filteredRows" :key="row.user_id">
                <td>
                  <div class="member-cell">
                    <span class="member-avatar">{{ row.username.slice(0, 2).toUpperCase() }}</span>
                    <div>
                      <strong>{{ row.username }}</strong>
                      <span v-if="row.isSelf" class="self-pill">当前账号</span>
                    </div>
                  </div>
                </td>
                <td>{{ row.role === 'admin' ? '管理员' : '普通成员' }}</td>
                <td>
                  <span class="badge" :class="row.status">{{ labels[row.status] }}</span>
                </td>
                <td class="muted-cell">{{ rowNote(row) }}</td>
                <td class="col-actions">
                  <span v-if="row.isSelf" class="self-lock">不可停用本人</span>
                  <div v-else-if="row.raw" class="row-actions">
                    <button
                      v-if="row.status === 'pending' || row.status === 'expired'"
                      type="button"
                      class="btn small"
                      :disabled="busy"
                      @click="begin('reissue', $event, row.raw)"
                    >
                      生成新激活码
                    </button>
                    <button
                      v-if="row.status !== 'disabled'"
                      type="button"
                      class="btn small danger"
                      :disabled="busy"
                      @click="begin('disable', $event, row.raw)"
                    >
                      停用
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </section>

    <Teleport to="body">
      <dialog
        ref="dialog"
        class="members-dialog"
        aria-labelledby="member-dialog-title"
        @close="onClose"
        @cancel="clearSecret"
      >
        <div class="dialog-head">
          <h2 id="member-dialog-title">
            {{
              {
                create: '添加团队成员',
                secret: '把激活信息交给成员',
                reissue: '生成新激活码？',
                disable: '停用成员？',
                unknown: '请先核对成员列表',
              }[mode]
            }}
          </h2>
          <button type="button" class="btn small" aria-label="关闭" @click="close">关闭</button>
        </div>

        <form v-if="mode === 'create'" @submit.prevent="save">
          <label for="member-username">用户名</label>
          <input
            id="member-username"
            v-model="name"
            autocomplete="off"
            minlength="3"
            maxlength="64"
            pattern="[a-zA-Z0-9][a-zA-Z0-9_.@-]{2,63}"
            required
            placeholder="例如 team-member"
            :disabled="busy"
          />
          <p>成员将用此用户名登录当前 Studio，首次登录时凭一次性激活码自行设置密码。</p>
          <p v-if="error" class="error-text" role="alert">{{ error }}</p>
          <div class="actions">
            <button class="btn" type="button" :disabled="busy" @click="close">取消</button>
            <button class="btn primary" type="submit" :disabled="busy">
              {{ busy ? '正在添加…' : '添加并生成激活码' }}
            </button>
          </div>
        </form>

        <template v-else-if="mode === 'secret'">
          <p>请通过团队私密渠道交给 <strong>{{ target?.username }}</strong>。激活码有效期为 24 小时，只能使用一次，关闭后不再显示。</p>
          <label for="member-invitation">激活信息</label>
          <textarea
            id="member-invitation"
            :value="invitation"
            readonly
            autocomplete="off"
            spellcheck="false"
            rows="4"
          />
          <p>成员打开 Studio，点击登录框底部“首次使用？激活账号”，即可设置自己的密码。</p>
          <p v-if="notice" role="status" class="ok-text">{{ notice }}</p>
          <div class="actions">
            <button type="button" class="btn" @click="copy">复制激活信息</button>
            <button type="button" class="btn primary" @click="close">我已保存</button>
          </div>
        </template>

        <template v-else-if="mode === 'unknown'">
          <p>操作结果需要核对。请先查看成员列表，已添加但未取回的激活码可由你明确重新生成，不要重复添加账号。</p>
          <div class="actions">
            <button type="button" class="btn primary" @click="close(); loadAll()">查看成员列表</button>
          </div>
        </template>

        <template v-else>
          <p v-if="mode === 'reissue'">
            <strong>{{ target?.username }}</strong> 的旧激活码会立即失效，新激活码有效期为 24 小时。
          </p>
          <p v-else>
            <strong>{{ target?.username }}</strong> 将无法继续登录本工作区，其浏览器会话与全部 MCP 访问密钥也会立即失效。已有项目和成果会保留。
          </p>
          <p v-if="error" class="error-text" role="alert">{{ error }}</p>
          <div class="actions">
            <button type="button" class="btn" :disabled="busy" @click="close">取消</button>
            <button
              type="button"
              class="btn"
              :class="mode === 'disable' ? 'danger-solid' : 'primary'"
              :disabled="busy"
              @click="save"
            >
              {{ busy ? '正在提交…' : mode === 'reissue' ? '生成新激活码' : '确认停用成员' }}
            </button>
          </div>
        </template>
      </dialog>
    </Teleport>
  </div>
</template>

<style scoped>
.tab-stack { display: flex; flex-direction: column; gap: 18px; }
.tabular { font-variant-numeric: tabular-nums; font-feature-settings: "tnum" 1; }
.metrics-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; }
.metric-card { padding: 15px 18px; border-radius: 12px; background: var(--shell-panel); box-shadow: var(--vf-shadow-card); }
.metric-card small { display: block; font-size: 12px; color: var(--muted); margin-bottom: 6px; }
.metric-card strong { font-size: 24px; font-weight: 680; line-height: 1.1; }
.metric-card strong.accent { color: var(--accent); }
.metric-card strong.amber { color: var(--amber, #b58032); }
.metric-card strong.muted { color: var(--muted); }

.card { border-radius: 13px; background: var(--shell-panel); box-shadow: var(--vf-shadow-card); overflow: hidden; }
.card-head { padding: 16px 22px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; }
.card-head-copy h2 { margin: 0; font-size: 15px; font-weight: 650; }
.card-head-copy p { margin: 3px 0 0; font-size: 12.5px; color: var(--muted); }
.head-actions { display: flex; gap: 8px; align-items: center; }
.card-body { padding: 20px 22px; }

.toolbar { display: flex; justify-content: space-between; align-items: center; gap: 12px; flex-wrap: wrap; margin-bottom: 14px; }
.segmented { display: inline-flex; gap: 3px; padding: 3px; border-radius: 8px; background: var(--shell-button); border: 0.5px solid var(--vf-hairline-outer); flex-wrap: wrap; }
.seg-btn { padding: 5px 11px; border-radius: 6px; font-size: 12px; font-weight: 550; color: var(--muted); }
.seg-btn[aria-selected="true"] { background: var(--panel); color: var(--ink); font-weight: 650; box-shadow: var(--vf-shadow-card); }
.search-input { width: 220px; padding: 6.5px 11px; border-radius: 7px; border: 1px solid var(--line-strong, var(--vf-hairline-outer)); background: var(--panel); color: var(--ink); font-size: 12.5px; }

.table-wrap { overflow-x: auto; border-radius: 10px; border: 0.5px solid var(--vf-hairline-outer); background: var(--panel); }
.data-table { width: 100%; border-collapse: collapse; font-size: 12.5px; text-align: left; }
.data-table th { padding: 10px 14px; font-size: 11.5px; font-weight: 650; color: var(--muted); border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); white-space: nowrap; }
.data-table td { padding: 12px 14px; border-bottom: 0.5px solid var(--line, var(--vf-hairline-outer)); vertical-align: middle; }
.data-table tbody tr:last-child td { border-bottom: 0; }

.member-cell { display: flex; align-items: center; gap: 10px; }
.member-avatar { width: 28px; height: 28px; border-radius: 50%; background: var(--shell-button); display: grid; place-items: center; font-size: 11.5px; font-weight: 650; color: var(--ink); flex: none; }
.self-pill { margin-left: 7px; padding: 1.5px 6.5px; border-radius: 999px; font-size: 10.5px; font-weight: 600; background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.self-lock { font-size: 11.5px; color: var(--muted); }
.muted-cell { color: var(--muted); }

.badge { display: inline-flex; align-items: center; padding: 2.5px 8.5px; border-radius: 999px; font-size: 11.5px; font-weight: 600; white-space: nowrap; }
.badge.active { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.badge.pending, .badge.expired { background: var(--amber-soft, rgba(181, 128, 50, .13)); color: var(--amber, #b58032); }
.badge.disabled { background: var(--shell-button); color: var(--muted); }

.col-actions { text-align: right !important; white-space: nowrap; }
.row-actions { display: inline-flex; gap: 6px; justify-content: flex-end; }
.empty-box { padding: 28px 20px; border-radius: 10px; background: var(--panel); box-shadow: inset 0 0 0 0.5px var(--vf-hairline-outer); text-align: center; }
.empty-box strong { display: block; font-size: 13.5px; margin-bottom: 4px; }
.empty-box p { margin: 0; font-size: 12.5px; color: var(--muted); }

.feedback-banner { margin: 0 0 14px; padding: 10px 14px; border-radius: 9px; font-size: 12.5px; background: var(--shell-button); color: var(--ink); display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.feedback-banner.ok { background: var(--selected, rgba(8, 126, 96, .10)); color: var(--accent); }
.feedback-banner.error { background: var(--danger-soft, rgba(201, 87, 67, .12)); color: var(--danger, #c95743); }

.members-dialog { box-sizing: border-box; width: min(500px, calc(100vw - 32px)); padding: 26px; border: 0; border-radius: 14px; background: var(--panel); color: var(--ink); box-shadow: var(--vf-shadow-modal, var(--vf-shadow-popover)); }
.members-dialog::backdrop { background: rgba(17, 19, 16, .36); backdrop-filter: blur(3px); }
.dialog-head { display: flex; justify-content: space-between; align-items: center; gap: 16px; margin-bottom: 14px; }
.dialog-head h2 { font-size: 18.5px; margin: 0; }
.members-dialog p { font-size: 13px; color: var(--muted); line-height: 1.65; margin: 8px 0; }
.members-dialog label { display: block; font-size: 12.5px; font-weight: 600; margin: 14px 0 6px; }
.members-dialog input, .members-dialog textarea { box-sizing: border-box; width: 100%; padding: 10px; border: 1px solid var(--line-strong, var(--vf-hairline-outer)); border-radius: 7.5px; background: var(--subtle, var(--panel)); color: var(--ink); font: inherit; }
.members-dialog textarea { font: 12px/1.6 ui-monospace, SFMono-Regular, Consolas, monospace; resize: vertical; overflow-wrap: anywhere; }
.actions { display: flex; justify-content: flex-end; gap: 10px; flex-wrap: wrap; margin-top: 18px; }
.error-text { color: var(--danger, #c95743) !important; }
.ok-text { color: var(--accent) !important; }

.btn { border: 1px solid var(--line-strong, var(--vf-hairline-outer)); border-radius: 7px; padding: 7px 14px; font-size: 12.5px; font-weight: 550; background: transparent; color: var(--ink); white-space: nowrap; }
.btn.small { padding: 4.5px 10px; font-size: 12px; }
.btn:hover:not(:disabled) { background: var(--shell-button); }
.btn.primary { background: var(--accent); color: var(--button-ink, #fff); border-color: var(--accent); }
.btn.danger { color: var(--danger, #c95743); border-color: var(--danger, #c95743); }
.btn.danger-solid { background: var(--danger, #c95743); color: #fff; border-color: var(--danger, #c95743); }
.btn:disabled { opacity: 0.55; cursor: not-allowed; }

@media (max-width: 720px) {
  .metrics-grid { grid-template-columns: 1fr; }
}
</style>
