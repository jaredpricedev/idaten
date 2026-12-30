// The live connection. It resumes from the last event id, so a dropped link or a server restart loses nothing.
import { API, host } from '@/lib/host'
import { create } from 'zustand'
import { inPractice } from '@/practice/on'
type Handler = (d: any, id?: number) => void
const handlers = new Map<string, Set<Handler>>()
export const useLink = create<{ state: 'connecting' | 'live' | 'offline'; since: number; connId: string }>(() => ({ state: 'connecting', since: 0, connId: '' }))
let ws: Pick<WebSocket, 'readyState' | 'send' | 'close' | 'onmessage' | 'onclose'> | null = null, last = 0, tries = 0, timer = 0, stopped = true, lastSeen = 0, refetch: () => Promise<number> = async () => 0

/** Subscribe to an event type; returns the unsubscribe function. */
export function on(type: string, h: Handler) { let s = handlers.get(type); if (!s) handlers.set(type, (s = new Set())); s.add(h); return () => { s.delete(h) } }
export function send(t: string, d?: unknown) { if (ws?.readyState === 1) ws.send(JSON.stringify({ t, d })) }
/** from: bootstrap eventId. onGap refetches bootstrap and returns its eventId. */
export function connect(from: number, onGap: () => Promise<number>) { if (inPractice) { useLink.setState({ state: 'live', connId: 'practice' }); setTimeout(() => emit('hello', { resumed: true, lastId: from })); return } last = from; refetch = onGap; stopped = false; open() }
export function disconnect() { stopped = true; clearTimeout(timer); ws?.close(); ws = null }

function open() {
  clearTimeout(timer); if (stopped) return
  const s = host ? host.live(last) : new WebSocket(location.origin.replace(/^http/, 'ws') + API + '/ws?since=' + last); ws = s
  s.onmessage = async (m: MessageEvent) => {
    lastSeen = Date.now()
    const f = JSON.parse(m.data) as { id?: number; t: string; d: any }
    if (f.id) { if (f.id <= last) return; last = f.id }
    if (f.t === 'hello') { tries = 0; useLink.setState({ state: 'live', connId: f.d.connId, since: 0 }); s.send(JSON.stringify({ t: 'active', d: !document.hidden })); if (!f.d.resumed && f.d.lastId > last) await gap(); emit('hello', f.d); return }
    if (f.t === 'refetch') return void gap()
    if (f.t === 'drain') { clearTimeout(timer); timer = window.setTimeout(swap, f.d.delayMs); return }
    emit(f.t, f.d, f.id)
  }
  s.onclose = (e: CloseEvent) => { if (ws !== s) return; ws = null; if (e.code === 4401) { emit('signed-out', null); return } retry() }
}
async function gap() { try { last = Math.max(last, await refetch()) } catch { retry() } }
/** Planned restart: move over quietly, without showing "offline". */
function swap() { const old = ws; ws = null; open(); old?.close() }
function retry() { if (stopped) return; const now = Date.now(); useLink.setState((s) => ({ state: tries > 0 ? 'offline' : s.state, since: s.since || now })); const wait = Math.min(15000, 400 * 2 ** tries++) * (0.5 + Math.random() / 2); clearTimeout(timer); timer = window.setTimeout(open, wait) }
/** Hands an event to whoever listens. Exported for the practice space, which has no connection. */
export function emit(t: string, d: any, id?: number) { for (const h of handlers.get(t) ?? []) try { h(d, id) } catch (e) { console.error('event handler failed', t, e) } }
if (typeof window !== 'undefined') {
  setInterval(() => { if (ws?.readyState === 1) { if (Date.now() - lastSeen > 45000) { ws.close(); return } send('ping') } }, 20000)
  const wake = () => { if (!stopped && !ws) { tries = 0; open() } }
  addEventListener('online', wake); document.addEventListener('visibilitychange', () => { send('active', !document.hidden); if (!document.hidden) wake() })
}
