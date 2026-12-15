import type { MCPClientID } from './mcpCredentials.ts'

export const assistants = ['codex', 'claude', 'workbuddy', 'antigravity', 'other'] as const
export type Assistant = (typeof assistants)[number]
export const assistantNames = {
  codex: 'Codex',
  claude: 'Claude',
  workbuddy: 'WorkBuddy',
  antigravity: 'Antigravity',
  other: '其他客户端',
}
export const checkPrompt = '请使用 VF Studio 查询我有权查看的项目。只读，不修改项目，不输出密钥。'

export function credentialClient(app: Assistant): MCPClientID {
  return app === 'claude' || app === 'other' ? 'mcp' : app
}

export function clientSetup(app: Assistant, origin: string) {
  const url = new URL(app === 'antigravity' ? '/studio/mcp/portable-v1' : '/mcp', origin).href
  const server = {
    ...(app === 'workbuddy' ? { type: 'http', timeout: 30000 } : {}),
    url,
    headers: { Authorization: 'Bearer <YOUR_KEY>' },
  }
  const json = JSON.stringify({ mcpServers: { 'vf-studio': server } }, null, 2)
  const toml = [
    '[mcp_servers.vf-studio]',
    'url = "' + url + '"',
    'bearer_token_env_var = "STUDIO_MCP_BEARER_TOKEN"',
  ].join('\n')
  const curl = `curl '${url}' -H "Authorization: Bearer $STUDIO_MCP_BEARER_TOKEN" -H "Content-Type: application/json" -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'`
  const instructions = {
    codex: [
      '设置 → MCP Servers → Add Server，选择 Streamable HTTP，名称填 vf-studio。',
      '在 Headers 添加 Authorization，值为 Bearer 加一个空格和本人密钥。也可选下方环境变量方式，两种选一。',
      '点 Save，按提示 Restart，确认 vf-studio 已启用。',
    ],
    claude: [
      '先确认工作区允许 Anthropic 云端访问。个人版选择 Customize → Connectors → + Add → Add custom connector。团队优先使用已有连接器，切勿共享个人密钥。',
      '粘贴地址，点 Continue。在 Sign-in method 选 API key，Send as 选 Authorization: Bearer。只填密钥，不重复写 Bearer。若无此选项，核对版本和组织设置。',
      '在新对话里点「＋ → Connectors」，启用连接器。',
    ],
    workbuddy: [
      'WorkBuddy 5.12.2 桌面版 → 专家·技能·连接器 → 连接器 → 自定义连接器 → 添加 MCP。',
      '合并下方 JSON，用本人密钥替换 <YOUR_KEY>，保留 Bearer 和一个空格。',
      '保存，启用 vf-studio，核实来源后确认信任。若工具未刷新，待任务结束后重开客户端。',
    ],
    antigravity: [
      '独立桌面版 2.37.0 → Customizations → Installed → MCP Servers → Copy Config File Path，按复制的路径打开文件。',
      '使用下方专用地址，合并 JSON，用本人密钥替换 <YOUR_KEY>，保留 Bearer 和一个空格。',
      '保存，待任务结束后重开客户端。新会话中项目查询工具显示为 project__list。',
    ],
    other: [
      '添加 Streamable HTTP 服务，名称填 vf-studio。',
      '填写地址和 Authorization 请求头，值为 Bearer 加一个空格和本人密钥。',
      '保存、启用服务，按客户端提示重新加载工具列表。',
    ],
  }
  return { url, instructions: instructions[app], json, toml, curl }
}

export function newConnectionName(app: Assistant, labels: readonly string[]) {
  const base = assistantNames[app]
  const used = new Set(labels.map((label) => label.trim().toLowerCase()))
  if (!used.has(base.toLowerCase())) return base
  let suffix = 2
  while (used.has((base + ' ' + suffix).toLowerCase())) suffix++
  return base + ' ' + suffix
}

export function connectionTitle(
  item: { label: string; token_prefix: string; credential_id: string },
  all: readonly { label: string; token_prefix: string; credential_id: string }[],
) {
  const same = all.filter((row) => row.label === item.label)
  if (same.length === 1) return item.label
  const mask = item.token_prefix.trim()
  const unique = mask && same.filter((row) => row.token_prefix.trim() === mask).length === 1
  return (
    item.label +
    ' · ' +
    (unique ? mask : '连接 ' + (same.findIndex((row) => row.credential_id === item.credential_id) + 1))
  )
}
