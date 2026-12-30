// Things a person does to channels and to their own status, from any menu.
import { address } from '@/lib/host'
import { api } from '@/api/client'
import type { ID, MyChannel, User } from '@/api/types'
import { ask, toast } from '@/ui'
import { channelTitle, get, set, signOut as endSession } from '@/state/store'
import { fail } from './hooks'
import { chunks, muteChange, mutedSaid } from './mute'

const put = (id: ID, p: Partial<MyChannel>) => set((s) => (s.channels[id] ? { channels: { ...s.channels, [id]: { ...s.channels[id], ...p } } } : {}))
/** Change something on a channel at once, and put it back if the server refuses. */
async function change(id: ID, p: Partial<MyChannel>, send: () => Promise<unknown>) {
  const c = get().channels[id]; if (!c) return false; const old = Object.fromEntries(Object.keys(p).map((k) => [k, c[k as keyof MyChannel]])) as Partial<MyChannel>
  put(id, p); try { await send(); return true } catch (e) { put(id, old); fail(e); return false }
}
export const setMine = (id: ID, p: Partial<Pick<MyChannel, 'notify' | 'muted' | 'hidden'>>) => change(id, p, () => api.patch(`/channels/${id}/me`, p))
/** Marks read up to the newest message; returns the seq to go back to. */
export async function markChannelRead(id: ID) { const c = get().channels[id]; if (!c) return 0; const back = c.lastReadSeq; await change(id, { lastReadSeq: c.lastSeq, unread: 0, mentionCount: 0 }, () => api.post(`/channels/${id}/read`, { seq: c.lastSeq })); return back }
export async function leaveChannel(id: ID) {
  const c = get().channels[id]; if (!c) return
  if (c.kind === 'private' && !(await ask({ title: `Leave ${c.name}?`, body: 'This channel is private. Someone in it must add you before you can come back.', action: 'Leave channel', danger: true }))) return
  try {
    await api.post(`/channels/${id}/leave`); set((s) => { const { [id]: _, ...channels } = s.channels; return { channels } })
    toast(`You left ${c.name}.`, c.kind === 'public' ? { action: { label: 'Rejoin', run: () => void api.post(`/channels/${id}/join`).catch(fail) } } : {}); return true
  } catch (e) { fail(e) }
}
export async function copy(text: string, said: string) { try { await navigator.clipboard.writeText(text); toast(said) } catch { toast('The browser did not allow copying. Copy the address from the address bar.', { error: true }) } }
export const copyLink = (path: string) => copy(address(path), 'Link copied.')
export async function setStatus(p: { manualStatus?: '' | 'away' | 'dnd' | 'offline'; emoji: string; text: string; until: string | null }) {
  const me = get().me!; const old = { presence: me.presence, statusEmoji: me.statusEmoji, statusText: me.statusText, statusUntil: me.statusUntil }
  const now = { ...(p.manualStatus !== undefined ? { presence: (p.manualStatus || 'online') as User['presence'] } : {}), statusEmoji: p.emoji, statusText: p.text, statusUntil: p.until }
  const show = (x: Partial<User>) => set((s) => ({ me: { ...s.me!, ...x }, users: { ...s.users, [me.id]: { ...s.users[me.id], ...x } } }))
  show(now); try { await api.put('/me/status', { manualStatus: p.manualStatus ?? (me.presence === 'dnd' ? 'dnd' : ''), emoji: p.emoji, text: p.text, until: p.until }); return true } catch (e) { show(old); fail(e); return false }
}
export const setPresence = (manualStatus: '' | 'away' | 'dnd') => { const m = get().me!; return setStatus({ manualStatus, emoji: m.statusEmoji, text: m.statusText, until: m.statusUntil }) }
export const titleOf = (id: ID) => { const c = get().channels[id]; return c ? channelTitle(c) : 'a channel' }
/** Stops push to this browser first, so the next person at this computer does not get my messages. */
export async function signOut() {
  await Promise.race([(async () => { if ('serviceWorker' in navigator && 'PushManager' in window) await (await import('@/settings/push')).disablePush() })().catch(() => {}), new Promise((r) => setTimeout(r, 2500))])
  try { await endSession() } catch (e) { fail(e) }
}

/** Mutes or unmutes several at once: shown in one step, and put back if the server refuses. Returns what changed. */
export async function muteMany(ids: ID[], muted: boolean): Promise<ID[]> {
  const todo = muteChange(get().channels, ids, muted); if (!todo.length) return []
  const show = (list: ID[], v: boolean) => set((s) => { const channels = { ...s.channels }; for (const i of list) if (channels[i]) channels[i] = { ...channels[i], muted: v }; return { channels } })
  show(todo, muted); const done: ID[] = []
  try { for (const part of chunks(todo, 500)) { await api.put('/me/muted', { channelIds: part, muted }); done.push(...part) } } catch (e) { show(todo.slice(done.length), !muted); fail(e) }
  return done
}
/** Mutes and unmutes, then says what happened and offers to put it back exactly as it was. */
export async function applyMutes(mute: ID[], unmute: ID[]) {
  const [on, off] = await Promise.all([muteMany(mute, true), muteMany(unmute, false)])
  if (on.length || off.length) toast(mutedSaid(on.length, off.length), { action: { label: 'Undo', run: () => void Promise.all([muteMany(on, false), muteMany(off, true)]) }, ms: 8000 })
}
