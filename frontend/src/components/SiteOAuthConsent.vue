<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useHostStore } from '../platform/hostStore'
import { confirmSite, type Confirmation } from '../platform/siteOAuth'
const props = defineProps<{ requestId: string }>()
const host = useHostStore()
const router = useRouter()
const dialog = ref<HTMLDialogElement>()
const consent = ref<Confirmation>()
const failure = ref('')
const pending = ref(false)
let controller: AbortController | undefined, timer: ReturnType<typeof setTimeout> | undefined
let previous: HTMLElement | null = null
function clear() {
  controller?.abort()
  if (timer !== undefined) clearTimeout(timer)
  consent.value = undefined
  dialog.value?.close()
}
function close() {
  if (pending.value) return
  clear()
  previous?.focus({ preventScroll: true })
  void router.replace({ path: '/settings/clients' })
}
async function read() {
  clear()
  if (host.sessionStatus === 'loading') return
  if (host.sessionStatus === 'anonymous') {
    host.loginOpen = true
    return
  }
  const signal = (controller = new AbortController()).signal
  failure.value = ''
  await nextTick()
  if (signal.aborted || !dialog.value) return
  previous = document.activeElement instanceof HTMLElement ? document.activeElement : null
  dialog.value.showModal()
  try {
    if (window.top !== window.self || location.protocol !== 'https:' || host.sessionStatus !== 'authenticated')
      throw new Error('invalid')
    const info = await confirmSite(props.requestId, signal)
    if (signal.aborted) return
    consent.value = info
    timer = setTimeout(
      () => {
        consent.value = undefined
        failure.value = '授权请求已过期，请回到客户端重新发起。'
      },
      Math.max(0, Date.parse(info.expires_at) - Date.now()),
    )
    await nextTick()
    if (!signal.aborted) dialog.value?.querySelector<HTMLButtonElement>('[value=deny]')?.focus()
  } catch (e) {
    if (signal.aborted) return
    if (e instanceof Error && e.message === '401') {
      clear()
      host.setIdentity({})
      host.loginOpen = true
      return
    }
    failure.value = '无法确认当前账号或授权请求已失效，请回到客户端重新发起。'
  }
}
function submit(e: SubmitEvent) {
  if (
    !consent.value ||
    pending.value ||
    window.top !== window.self ||
    Date.now() >= Date.parse(consent.value.expires_at) ||
    !(e.submitter instanceof HTMLButtonElement) ||
    (consent.value.full && e.submitter.value === 'allow')
  ) {
    e.preventDefault()
    return
  }
  pending.value = true
  if (timer !== undefined) clearTimeout(timer)
}
function cancel() {
  clear()
  void router.replace({ path: '/settings/clients' })
}
onMounted(() => {
  void read()
  window.addEventListener('pagehide', cancel)
  window.addEventListener('studio:logout', cancel)
})
watch(
  () => [
    props.requestId,
    host.sessionStatus,
    host.identity.session_id,
    host.identity.user_id,
    host.identity.organization_id,
    host.identity.policy_version,
  ],
  () => {
    if (consent.value || pending.value) {
      cancel()
      return
    }
    void read()
  },
)
onBeforeUnmount(() => {
  clear()
  window.removeEventListener('pagehide', cancel)
  window.removeEventListener('studio:logout', cancel)
})
</script>
<template>
  <Teleport to="body">
    <dialog ref="dialog" class="site-confirm" aria-labelledby="site-title" @cancel.prevent="close">
      <h2 id="site-title">
        {{ consent ? '允许 ' + (consent.client_name || '未命名应用') + ' 访问 Studio？' : '确认 Studio 授权' }}
      </h2>
      <template v-if="consent">
        <p>应用名称由客户端提供，未经验证。仅允许你刚刚发起的请求。</p>
        <dl>
          <dt>当前账号</dt>
          <dd>{{ consent.user }}</dd>
          <dt>工作区</dt>
          <dd>{{ consent.organization }}</dd>
          <dt>站点资源</dt>
          <dd>{{ consent.resource }}</dd>
          <dt>持续访问</dt>
          <dd>{{ consent.persistent ? '最长 90 天，闲置 30 天后失效' : '仅本次，最长 1 小时' }}</dd>
        </dl>
        <strong>使用你当前拥有的业务权限</strong>
        <p>应用可按你的权限读取或修改项目、使用创作工具，可能消耗配额。</p>
        <p>可随时在「客户端接入 → 我的连接」断开。工作区不对时，请先拒绝并切换工作区。</p>
        <p v-if="consent.full" role="alert">已达连接上限。请先断开闲置连接。</p>
        <form method="post" action="/identity/mcp/oauth/decision" target="_self" @submit="submit">
          <input type="hidden" name="request_id" :value="consent.request_id" />
          <input type="hidden" name="csrf_proof" :value="consent.csrf_proof" />
          <button class="btn" name="decision" value="deny">拒绝</button>
          <button class="btn primary" name="decision" value="allow" :disabled="consent.full">
            {{ pending ? '正在提交…' : '允许' }}
          </button>
        </form>
      </template>
      <template v-else
        ><p role="status">{{ failure || '正在核实本次请求…' }}</p>
        <button class="btn" @click="close">关闭</button></template
      >
    </dialog>
  </Teleport>
</template>
<style scoped>
.site-confirm {
  margin: auto;
  width: min(464px, 92vw);
  max-height: 90dvh;
  overflow: auto;
  border: 1px solid var(--vf-hairline-outer);
  border-radius: 20px;
  background: var(--shell-panel);
  color: var(--ink);
  padding: 26px 28px;
  line-height: 1.6;
  font-size: 14px;
  overflow-wrap: anywhere;
}
.site-confirm::backdrop {
  background: #10182066;
  backdrop-filter: blur(3px);
}
h2 {
  font-size: 20px;
  margin: 0 0 10px;
}
p,
dt {
  font-size: 13px;
  color: var(--muted);
}
dl {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 12px;
  background: var(--shell-button);
  padding: 16px;
  border-radius: 12px;
  margin: 18px 0;
}
dd {
  font-size: 13px;
  text-align: right;
  margin: 0;
  font-weight: 550;
}
form {
  display: flex;
  justify-content: flex-end;
  gap: 12px;
  margin-top: 22px;
}
button {
  min-width: 72px;
}
</style>
