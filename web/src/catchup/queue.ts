// The list of things waiting on me, and clearing them. State lives outside the view, so going away and back keeps the place.
import { create } from 'zustand'
import { api } from '@/api/client'
import type { Board, Card, CatchUp, CatchUpItem, ID, Message, MyChannel } from '@/api/types'
import { get, refreshCatchUp, sawAllEdits, set } from '@/state/store'
import { toast } from '@/ui'
import { confirmationTone } from '@/shell/notify'
import { fail } from '@/shell/hooks'

export type Row = { key: string; sig: string } & ({ kind: 'item'; item: CatchUpItem } | { kind: 'channel'; channelId: ID; unread: number; edited: number; latest: Message | null })
type WithMessage = Extract<CatchUpItem, { message: Message }>
export const hasMessage = (i: CatchUpItem): i is WithMessage => 'message' in i
const direct = (k: string) => k === 'dm' || k === 'group'
/** The same conversation keeps its key when a newer reply arrives, so the selection does not jump. */
export function keyOf(i: CatchUpItem): string {
  if (i.type === 'task') return 't' + i.taskId; if (i.type === 'card') return 'k' + i.cardId; if (i.type === 'upgrade') return 'u' + i.upgradeId; if (i.type !== 'mention') return i.type[0] + i.message.id
  return 'm' + (i.message.rootId ?? (direct(i.channel.kind) ? i.channel.id : i.message.id))
}
const sigOf = (i: CatchUpItem) => keyOf(i) + (hasMessage(i) ? ':' + i.message.id : '')
const chSig = (c: { channelId: ID; latest: Message | null }) => `c${c.channelId}:${c.latest?.id ?? ''}`

interface Undo { label: string; keys: string[]; run: () => Promise<unknown> }
export const useQueue = create<{ at: string | null; gone: Record<string, number>; undo: Undo[]; clearedAt: number }>(() => ({ at: null, gone: {}, undo: [], clearedAt: 0 }))
interface Reviewed { channelId: ID; id: ID; key: string }
export const useReviewed = create<{ user?: ID; rows: Reviewed[] }>(() => ({ rows: [] }))
function reviewed(rows: Row[]) {
  const user = get().me?.id
  const links = rows.flatMap((r) => {
    const m = r.kind === 'channel' ? r.latest : hasMessage(r.item) ? r.item.message : null
    return m && !m.burnSeconds && !m.burned && !m.deletedAt ? [{ channelId: m.channelId, id: m.id, key: r.key }] : []
  })
  useReviewed.setState((s) => {
    const all = links.concat(user === s.user ? s.rows : [])
    return { user, rows: all.filter((r, i) => all.findIndex((x) => x.id === r.id) === i).slice(0, 12) }
  })
  confirmationTone()
}
const HOLD = 10000 // how long a cleared entry stays hidden while the server's list may still name it

export function rowsOf(c: CatchUp | null, gone: Record<string, number>, channels: Record<ID, MyChannel>, now = Date.now()): Row[] {
  if (!c) return []; const hidden = (s: string) => s in gone && gone[s] > now - HOLD; const out: Row[] = []
  for (const item of c.items) { const sig = sigOf(item); if (!hidden(sig)) out.push({ kind: 'item', key: keyOf(item), sig, item }) }
  const only: Row[] = [] // nothing new to list for the channel, but something I read has changed: no latest message
  for (const x of c.channels) { const sig = chSig(x), mine = channels[x.channelId]; if (hidden(sig) || !mine) continue; const edited = mine.edited ?? 0, row: Row = { kind: 'channel', key: 'c' + x.channelId, sig, ...x, edited }
    if (x.latest && !(x.latest.kind === 'system' && !mine.unread) && (mine.unread > 0 || mine.lastReadSeq < x.latest.seq)) out.push(row); else if (edited > 0) only.push({ ...row, latest: null }) }
  return [...out, ...only]
}
/** The channel an entry is in; tasks, cards and upgrade steps are in none. */
export const channelOf = (r: Row): ID | null => (r.kind === 'channel' ? r.channelId : hasMessage(r.item) ? r.item.channel.id : null)
/** The most pressing thing waiting for me in a channel. Its merely unread messages do not count. */
export const waitingIn = (rows: Row[], channel: ID) => rows.find((r) => r.kind === 'item' && channelOf(r) === channel)
/** What following a link to a channel's entries should do. A person coming back (not fresh) keeps the entry they were on. */
export function arrive(rows: Row[], channel: ID, at: string | null, fresh: boolean): { choose: string } | { keep: true } | { nothing: true } {
  if (!fresh && at && rows.some((r) => r.key === at)) return { keep: true }
  const r = waitingIn(rows, channel); return r ? { choose: r.key } : { nothing: true }
}
/** A channel that is listed for its changes alone. */
export const onlyChanged = (r: Row): boolean => r.kind === 'channel' && !r.latest
export const currentRows = () => rowsOf(get().catchUp, useQueue.getState().gone, get().channels)
export const select = (at: string | null) => useQueue.setState({ at })
export function move(dir: number) { const l = currentRows(); if (!l.length) return; const i = l.findIndex((r) => r.key === useQueue.getState().at); select(l[Math.max(0, Math.min(l.length - 1, i < 0 ? 0 : i + dir))].key) }

function hide(rows: Row[]) {
  const all = currentRows(), at = useQueue.getState().at; const going = new Set(rows.map((r) => r.key)); const i = all.findIndex((r) => r.key === at)
  const next = i < 0 ? at : (all.slice(i).find((r) => !going.has(r.key)) ?? all.slice(0, i).reverse().find((r) => !going.has(r.key)))?.key ?? null
  const now = Date.now(); useQueue.setState((s) => ({ at: next, clearedAt: now, gone: { ...Object.fromEntries(Object.entries(s.gone).filter(([, t]) => t > now - HOLD)), ...Object.fromEntries(rows.map((r) => [r.sig, now])) } })); count()
}
function unhide(rows: Row[]) { useQueue.setState((s) => { const gone = { ...s.gone }; rows.forEach((r) => delete gone[r.sig]); return { gone, at: rows[0]?.key ?? s.at } }); count() }
const count = () => set({ catchUpCount: currentRows().filter((r) => r.kind === 'item').length })

/** Runs the server side of a clear; on failure the entries come back. */
async function commit(rows: Row[], label: string, work: () => Promise<() => Promise<unknown>>) {
  hide(rows); const keys = rows.map((r) => r.key)
  try { const back = await work(); reviewed(rows); const u: Undo = { label, keys, run: async () => { unhide(rows); try { await back(); useReviewed.setState((s) => ({ rows: s.rows.filter((r) => !keys.includes(r.key)) })) } catch (e) { hide(rows); throw e } await refreshCatchUp() } }
    useQueue.setState((s) => ({ undo: [...s.undo.slice(-19), u] })); if (rows.length > 1 || label.startsWith('Replied')) toast(label, { action: { label: 'Undo', run: () => void undo(u) }, ms: 6000 })
  } catch (e) { unhide(rows); fail(e) }
}
export async function undo(u?: Undo) { const l = useQueue.getState().undo; const x = u ?? l.at(-1); if (!x || !l.includes(x)) return void (u || toast('Nothing to undo.')); useQueue.setState({ undo: l.filter((y) => y !== x) }); try { await x.run() } catch (e) { fail(e) } }

const readTo = (ch: ID, seq: number) => api.post(`/channels/${ch}/read`, { seq, keepCleared: true })
/** Clearing a direct message also reads it; so does clearing the only unread message of a channel. */
function readsChannel(m: Message, k: string): number | null { const c = get().channels[m.channelId]; if (!c || m.rootId || c.lastReadSeq >= m.seq) return null; return direct(k) || (c.unread <= 1 && c.lastSeq === m.seq) ? c.lastReadSeq : null }

async function clearMessages(items: WithMessage[]): Promise<() => Promise<unknown>> {
  const ids = items.map((i) => i.message.id); const reads = items.flatMap((i) => { const back = readsChannel(i.message, i.channel.kind); return back === null ? [] : [{ ch: i.channel.id, seq: i.message.seq, back }] }); const threads = items.flatMap((i) => (i.message.rootId ? [{ root: i.message.rootId, seq: i.message.seq }] : []))
  await api.post('/catch-up/done', { messageIds: ids })
  await Promise.allSettled([...reads.map((r) => readTo(r.ch, r.seq)), ...threads.map((t) => api.post(`/messages/${t.root}/thread/read`, { seq: t.seq }))])
  return async () => { await Promise.allSettled(reads.map((r) => readTo(r.ch, r.back))); await api.post('/catch-up/done', { messageIds: ids, undo: true }) }
}
async function finishWork(i: CatchUpItem): Promise<() => Promise<unknown>> {
  if (i.type === 'task') { await api.patch('/run-tasks/' + i.taskId, { state: 'done' }); return () => api.patch('/run-tasks/' + i.taskId, { state: 'open' }) }
  if (i.type !== 'card') return async () => {}
  const b = await api.get<{ board: Board; cards: Card[] }>('/boards/' + i.boardId); const card = b.cards.find((c) => c.id === i.cardId), done = b.board.columns.find((c) => c.done) ?? b.board.columns.at(-1)
  if (!card || !done) throw new Error('This card is no longer on the board.')
  await api.post(`/cards/${i.cardId}/move`, { columnId: done.id, position: 0 }); return () => api.post(`/cards/${i.cardId}/move`, { columnId: card.columnId, position: card.position })
}
/** Done with one entry. An acknowledgement is a statement to the sender, so it is never given by "done". */
export async function done(r: Row, label?: string) {
  if (r.kind === 'channel' && onlyChanged(r)) { hide([r]); if (!(await sawAllEdits(r.channelId, true))) { unhide([r]); fail(new Error('The changes could not be marked as seen. Try again.')) } return } // what is unread there has its own entry
  if (r.kind === 'channel') return commit([r], label ?? 'Marked read.', async () => { const c = get().channels[r.channelId], back = c?.lastReadSeq ?? 0; await Promise.all([readTo(r.channelId, Math.max(c?.lastSeq ?? 0, r.latest?.seq ?? 0)), r.edited > 0 && sawAllEdits(r.channelId)]); return () => readTo(r.channelId, back) })
  if (r.item.type === 'upgrade') return void toast('This step stays here until it is marked on the upgrade.')
  if (r.item.type === 'ack') return void toast('The sender asked for an acknowledgement. Press A to give it.')
  const i = r.item; return commit([r], label ?? (i.type === 'task' || i.type === 'card' ? 'Marked done.' : 'Cleared.'), () => (hasMessage(i) ? clearMessages([i]) : finishWork(i)))
}
export async function acknowledge(r: Row) {
  if (r.kind !== 'item' || r.item.type !== 'ack') return; const m = r.item.message; hide([r])
  try { await api.post(`/messages/${m.id}/ack`); await clearMessages([r.item]).catch(() => {}); reviewed([r]); toast('Acknowledged.', { success: true }) } catch (e) { unhide([r]); fail(e) }
}
/** Everything from this entry down that can be cleared by reading it. Acknowledgements, tasks and cards stay. */
export async function clearFrom(key: string | null) {
  const l = currentRows(); const from = l.slice(Math.max(0, l.findIndex((r) => r.key === key))); const messages = from.filter((r) => r.kind === 'item' && hasMessage(r.item) && r.item.type !== 'ack'), chans = from.filter((r) => r.kind === 'channel'); const rows = [...messages, ...chans]
  if (!rows.length) return void toast('What is left needs an acknowledgement or is a task.')
  const kept = from.length - rows.length
  await commit(rows, `Cleared ${rows.length}.${kept ? ` ${kept} still ${kept === 1 ? 'needs' : 'need'} you.` : ''}`, async () => {
    const back = messages.length ? await clearMessages(messages.map((r) => (r as Row & { kind: 'item' }).item as WithMessage)) : async () => {}
    const reads = chans.filter((r) => !onlyChanged(r)).map((r) => { const id = (r as Row & { kind: 'channel' }).channelId, c = get().channels[id]; return { id, back: c?.lastReadSeq ?? 0, seq: Math.max(c?.lastSeq ?? 0, (r as Row & { kind: 'channel' }).latest?.seq ?? 0) } })
    await Promise.all([...reads.map((x) => readTo(x.id, x.seq)), ...chans.map((r) => (r.kind === 'channel' && r.edited > 0 ? sawAllEdits(r.channelId) : null))]); return async () => { await Promise.allSettled(reads.map((x) => readTo(x.id, x.back))); await back() }
  })
}
