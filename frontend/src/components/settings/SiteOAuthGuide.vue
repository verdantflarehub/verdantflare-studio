<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assistants, assistantNames, type Assistant } from '../../platform/clientSetup'
import AssistantMark from './AssistantMark.vue'
const props = defineProps<{
  initial: Assistant
  full: boolean
  existing: boolean
  standard: boolean
  portable: boolean
  workbuddy: boolean
  antigravity: boolean
}>()
defineEmits<{ manual: [app: Assistant] }>()
const app = ref(props.initial)
const mode = ref(0)
const copied = ref('')
const variants = {
  codex: ['桌面', 'CLI', 'IDE'],
  claude: ['Claude Code', '远程连接器'],
  workbuddy: ['独立桌面', '托管连接器'],
  antigravity: ['桌面', 'CLI', 'IDE', 'Remote Agents'],
  other: ['标准 MCP', 'DeepSeek Harness'],
}
const url = computed(
  () => location.origin + (app.value === 'antigravity' ? '/studio/mcp/portable-v1' : '/mcp'),
)
const config = computed(() =>
  JSON.stringify(
    {
      mcpServers: {
        'vf-studio':
          app.value === 'antigravity'
            ? { serverUrl: url.value }
            : { type: 'http', url: url.value, timeout: 30000 },
      },
    },
    null,
    2,
  ),
)
const command = computed(() =>
  app.value === 'codex' && mode.value === 1
    ? 'codex mcp add vf-studio --url ' + url.value
    : app.value === 'claude' && !mode.value
      ? 'claude mcp add --transport http --scope user vf-studio ' + url.value
      : app.value === 'antigravity' && mode.value === 1
        ? 'agy mcp add --type http vf-studio ' + url.value
        : '',
)
const instruction = computed(
  () =>
    ({
      codex: [
        '在 Codex 设置中打开 MCP Servers，添加 Streamable HTTP 服务，名称填 vf-studio。',
        '在本机终端运行命令。已有 vf-studio 时直接登录。',
        '在 IDE 使用的 MCP 配置中添加远程服务 vf-studio。',
      ],
      claude: ['在本机终端添加用户级服务。', '连接请求和工具结果将经过 Anthropic 云端。'],
      workbuddy: ['打开连接器 → 自定义连接器 → 添加 MCP，支持地址时直接粘贴。', '托管连接器尚未开放。'],
      antigravity: [
        '在 Customizations → Installed → MCP Servers 添加此兼容地址。',
        '从终端添加服务。',
        '在当前 IDE 的 MCP 配置中添加兼容地址。',
        '需要组织开通云端回调。',
      ],
      other: [
        '在客户端添加 Streamable HTTP 服务，认证方式选 OAuth。',
        'DeepSeek Harness 原生浏览器授权尚未验证。',
      ],
    })[app.value][mode.value],
)
const disabled = computed(() =>
  app.value === 'antigravity'
    ? !props.portable || !props.antigravity || mode.value === 3
    : !props.standard ||
      (app.value === 'workbuddy' && !props.workbuddy) ||
      (['claude', 'other', 'workbuddy'].includes(app.value) && mode.value === 1),
)
const login = computed(() =>
  app.value === 'workbuddy'
    ? '保存并启用，核实来源后点「信任」。在客户端发起登录。'
    : app.value === 'claude'
      ? '进入 /mcp，选择 vf-studio 并登录。'
      : '在客户端登录。',
)
const prompt = computed(() =>
  app.value === 'antigravity'
    ? '请使用 project__list 只读列出我在 VF Studio 能查看的项目。'
    : '请只读列出我在 VF Studio 能查看的项目。',
)
watch(app, () => {
  mode.value = 0
  copied.value = ''
})
watch(mode, () => (copied.value = ''))
async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = text
  } catch {
    copied.value = 'failed'
  }
}
</script>
<template>
  <section class="site-oauth-steps">
    <div class="site-apps">
      <button v-for="a of assistants" :key="a" :aria-pressed="a === app" @click="app = a">
        <AssistantMark :app="a" />{{ assistantNames[a] }}
      </button>
    </div>
    <div class="site-modes">
      <button v-for="(label, i) of variants[app]" :key="label" :aria-pressed="mode === i" @click="mode = i">
        {{ label }}
      </button>
      <button v-if="!full" class="link" @click="$emit('manual', app)">手动密钥</button>
    </div>
    <p v-if="disabled">此站暂未开放该客户端的浏览器授权。请保留原有配置。</p>
    <ol v-else>
      <li>
        <strong>{{ command ? '复制添加命令' : '将地址添加到 ' + assistantNames[app] }}</strong>
        <p>{{ instruction }}</p>
        <p v-if="app === 'claude'">此站仅接受 127.0.0.1 数字回环。若客户端使用 localhost，请保留原有连接。</p>
        <p v-else-if="app !== 'codex' || mode !== 1">此版本的完整客户端登录尚待验证。请先保留原有连接。</p>
        <div class="snippet">
          <code>{{ command || url }}</code
          ><button class="btn primary" @click="copy(command || url)">
            {{ copied === (command || url) ? '已复制' : command ? '复制命令' : '复制地址' }}
          </button>
        </div>
        <details v-if="app === 'workbuddy' || (app === 'antigravity' && !command)">
          <summary>使用 JSON 配置</summary>
          已有服务时只合并 vf-studio。
          <div class="snippet">
            <code>{{ config }}</code
            ><button @click="copy(config)">{{ copied === config ? '已复制' : '复制' }}</button>
          </div>
        </details>
      </li>
      <li>
        <strong>在浏览器登录并授权</strong>
        <p>{{ login }}核对 Studio 账号和工作区，点「允许」。</p>
        <details v-if="app === 'codex'">
          <summary>没有自动打开浏览器？</summary>
          在使用同一配置的本机终端登录。
          <div class="snippet">
            <code>codex mcp login vf-studio</code
            ><button @click="copy('codex mcp login vf-studio')">
              {{ copied === 'codex mcp login vf-studio' ? '已复制' : '复制命令' }}
            </button>
          </div>
        </details>
      </li>
      <li>
        <strong>回到客户端，在新对话中验证</strong>
        <div class="snippet">
          <code>{{ prompt }}</code
          ><button @click="copy(prompt)">{{ copied === prompt ? '已复制' : '复制验证句' }}</button>
        </div>
        <p>返回项目或空列表即表示查询成功。</p>
      </li>
    </ol>
    <p v-if="copied === 'failed'" role="status">浏览器限制复制，请手动选择文字。</p>
    <details v-if="existing">
      <summary>已有连接如何切换？</summary>
      保留原连接。已有 vf-studio
      时，请先把示例中的服务名换成未使用的新名称，再添加并授权。验证成功后再断开旧连接。
    </details>
  </section>
</template>
<style scoped>
.site-oauth-steps {
  display: block;
  padding: 4px 24px 18px;
  color: var(--ink);
}
.site-apps,
.site-modes,
.snippet {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.site-apps,
.snippet {
  background: var(--shell-button);
  padding: 5px;
  border-radius: 10px;
}
button,
summary {
  cursor: pointer;
  color: var(--accent);
  font: inherit;
}
button {
  background: none;
  border: 0;
  border-radius: 7px;
  font-weight: 550;
  padding: 6px 12px;
}
.site-apps button,
.site-modes button:not(.link) {
  color: var(--muted);
}
.site-apps button {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 9px;
  flex: auto;
  padding-block: 9px;
}
.site-apps :deep(.mark) {
  width: 24px;
  height: 24px;
}
.site-apps button[aria-pressed='true'] {
  box-shadow: var(--vf-shadow-card);
  background: var(--shell-panel);
  color: var(--accent);
}
.site-modes {
  margin: 10px 0 16px;
  font-size: 13px;
}
.site-modes button[aria-pressed='true'] {
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 10%, transparent);
}
.link {
  margin-left: auto;
}
.snippet {
  justify-content: space-between;
  margin: 6px 0;
  padding: 7px 12px;
  flex-wrap: nowrap;
}
code {
  white-space: pre-wrap;
  min-width: 0;
  font-size: 13px;
  overflow-wrap: anywhere;
}
.snippet button {
  white-space: nowrap;
  font-size: 13px;
}
ol {
  list-style: none;
  margin: 0;
  padding: 0;
  counter-reset: step;
}
li {
  padding: 0 0 14px 40px;
  position: relative;
  counter-increment: step;
}
li:before {
  content: counter(step);
  position: absolute;
  left: 0;
  top: 0;
  display: grid;
  place-items: center;
  width: 25px;
  height: 25px;
  border-radius: 50%;
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 10%, transparent);
}
li:not(:last-child):after {
  content: '';
  position: absolute;
  top: 30px;
  bottom: 5px;
  left: 12px;
  border-left: 1px solid var(--vf-hairline-outer);
}
li:last-child {
  padding-bottom: 0;
}
p,
details {
  font-size: 13px;
  color: var(--muted);
  margin: 4px 0 0;
}
</style>
