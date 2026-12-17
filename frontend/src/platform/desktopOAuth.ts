// The business browser boundary is separate from the administrator /api client.
// Proofs stay in the current flow; this module never reads or writes storage.
export type OAuthEntry = { kind: 'none' | 'invalid' | 'unconfirmed' }
  | { kind: 'request'; requestId: string; intentId?: string }

export function uuidV7(value: unknown): value is string {
  return typeof value === 'string' && /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(value)
}

export type NativeReturnEntry = { kind: 'none' | 'invalid' } | { kind: 'request'; preparationId: string; intentId: string }
export function parseNativeReturn(query: Record<string, unknown>): NativeReturnEntry {
  if (!Object.hasOwn(query, 'native_preparation')) return { kind: 'none' }
  if (Object.keys(query).length !== 2 || !uuidV7(query.native_preparation) || !uuidV7(query.browser_intent)) return { kind: 'invalid' }
  return { kind: 'request', preparationId: query.native_preparation, intentId: query.browser_intent }
}
export function parseOAuthEntry(query: Record<string, unknown>): OAuthEntry {
  if(Object.hasOwn(query,'mcp_oauth_request')) return {kind:Object.keys(query).length===1&&uuidV7(query.mcp_oauth_request)?'none':'invalid'}
  const native = parseNativeReturn(query)
  if (native.kind !== 'none') return { kind: native.kind === 'request' ? 'none' : 'invalid' }
  const keys = ['oauth_request', 'browser_intent', 'oauth_result']
  if (!keys.some(key => Object.hasOwn(query, key))) return { kind: 'none' }
  if (Object.keys(query).some(key => !keys.includes(key))) return { kind: 'invalid' }
  if (Object.hasOwn(query, 'oauth_result')) {
    return Object.keys(query).length === 1 && query.oauth_result === 'unconfirmed'
      ? { kind: 'unconfirmed' } : { kind: 'invalid' }
  }
  if (!uuidV7(query.oauth_request) || (Object.hasOwn(query, 'browser_intent') && !uuidV7(query.browser_intent))) return { kind: 'invalid' }
  return { kind: 'request', requestId: query.oauth_request, ...(query.browser_intent ? { intentId: query.browser_intent as string } : {}) }
}

export type OAuthFailure = 'login' | 'denied' | 'unavailable' | 'expired'
export class OAuthFlowError extends Error {
  readonly code: OAuthFailure
  constructor(code: OAuthFailure) { super('BUSINESS_OAUTH_FLOW_UNAVAILABLE'); this.code = code }
}
export interface BrowserProof { csrf_id: string; csrf_token: string; expires_at: string }
export interface ConsentModel {
  authorization_request_id: string; expires_at: string; csrf_proof: string
  verified_subject_label: string; verified_organization_label: string; verified_target_label: string
  unverified_client_name: string; scope: 'vf:mcp'; decision_path: string
}
interface PreparedLogin { intent_id: string; state: string; expires_at: string }
export interface DesktopOAuthClient {
  csrf(signal: AbortSignal): Promise<BrowserProof>
  confirmation(id: string, proof: BrowserProof, signal: AbortSignal): Promise<ConsentModel>
  delivery(id: string, proof: BrowserProof, signal: AbortSignal): Promise<void>
  prepare(id: string, proof: BrowserProof, signal: AbortSignal): Promise<PreparedLogin>
  prepareNative?(id: string, proof: BrowserProof, signal: AbortSignal): Promise<PreparedLogin>
  start(input: PreparedLogin, proof: BrowserProof, signal: AbortSignal): Promise<string>
}

export interface BrowserResumeItem {
  intent_id: string; oauth_request: string; created_at: string; expires_at: string
  phase: 'cancel' | 'wait' | 'recover' | 'confirm' | 'terminal'; retry_after_seconds: number
}
export interface DesktopOAuthRecoveryClient extends DesktopOAuthClient {
  resume(proof: BrowserProof, signal: AbortSignal): Promise<readonly Readonly<BrowserResumeItem>[]>
  cleanup(action: 'cancel' | 'recover', id: string, proof: BrowserProof, signal: AbortSignal): Promise<void>
}

function resumeTime(value: unknown): value is string {
  return typeof value === 'string' && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(value) && Number.isFinite(Date.parse(value))
}
export function validateResume(value: unknown, now = Date.now()): readonly Readonly<BrowserResumeItem>[] {
  const rows = closed(value, ['items']).items
  if (!Array.isArray(rows) || rows.length > 4) throw new OAuthFlowError('unavailable')
  const seen = new Set<string>(); let lastTime = -Infinity, lastId = ''
  return Object.freeze(rows.map(row => {
    const v = closed(row, ['intent_id', 'oauth_request', 'created_at', 'expires_at', 'phase', 'retry_after_seconds'])
    if (!uuidV7(v.intent_id) || seen.has(v.intent_id) || (v.oauth_request !== '' && !uuidV7(v.oauth_request))
        || !resumeTime(v.created_at) || !resumeTime(v.expires_at) || Date.parse(v.created_at) > now + 5000
        || Date.parse(v.expires_at) <= Date.parse(v.created_at) || Date.parse(v.expires_at) > Date.parse(v.created_at) + 300_000
        || !['cancel', 'wait', 'recover', 'confirm', 'terminal'].includes(v.phase as string)
        || !Number.isInteger(v.retry_after_seconds) || (v.retry_after_seconds as number) < 0 || (v.retry_after_seconds as number) > 65
        || (v.phase === 'wait' && v.retry_after_seconds === 0) || (['cancel', 'recover', 'terminal'].includes(v.phase as string) && v.retry_after_seconds !== 0)
        || (v.phase === 'confirm' && v.oauth_request === '')
        || (Date.parse(v.expires_at) <= now && (!['cancel', 'terminal'].includes(v.phase as string) || v.oauth_request !== ''))
        || Date.parse(v.created_at) < lastTime || (Date.parse(v.created_at) === lastTime && v.intent_id <= lastId)) throw new OAuthFlowError('unavailable')
    seen.add(v.intent_id); lastTime = Date.parse(v.created_at); lastId = v.intent_id
    return Object.freeze({ ...v }) as unknown as Readonly<BrowserResumeItem>
  }))
}

const browserRoot = '/identity/business-browser/'
const bodyLimit = 16 * 1024
function closed(value: unknown, keys: string[]): Record<string, unknown> {
  if (value === null || typeof value !== 'object' || Array.isArray(value)
      || Object.keys(value).length !== keys.length || keys.some(key => !Object.hasOwn(value, key))) throw new OAuthFlowError('unavailable')
  return value as Record<string, unknown>
}
function secret(value: unknown): value is string {
  return typeof value === 'string' && /^[A-Za-z0-9_-]{42}[AEIMQUYcgkosw048]$/.test(value)
}
function expires(value: unknown, now: number): value is string {
  if (typeof value !== 'string' || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(value)
      || !Number.isFinite(Date.parse(value)) || Date.parse(value) > now + 305_000) throw new OAuthFlowError('unavailable')
  if (Date.parse(value) <= now) throw new OAuthFlowError('expired')
  return true
}
function label(value: unknown): value is string {
  return typeof value === 'string' && Array.from(value).length > 0 && Array.from(value).length <= 128 && !/[\p{Cc}\p{Cs}]/u.test(value)
}

export function validateProof(value: unknown, now = Date.now()): BrowserProof {
  const v = closed(value, ['csrf_id', 'csrf_token', 'expires_at'])
  if (!uuidV7(v.csrf_id) || !secret(v.csrf_token) || !expires(v.expires_at, now)) throw new OAuthFlowError('unavailable')
  return v as unknown as BrowserProof
}
export function validateConsent(value: unknown, now = Date.now()): ConsentModel {
  const v = closed(value, ['authorization_request_id', 'expires_at', 'csrf_proof', 'verified_subject_label',
    'verified_organization_label', 'verified_target_label', 'unverified_client_name', 'scope', 'decision_path'])
  if (!uuidV7(v.authorization_request_id) || !secret(v.csrf_proof) || !expires(v.expires_at, now)
      || !label(v.verified_subject_label) || !label(v.verified_organization_label) || !label(v.verified_target_label)
      || typeof v.unverified_client_name !== 'string' || !/^[ -~]{0,128}$/.test(v.unverified_client_name)
      || v.scope !== 'vf:mcp' || typeof v.decision_path !== 'string') throw new OAuthFlowError('unavailable')
  const match = /^\/connections\/([^/]+)\/oauth\/confirm$/.exec(v.decision_path)
  if (!match || !uuidV7(match[1])) throw new OAuthFlowError('unavailable')
  return v as unknown as ConsentModel
}

async function boundedJSON(response: Response): Promise<unknown> {
  if (response.redirected || response.headers.get('Content-Type')?.split(';')[0]?.trim().toLowerCase() !== 'application/json'
      || !response.body) { await response.body?.cancel(); throw new OAuthFlowError('unavailable') }
  const length = response.headers.get('Content-Length')
  if (length !== null && (!/^\d+$/.test(length) || Number(length) > bodyLimit)) { await response.body.cancel(); throw new OAuthFlowError('unavailable') }
  const reader = response.body.getReader(), chunks: Uint8Array[] = []
  let size = 0
  try {
    while (true) {
      const next = await reader.read()
      if (next.done) break
      size += next.value.byteLength
      if (size > bodyLimit) { await reader.cancel(); throw new OAuthFlowError('unavailable') }
      chunks.push(next.value)
    }
    const bytes = new Uint8Array(size)
    let at = 0
    for (const chunk of chunks) { bytes.set(chunk, at); at += chunk.byteLength }
    return JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)) as unknown
  } finally { reader.releaseLock() }
}

export function createDesktopOAuthClient(fetcher: typeof fetch = globalThis.fetch, now: () => number = Date.now): DesktopOAuthRecoveryClient {
  async function call(path: string, status: number, signal: AbortSignal, input?: unknown, proof?: BrowserProof): Promise<unknown> {
    const abort = new AbortController(), timer = setTimeout(() => abort.abort(), 6000)
    const cancel = () => abort.abort()
    signal.addEventListener('abort', cancel, { once: true })
    if (signal.aborted) abort.abort()
    try {
      const response = await fetcher(path, {
        method: input === undefined ? 'GET' : 'POST', credentials: 'same-origin', cache: 'no-store', redirect: 'error',
        signal: abort.signal, headers: input === undefined ? { 'X-VF-Browser-Request': 'csrf' }
          : { 'Content-Type': 'application/json', 'X-CSRF-ID': proof!.csrf_id, 'X-CSRF-Token': proof!.csrf_token },
        ...(input === undefined ? {} : { body: JSON.stringify(input) }),
      })
      const value = await boundedJSON(response)
      if (response.status !== status) {
        const error = closed(value, ['error']).error
        if (path === '/identity/desktop/oauth/confirmation' && response.status === 401 && error === 'business_login_required') throw new OAuthFlowError('login')
        throw new OAuthFlowError(response.status === 403 ? 'denied' : 'unavailable')
      }
      if (signal.aborted || abort.signal.aborted) throw new OAuthFlowError('unavailable')
      return value
    } catch (error) {
      throw error instanceof OAuthFlowError ? error : new OAuthFlowError('unavailable')
    } finally { clearTimeout(timer); signal.removeEventListener('abort', cancel) }
  }
  return {
    async csrf(signal) { return validateProof(await call(browserRoot + 'csrf', 200, signal), now()) },
    async resume(proof, signal) {
      validateProof(proof, now())
      return validateResume(await call(browserRoot + 'resume', 200, signal, {}, proof), now())
    },
    async cleanup(action, id, proof, signal) {
      if (!['cancel', 'recover'].includes(action) || !uuidV7(id)) throw new OAuthFlowError('denied')
      validateProof(proof, now())
      const v = closed(await call(browserRoot + action, 200, signal, { intent_id: id }, proof), ['status'])
      if (v.status !== 'restart_required') throw new OAuthFlowError('unavailable')
    },
    async confirmation(id, proof, signal) {
      if (!uuidV7(id)) throw new OAuthFlowError('denied')
      validateProof(proof, now())
      return validateConsent(await call('/identity/desktop/oauth/confirmation', 200, signal, { request_id: id }, proof), now())
    },
    async delivery(id, proof, signal) {
      if (!uuidV7(id)) throw new OAuthFlowError('denied')
      validateProof(proof, now())
      const value = closed(await call(browserRoot + 'confirm-delivery', 200, signal, { intent_id: id }, proof), ['status'])
      if (value.status !== 'completed') throw new OAuthFlowError('unavailable')
    },
    async prepare(id, proof, signal) {
      if (!uuidV7(id)) throw new OAuthFlowError('denied')
      validateProof(proof, now())
      const v = closed(await call(browserRoot + 'prepare', 201, signal, { target_ref: 'oauth:' + id }, proof), ['intent_id', 'state', 'expires_at'])
      if (!uuidV7(v.intent_id) || !secret(v.state) || !expires(v.expires_at, now())) throw new OAuthFlowError('unavailable')
      return v as unknown as PreparedLogin
    },
    async prepareNative(id, proof, signal) {
      if (!uuidV7(id)) throw new OAuthFlowError('denied')
      validateProof(proof, now())
      const v = closed(await call(browserRoot + 'prepare', 201, signal, { target_ref: 'native:' + id }, proof), ['intent_id', 'state', 'expires_at'])
      if (!uuidV7(v.intent_id) || !secret(v.state) || !expires(v.expires_at, now())) throw new OAuthFlowError('unavailable')
      return v as unknown as PreparedLogin
    },
    async start(input, proof, signal) {
      if (!uuidV7(input.intent_id) || !secret(input.state) || !expires(input.expires_at, now())) throw new OAuthFlowError('denied')
      validateProof(proof, now())
      const v = closed(await call(browserRoot + 'start', 200, signal, { intent_id: input.intent_id, state: input.state }, proof), ['status', 'location'])
      if (v.status !== 'navigate' || typeof v.location !== 'string' || v.location.length > 4096) throw new OAuthFlowError('unavailable')
      const target = new URL(v.location)
      if (target.protocol !== 'https:' || target.username || target.password || target.href !== v.location) throw new OAuthFlowError('unavailable')
      if (target.hash) {
        const fragment = target.hash.slice(1)
        // Strict decoding rejects malformed percent escapes and duplicate keys;
        // URLSearchParams alone accepts malformed UTF-8/percent sequences.
        const pairs = fragment.split('&').map(part => {
          const at = part.indexOf('=')
          if (at < 1) throw new OAuthFlowError('unavailable')
          return [decodeURIComponent(part.slice(0, at).replace(/\+/g, ' ')), decodeURIComponent(part.slice(at + 1).replace(/\+/g, ' '))]
        })
        const fields = new Map(pairs.map(([key, value]) => [key, value]))
        const ref = fields.get('request_ref')
        if (target.pathname !== '/agent-handoff' || target.href !== target.origin + '/agent-handoff#' + fragment || pairs.length !== 2 || fields.size !== 2
            || !fields.has('request_ref') || fields.get('state') !== input.state || typeof ref !== 'string'
            || !/^[\x21-\x7e]{1,256}$/.test(ref) || /[\\/?#]/.test(ref)) throw new OAuthFlowError('unavailable')
      }
      return v.location
    },
  }
}

export interface ConsentDisplay { subject: string; organization: string; target: string; client: string }
export type ConsentState = Readonly<{ kind: 'idle' | 'loading' | 'login' | 'loginPending' | 'ready' | 'pending' | 'expired' | 'denied' | 'unavailable' | 'invalid' | 'unconfirmed' | 'closed'; display?: Readonly<ConsentDisplay> }>
interface ConsentPorts {
  changed(state: ConsentState): void
  navigate(location: string): void
  submit(path: string, fields: Record<string, string>): void
  delivered?(requestId: string): void
  now?: () => number
}

export class DesktopOAuthConsent {
  private entry: OAuthEntry = { kind: 'none' }
  private model?: ConsentModel
  private proof?: BrowserProof
  private abort?: AbortController
  private timer?: ReturnType<typeof setTimeout>
  private generation = 0
  private disposed = false
  private state: ConsentState = { kind: 'idle' }
  private readonly client: DesktopOAuthClient
  private readonly ports: ConsentPorts
  constructor(client: DesktopOAuthClient, ports: ConsentPorts) { this.client = client; this.ports = ports }
  private now() { return (this.ports.now ?? Date.now)() }
  private set(kind: ConsentState['kind'], display?: ConsentDisplay) {
    this.state = Object.freeze({ kind, ...(display ? { display: Object.freeze(display) } : {}) })
    this.ports.changed(this.state)
  }
  private clear() {
    this.generation++
    this.abort?.abort(); this.abort = undefined
    if (this.timer !== undefined) clearTimeout(this.timer)
    this.timer = undefined; this.model = undefined; this.proof = undefined
  }
  invalidate() { if (!this.disposed) { this.clear(); this.set('unconfirmed') } }
  close() { this.clear(); this.set('closed') }
  dispose() { this.clear(); this.disposed = true }
  async load(entry: OAuthEntry, options: { force?: boolean; allowLogin?: boolean } = {}) {
    if (this.disposed || (!options.force && JSON.stringify(this.entry) === JSON.stringify(entry) && this.state.kind !== 'idle')) return
    this.clear(); this.entry = entry
    if (entry.kind !== 'request') { this.set(entry.kind === 'none' ? 'idle' : entry.kind); return }
    this.set('loading')
    const generation = this.generation, abort = new AbortController(); this.abort = abort
    const current = () => !this.disposed && generation === this.generation && !abort.signal.aborted
    let deliveryPending = !!entry.intentId
    try {
      const proof = await this.client.csrf(abort.signal)
      if (!current()) return
      if (entry.intentId) {
        await this.client.delivery(entry.intentId, proof, abort.signal)
        if (!current()) return
        deliveryPending = false
        this.entry = { kind: 'request', requestId: entry.requestId }
        this.ports.delivered?.(entry.requestId)
      }
      const model = await this.client.confirmation(entry.requestId, proof, abort.signal)
      if (!current()) return
      validateProof(proof, this.now()); validateConsent(model, this.now())
      this.proof = proof; this.model = model
      this.timer = setTimeout(() => { if (current()) { this.clear(); this.set('expired') } }, Math.min(Date.parse(proof.expires_at), Date.parse(model.expires_at)) - this.now())
      this.set('ready', { subject: model.verified_subject_label, organization: model.verified_organization_label,
        target: model.verified_target_label, client: model.unverified_client_name || '未提供名称' })
    } catch (error) {
      if (current()) {
        this.clear()
        const kind = error instanceof OAuthFlowError ? error.code : 'unavailable'
        this.set(deliveryPending || (kind === 'login' && options.allowLogin === false) ? 'unconfirmed' : kind)
      }
    }
  }
  async login() {
    if (this.disposed || this.state.kind !== 'login' || this.entry.kind !== 'request') return
    const id = this.entry.requestId
    this.clear(); this.set('loginPending')
    const generation = this.generation, abort = new AbortController(); this.abort = abort
    const current = () => !this.disposed && generation === this.generation && !abort.signal.aborted
    try {
      const proof = await this.client.csrf(abort.signal)
      if (!current()) return
      const prepared = await this.client.prepare(id, proof, abort.signal)
      if (!current()) return
      const location = await this.client.start(prepared, proof, abort.signal)
      if (current()) this.ports.navigate(location)
    } catch {
      if (current()) { this.clear(); this.set('unconfirmed') }
    }
  }
  decide(decision: 'allow' | 'deny') {
    if (this.disposed || this.state.kind !== 'ready' || this.entry.kind !== 'request' || !this.model || !this.proof || !['allow', 'deny'].includes(decision)) return
    const model = this.model, proof = this.proof, requestId = this.entry.requestId
    try { validateProof(proof, this.now()); validateConsent(model, this.now()) }
    catch (error) { this.clear(); this.set(error instanceof OAuthFlowError && error.code === 'expired' ? 'expired' : 'unavailable'); return }
    this.clear(); this.set('pending')
    try {
      this.ports.submit(model.decision_path, { request_id: requestId, authorization_request_id: model.authorization_request_id,
        decision, csrf_proof: model.csrf_proof, csrf_id: proof.csrf_id, browser_csrf_proof: proof.csrf_token })
    } catch { this.set('unconfirmed') }
  }
}
