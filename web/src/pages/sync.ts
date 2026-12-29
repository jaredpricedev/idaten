// A Yjs provider over the REST and socket contract. Updates are idempotent, so anything unsure is sent or fetched again.
import * as Y from 'yjs'
import { Awareness, applyAwarenessUpdate, encodeAwarenessUpdate, removeAwarenessStates } from 'y-protocols/awareness'
import { api, Failure } from '@/api/client'
import { on, send, useLink } from '@/state/socket'
import { drop, keep, unsent } from './outbox'
import { inPractice } from '@/practice/on'

export const COMPACT_OVER = 200
const REMOTE = 'remote', RESTORED = 'restored'
const KEEPALIVE_LIMIT = 60_000 // browsers cap keepalive bodies at 64 KB

export const toB64 = (u: Uint8Array) => { let s = ''; for (let i = 0; i < u.length; i += 0x8000) s += String.fromCharCode(...u.subarray(i, i + 0x8000)); return btoa(s) }
export const fromB64 = (s: string) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0))

const PEERS = ['--accent', '--doing', '--done', '--danger', '--warn', '--link']
export function peerColour(userId: string) {
  let h = 0; for (const c of userId) h = (h * 31 + c.charCodeAt(0)) >>> 0
  const v = `var(${PEERS[h % PEERS.length]})`
  return { color: v, colorLight: `color-mix(in srgb, ${v} 24%, transparent)` }
}

export interface SyncState {
  phase: 'loading' | 'ready' | 'failed'
  error: string
  unsent: number
  saving: boolean
  blocked: string // the server refuses these changes; they stay on this device
  peers: { client: number; userId: string; name: string; color: string }[]
}
interface Pending { data: Uint8Array; key: Promise<number | undefined> }
interface StateReply { updates: string[]; lastId: number }

export class PageSync {
  readonly doc = new Y.Doc()
  readonly text = this.doc.getText('body')
  readonly awareness = new Awareness(this.doc)
  readonly undo = new Y.UndoManager(this.text)
  state: SyncState = { phase: 'loading', error: '', unsent: 0, saving: false, blocked: '', peers: [] }

  private listeners = new Set<() => void>()
  private pending: Pending[] = []
  private inflight: Promise<void> | null = null
  private timer = 0
  private retry = 0
  private awareTimer = 0
  private lastId = 0
  private count = 0 // updates the server holds since the last snapshot
  private compacting = false
  private gone = false
  private offs: (() => void)[] = []
  private readonly owner: string

  constructor(readonly pageId: string, me: { id: string; name: string }, private canEdit: boolean, private initialText = '') {
    this.owner = me.id + ':' + pageId
    this.awareness.setLocalStateField('user', { id: me.id, name: me.name, ...peerColour(me.id) })
    this.doc.on('update', this.onDocUpdate)
    this.awareness.on('update', this.onAwareness)
    this.offs.push(
      on('page.update', (d: { pageId: string; id: number; update?: string; connId: string }) => {
        if (d.pageId !== pageId) return
        this.count++
        if (d.connId && d.connId === useLink.getState().connId) { this.lastId = Math.max(this.lastId, d.id); return }
        if (!d.update) return void this.fetchState(d.id - 1).catch(() => {})
        Y.applyUpdate(this.doc, fromB64(d.update), REMOTE)
        this.lastId = Math.max(this.lastId, d.id)
        // A missing earlier update leaves this one parked inside Yjs: read the log again.
        if (this.doc.store.pendingStructs) void this.fetchState(0).catch(() => {})
        this.maybeCompact()
      }),
      on('page.awareness', (d: { pageId: string; data: string }) => {
        if (d.pageId !== pageId) return
        try { applyAwarenessUpdate(this.awareness, fromB64(d.data), REMOTE) } catch { /* a malformed cursor is not worth an error */ }
      }),
      on('hello', () => { void this.resume() }),
    )
    addEventListener('pagehide', this.flushNow)
    addEventListener('online', this.onOnline)
    void this.load()
  }

  subscribe = (f: () => void) => { this.listeners.add(f); return () => { this.listeners.delete(f) } }
  snapshot = () => this.state
  private set(p: Partial<SyncState>) { this.state = { ...this.state, ...p }; for (const f of this.listeners) f() }

  setCanEdit(v: boolean) { this.canEdit = v; if (v && this.pending.length) this.schedule() }

  async load() {
    this.set({ phase: 'loading', error: '' })
    try {
      const [stored] = await Promise.all([unsent(this.owner), this.fetchState(0, true)])
      if (this.gone) return
      // Edits from before a reload: apply them over the server's state and send them.
      for (const u of stored) {
        Y.applyUpdate(this.doc, u.data, RESTORED)
        this.pending.push({ data: u.data, key: Promise.resolve(u.key) })
      }
      this.undo.clear()
      if (this.initialText && this.text.length === 0) { this.text.insert(0, this.initialText); this.undo.clear() }
      this.set({ phase: 'ready', unsent: this.pending.length })
      if (this.pending.length) this.schedule()
      this.announce()
      this.maybeCompact()
    } catch (e) { this.set({ phase: 'failed', error: (e as Error).message }) }
  }

  private async fetchState(after: number, first = false) {
    const r = await api.get<StateReply>(`/pages/${this.pageId}/state`, { after: after || undefined })
    if (this.gone) return
    Y.transact(this.doc, () => { for (const u of r.updates) Y.applyUpdate(this.doc, fromB64(u), REMOTE) }, REMOTE)
    this.lastId = Math.max(this.lastId, r.lastId)
    if (first || !after) this.count = r.updates.length
  }

  /** After the socket comes back, or the server asks: take what was missed, then send what is waiting. */
  private async resume() {
    if (this.state.phase !== 'ready') { if (this.state.phase === 'failed') void this.load(); return }
    try { await this.fetchState(this.lastId) } catch { return }
    this.announce()
    if (this.pending.length) this.schedule(0)
  }

  private onDocUpdate = (data: Uint8Array, origin: unknown) => {
    if (origin === REMOTE || origin === RESTORED) return
    this.pending.push({ data, key: keep(this.owner, data) })
    this.set({ unsent: this.pending.length })
    this.schedule()
  }

  private schedule(ms = 400) {
    if (this.timer || this.gone) return
    this.timer = window.setTimeout(() => { this.timer = 0; void this.flush() }, ms)
  }

  private onOnline = () => { if (this.state.phase === 'failed') void this.load(); else this.schedule(0) }

  flush(): Promise<void> {
    if (this.inflight) return this.inflight
    if (!this.pending.length || !this.canEdit || this.state.phase !== 'ready') return Promise.resolve()
    const batch = this.batch()
    this.set({ saving: true })
    this.inflight = (async () => {
      try {
        await api.post(`/pages/${this.pageId}/updates`, this.body(batch))
        await this.sent(batch)
        this.retry = 0
        this.set({ saving: false, blocked: '', unsent: this.pending.length })
        if (this.pending.length) this.schedule()
      } catch (e) {
        const f = e as Failure
        const temporary = f.status === 0 || f.status === 429 || f.status >= 500
        this.set({ saving: false, blocked: temporary ? '' : f.message })
        if (temporary) { clearTimeout(this.timer); this.timer = 0; this.schedule(Math.min(15_000, 800 * 2 ** this.retry++)) }
      } finally { this.inflight = null }
    })()
    return this.inflight
  }

  /** As many waiting updates as fit in one request. */
  private batch() {
    let size = 0, n = 0
    while (n < this.pending.length && (n === 0 || size + this.pending[n].data.length < 400_000)) size += this.pending[n++].data.length
    return this.pending.slice(0, n)
  }
  private body(batch: Pending[]) {
    return { update: toB64(Y.mergeUpdates(batch.map((p) => p.data))), text: this.text.toString(), connId: useLink.getState().connId }
  }
  private async sent(batch: Pending[]) {
    const set = new Set(batch)
    this.pending = this.pending.filter((p) => !set.has(p))
    const keys = (await Promise.all(batch.map((p) => p.key))).filter((k): k is number => k !== undefined)
    await drop(keys)
  }

  /** Leaving the page or the window: send now, in a request that outlives the document. */
  flushNow = () => {
    if (!this.pending.length || !this.canEdit || this.state.phase !== 'ready') return
    clearTimeout(this.timer); this.timer = 0
    const batch = this.batch()
    const body = JSON.stringify(this.body(batch))
    if (inPractice || body.length > KEEPALIVE_LIMIT) return void this.flush() // still in IndexedDB if this does not finish
    fetch(api.url(`/pages/${this.pageId}/updates`), { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json' }, body })
      .then(async (r) => { if (r.ok) { await this.sent(batch); this.set({ unsent: this.pending.length }) } else this.schedule() })
      .catch(() => this.schedule())
  }

  // ── cursors
  private onAwareness = (c: { added: number[]; updated: number[]; removed: number[] }, origin: unknown) => {
    const mine = this.doc.clientID
    const states = this.awareness.getStates()
    this.set({ peers: [...states].filter(([id, s]) => id !== mine && s.user).map(([client, s]) => ({ client, userId: s.user.id, name: s.user.name, color: s.user.color })) })
    if (origin === REMOTE) { if (c.added.some((id) => id !== mine)) this.announce(); return }
    if ([...c.added, ...c.updated, ...c.removed].includes(mine)) {
      if (!states.has(mine)) this.sendAwareness()
      else if (!this.awareTimer) this.awareTimer = window.setTimeout(() => { this.awareTimer = 0; this.sendAwareness() }, 80)
    }
  }
  private announce() { if (!this.gone) this.sendAwareness() }
  private sendAwareness() { send('page.awareness', { pageId: this.pageId, data: toB64(encodeAwarenessUpdate(this.awareness, [this.doc.clientID])) }) }

  // ── compaction: one client, the one with the lowest id among those here
  private maybeCompact() {
    if (this.compacting || !this.canEdit || this.count <= COMPACT_OVER || this.state.phase !== 'ready') return
    if (Math.min(...this.awareness.getStates().keys()) !== this.doc.clientID) return
    this.compacting = true
    void (async () => {
      try {
        await this.fetchState(0)
        if (this.count > COMPACT_OVER) {
          await api.post(`/pages/${this.pageId}/compact`, { state: toB64(Y.encodeStateAsUpdate(this.doc)), upTo: this.lastId })
          this.count = 1
        }
      } catch { /* 409: someone else did it; anything else is retried after more edits */ }
      this.compacting = false
    })()
  }

  destroy() {
    this.flushNow()
    removeAwarenessStates(this.awareness, [this.doc.clientID], 'local')
    this.gone = true
    clearTimeout(this.timer); clearTimeout(this.awareTimer)
    for (const off of this.offs) off()
    removeEventListener('pagehide', this.flushNow)
    removeEventListener('online', this.onOnline)
    this.awareness.destroy()
    this.doc.destroy()
  }
}
