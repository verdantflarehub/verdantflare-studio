import { uuidV7, validateProof } from './desktopOAuth.ts'
import type { BrowserProof, BrowserResumeItem, DesktopOAuthRecoveryClient } from './desktopOAuth.ts'

export type RecoveryKind = 'idle' | 'checking' | 'choices' | 'empty' | 'cookieblocked' | 'wait' | 'processing' | 'cleared' | 'unavailable' | 'terminal'
export interface RecoveryState {
  readonly kind: RecoveryKind
  readonly items: readonly Readonly<BrowserResumeItem>[]
  readonly selected?: Readonly<BrowserResumeItem>
  readonly selectedIndex?: number
  readonly retryAfterSeconds: number
  readonly canCheckKnown: boolean
}
interface RecoveryPorts {
  changed(state: Readonly<RecoveryState>): void
  resume(requestId: string, allowLogin: boolean): void
  now?: () => number
}

// This coordinator never prepares an intent, exchanges a proof, approves access
// or stores browser secrets. Every operation keeps the selected original ID.
export class DesktopOAuthRecovery {
  private readonly client: DesktopOAuthRecoveryClient
  private readonly ports: RecoveryPorts
  private items: readonly Readonly<BrowserResumeItem>[] = []
  private selected?: Readonly<BrowserResumeItem>
  private index?: number
  private known?: string
  private cleaned?: Readonly<BrowserResumeItem>
  private proof?: Readonly<BrowserProof>
  private abort?: AbortController
  private timer?: ReturnType<typeof setTimeout>
  private generation = 0
  private disposed = false
  private kind: RecoveryKind = 'idle'
  constructor(client: DesktopOAuthRecoveryClient, ports: RecoveryPorts) { this.client = client; this.ports = ports }
  private now() { return (this.ports.now ?? Date.now)() }
  private stop() {
    this.generation++; this.abort?.abort(); this.abort = undefined
    if (this.timer !== undefined) clearTimeout(this.timer)
    this.timer = undefined
  }
  private set(kind: RecoveryKind, seconds = 0) {
    this.kind = kind
    this.ports.changed(Object.freeze({ kind, items: this.items, ...(this.selected ? { selected: this.selected, selectedIndex: this.index } : {}),
      retryAfterSeconds: seconds, canCheckKnown: kind === 'empty' && this.known !== undefined }))
  }
  reset(requestId?: string) {
    if (this.disposed) return
    this.stop(); this.items = []; this.selected = undefined; this.index = undefined; this.cleaned = undefined; this.proof = undefined
    this.known = uuidV7(requestId) ? requestId : undefined; this.set('idle')
  }
  close() { this.reset() }
  dispose() { this.close(); this.disposed = true }
  private begin(kind: RecoveryKind) {
    this.stop(); const generation = this.generation, abort = new AbortController(); this.abort = abort; this.set(kind)
    return { signal: abort.signal, current: () => !this.disposed && generation === this.generation && !abort.signal.aborted }
  }
  private async csrf(op: { signal: AbortSignal; current(): boolean }): Promise<BrowserProof> {
    if (this.proof) {
      try { return validateProof(this.proof, this.now()) }
      catch { this.proof = undefined }
    }
    const proof = validateProof(await this.client.csrf(op.signal), this.now())
    // A completed request must never repopulate a closed or replaced context.
    if (op.current()) this.proof = Object.freeze({ ...proof })
    return proof
  }
  private choose(id: string) {
    if (!uuidV7(id) || !['choices', 'cookieblocked'].includes(this.kind)) return undefined
    const at = this.items.findIndex(item => item.intent_id === id)
    if (at < 0) return undefined
    this.selected = this.items[at]; this.index = at + 1
    if (this.cleaned?.intent_id !== id) this.cleaned = undefined
    return this.selected
  }
  private guard(seconds: number, kind: 'wait' | 'cookieblocked') {
    this.set(kind, seconds)
    if (seconds <= 0) return
    const generation = this.generation
    // Only enable an explicit read-only check when the deadline passes. There
    // is no timer-triggered HTTP request, exchange, cancellation or recovery.
    this.timer = setTimeout(() => { if (!this.disposed && generation === this.generation) this.set(kind, 0) }, seconds * 1000)
  }
  async check() {
    if (this.disposed || ['checking', 'processing'].includes(this.kind)) return
    const op = this.begin('checking')
    try {
      const proof = await this.csrf(op)
      if (!op.current()) return
      validateProof(proof, this.now())
      const items = await this.client.resume(proof, op.signal)
      if (!op.current()) return
      this.items = Object.freeze(items.map(item => Object.freeze({ ...item })))
      if (this.cleaned && !items.some(item => item.intent_id === this.cleaned!.intent_id)) {
        this.selected = this.cleaned; this.set('cleared'); return
      }
      this.selected = undefined; this.index = undefined
      this.set(items.length ? 'choices' : 'empty')
    } catch { if (op.current()) this.set('unavailable') }
  }
  async confirm(id: string) {
    if (this.disposed) return
    const item = this.choose(id)
    if (!item || item.phase !== 'confirm' || !uuidV7(item.oauth_request)) return
    const started = this.now(), op = this.begin('checking')
    try {
      const proof = await this.csrf(op)
      if (!op.current()) return
      validateProof(proof, this.now())
      await this.client.delivery(item.intent_id, proof, op.signal)
      if (!op.current()) return
      this.known = item.oauth_request; this.stop(); this.set('idle'); this.ports.resume(item.oauth_request, false)
    } catch {
      if (op.current()) this.guard(Math.max(0, item.retry_after_seconds - Math.floor((this.now() - started) / 1000)), 'cookieblocked')
    }
  }
  async cleanup(id: string) {
    if (this.disposed) return
    const item = this.choose(id)
    if (!item || !['cancel', 'recover', 'confirm'].includes(item.phase)) return
    // This snapshot is not authority to skip the original backend guard.
    if (item.retry_after_seconds > 0) { this.guard(item.retry_after_seconds, 'wait'); return }
    const op = this.begin('processing')
    try {
      const proof = await this.csrf(op)
      if (!op.current()) return
      validateProof(proof, this.now())
      await this.client.cleanup(item.phase === 'cancel' ? 'cancel' : 'recover', item.intent_id, proof, op.signal)
      if (!op.current()) return
      this.cleaned = item
      const fresh = await this.client.resume(proof, op.signal)
      if (!op.current()) return
      this.items = Object.freeze(fresh.map(value => Object.freeze({ ...value })))
      // The outgoing Set-Cookie alone is insufficient. The next same-origin
      // request must actually stop carrying this original Flow Cookie.
      if (fresh.some(value => value.intent_id === item.intent_id)) { this.set('unavailable'); return }
      this.set('cleared')
    } catch { if (op.current()) this.set('unavailable') }
  }
  wait(id: string) {
    const at = this.items.findIndex(item => item.intent_id === id)
    if (this.disposed || this.kind !== 'choices' || at < 0 || this.items[at].phase !== 'wait') return
    this.selected = this.items[at]; this.index = at + 1
    this.guard(this.selected.retry_after_seconds, 'wait')
  }
  continueOriginal() {
    if (this.disposed || this.kind !== 'cleared' || !this.cleaned || !uuidV7(this.cleaned.oauth_request)) return
    const request = this.cleaned.oauth_request
    this.known = request; this.stop(); this.set('idle'); this.ports.resume(request, true)
  }
  checkKnown() {
    if (this.disposed || this.kind !== 'empty' || !this.known) return
    const request = this.known
    this.stop(); this.set('idle'); this.ports.resume(request, false)
  }
}
