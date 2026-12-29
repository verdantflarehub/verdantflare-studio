import test from 'node:test'
import assert from 'node:assert/strict'
import { creationBudget } from '../src/platform/creation-budget.ts'

const subtotal = { source: 'google', unit: 'USD', amount: '0.0000' }
const remainder = { ...subtotal, amount: null }
const quote = {
  tool: 'image.edit', estimated_at: '2026-12-29T08:00:00Z', points: null,
  basis: { count: 1, steps: [{ sizes: [1024, 768] }] },
  status: 'partial', reason: 'missing_rate', items: [subtotal, remainder]
}
const read = (changes: Record<string, unknown>) =>
  creationBudget({ ...quote, ...changes }, quote.tool, { count: 1 }, ['google', 'grok'])

test('preserves the exact subtotal and distinguishes a remainder from duplicate totals', () => {
  assert.deepEqual(read({}), { uncertain: true, lines: ['google · 0.0000 USD', 'google · 费用未知（USD）'] })
  for (const extra of [subtotal, { ...subtotal, amount: '2.00' }, remainder]) {
    assert.throws(() => read({ items: [...quote.items, extra] }), /INVALID_CREATION_QUOTE/)
  }
  const credit = { ...subtotal, unit: 'credits' }
  const items = [subtotal, credit, { ...credit, source: 'grok' }]
  assert.equal(read({ items, status: 'estimated', reason: null }).lines.length, 3)
})

test('rejects private fields in nested basis arrays without reflecting their values', () => {
  for (const key of ['prompt', 'Negative-Prompt', 'channel_Account-Id', 'API_KEY', 'accessToken', 'platform_points']) {
    const basis = { count: 1, steps: [{ inputs: [{ [key]: 'private example' }] }] }
    assert.throws(() => read({ basis }), { message: 'INVALID_CREATION_QUOTE' })
  }
})
