import test from 'node:test'
import assert from 'node:assert/strict'
import { assistants, credentialClient, clientSetup } from '../src/platform/clientSetup.ts'

test('assistant selection preserves wire IDs and never infers an assistant from a generic label', () => {
  assert.deepEqual(assistants.map(credentialClient), ['codex', 'mcp', 'workbuddy', 'antigravity', 'mcp'])
})
for (const app of assistants) {
  test(app + ' uses current site and exportable templates contain placeholders only', () => {
    const site = 'https://example.org:8443'
    const setup = clientSetup(app, site + '/settings?private=1')
    assert.equal(setup.url, site + (app === 'antigravity' ? '/studio/mcp/portable-v1' : '/mcp'))
    const server = JSON.parse(setup.json).mcpServers['vf-studio']
    assert.equal(server.url, setup.url)
    assert.equal(server.headers.Authorization, 'Bearer <YOUR_KEY>')
    assert.equal(server.timeout, app === 'workbuddy' ? 30000 : undefined)
    assert.equal(server.type, app === 'workbuddy' ? 'http' : undefined)
    assert.match(setup.toml, /bearer_token_env_var = "STUDIO_MCP_BEARER_TOKEN"/)
    assert.match(setup.curl, /tools\/list/)
    assert.doesNotMatch(JSON.stringify(setup), /private=1/)
    assert.equal(setup.instructions.length, 3)
  })
}
