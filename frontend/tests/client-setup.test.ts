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

import { newConnectionName, connectionTitle } from '../src/platform/clientSetup.ts'
test('new connections get a free default label without renaming existing credentials', () => {
  assert.equal(newConnectionName('claude', []), 'Claude')
  assert.equal(newConnectionName('codex', ['CODEX', 'Codex 2', 'Codex 4']), 'Codex 3')
})
test('legacy connections remain distinguishable even without a usable mask', () => {
  const row = { label: 'Claude', token_prefix: '', credential_id: 'one' }
  const other = { ...row, credential_id: 'two' }
  assert.equal(connectionTitle(row, [row]), 'Claude')
  assert.notEqual(connectionTitle(row, [row, other]), connectionTitle(other, [row, other]))
  const masked = { ...other, token_prefix: '••••4321' }
  assert.equal(connectionTitle(masked, [row, masked]), 'Claude · ••••4321')
})
