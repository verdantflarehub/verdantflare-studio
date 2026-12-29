import { fields, record, type Row } from './creation-request.ts'

const decimal = (value: unknown): value is string => typeof value === 'string' && /^[0-9]+(?:[.][0-9]+)?$/.test(value)
const label = (value: unknown): value is string =>
  typeof value === 'string' && value.length <= 96 && value.trim().length > 0 && !/[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069]/u.test(value)

// Only interpret the stable domain code. Never forward upstream error text to a panel.
export function unsupportedMediaQuote(tool: string | undefined, body: unknown) {
  if (tool !== 'image.budget' && tool !== 'video.budget') return false
  if (!body || typeof body !== 'object' || Array.isArray(body)) return false
  const error = (body as Row).error
  return !!error && typeof error === 'object' && !Array.isArray(error) && (error as Row).code === 'capability_not_supported'
}

// Match the public basis schema, including fields nested in workflow steps.
const privateBasisKeys = new Set([
  'prompt', 'negativeprompt', 'accountid', 'channelaccountid', 'token', 'apikey',
  'password', 'accesstoken', 'refreshtoken', 'authorization', 'platformpoints'
])

function checkBasis(basis: Row) {
  const pending: unknown[] = [basis]
  while (pending.length) {
    const value = pending.pop()
    if (!value || typeof value !== 'object') continue
    for (const [key, child] of Object.entries(value)) {
      if (privateBasisKeys.has(key.toLowerCase().replace(/[-_]/g, ''))) throw Error('INVALID_CREATION_QUOTE')
      if (child && typeof child === 'object') pending.push(child)
    }
  }
}

// Keep native amounts as strings. Never multiply an order total or merge different issuers.
export function creationBudget(value: unknown, tool: string, expected: Row, sources: string[]) {
  const reply = record(value)
  fields(reply, ['tool','basis','items','status','reason','estimated_at','points'])
  const { items, status, reason, estimated_at: at, points } = reply
  const basis = record(reply.basis)
  checkBasis(basis)
  if (reply.tool !== tool || !Array.isArray(items) || typeof at !== 'string' ||
      !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/.test(at) || !Number.isFinite(Date.parse(at)) ||
      (points !== null && !decimal(points)) || (reason !== null && !label(reason)) ||
      !Number.isSafeInteger(basis.count) || Number(basis.count) < 1 ||
      Object.entries(expected).some(([key, v]) => basis[key] !== v)) throw Error('INVALID_CREATION_QUOTE')
  const lines: string[] = []
  const charges = new Set<string>()
  let unknown = 0
  for (const item of items) {
    const row = record(item)
    fields(row, ['source','unit','amount'])
    const { source, unit, amount } = row
    if (!label(source) || !sources.includes(source) || (unit !== null && !label(unit))) throw Error('INVALID_CREATION_QUOTE')
    // One subtotal and one unpriced remainder may share a source and unit.
    if (unit !== null) {
      const key = JSON.stringify([source, unit, amount === null])
      if (charges.has(key)) throw Error('INVALID_CREATION_QUOTE')
      charges.add(key)
    }
    if (amount === null) {
      unknown++
      lines.push(source + ' · 费用未知' + (unit ? '（' + unit + '）' : ''))
    } else {
      if (!decimal(amount) || !label(unit)) throw Error('INVALID_CREATION_QUOTE')
      lines.push(source + ' · ' + amount + ' ' + unit)
    }
  }
  const known = items.length - unknown
  if (status === 'free' && !items.length && reason === null && points === null) lines.push('本次免费')
  else if (!(status === 'estimated' && known && !unknown ||
      status === 'partial' && known && unknown && reason ||
      status === 'unknown' && unknown && !known && reason)) throw Error('INVALID_CREATION_QUOTE')
  if (points !== null) lines.push('平台积分 ' + points)
  return { lines, uncertain: unknown > 0 }
}
