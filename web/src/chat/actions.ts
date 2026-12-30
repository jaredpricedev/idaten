// What a person does to messages and channels from the chat screen.
import { create } from 'zustand'
import { api } from '@/api/client'
import type { ID, Message, MyChannel, User } from '@/api/types'
import { copyText, plainText, userByName } from '@/lib/markdown'
import { clock, dayName } from '@/lib/time'
import { openPanel, usePanel } from '@/state/panel'
import { on } from '@/state/socket'
import { addUsers, deleteMessage, get, markUnread, putMessages, react, saveMessage, set, type LocalMessage } from '@/state/store'
import { ask, toast } from '@/ui'
import { bookmarkFrom } from '@/ui/UltraMotion'

export const fail = (e: unknown) => toast((e as Error)?.message || 'That did not work. Try again.', { error: true })
export const patchMessage = (id: ID, p: Partial<LocalMessage>) => set((s) => (s.messages[id] ? { messages: { ...s.messages, [id]: { ...s.messages[id], ...p } } } : {}))

/** Start the channel's call, or join the one that is running. The call dock owns everything after this. */
export async function startCall(channelId: ID) { try { const { joinCall } = await import('@/calls'); await joinCall(channelId) } catch (e) { fail(e) } }

export const permalink = (id: ID) => `${location.origin}/m/${id}`
export async function copyLink(id: ID) { if (await copyText(permalink(id))) toast('Link copied.') }
export async function copyBody(m: Message) { if (await copyText(m.body)) toast('Text copied.') }

export const isMine = (m: Message) => m.userId === get().me?.id
export const isWaiting = (m: LocalMessage) => !!m.pending || !!m.failed
export function canEdit(m: Message) {
  const w = get().settings?.editWindowSeconds ?? -1
  return isMine(m) && m.kind === 'user' && !m.deletedAt && !m.burnSeconds && !m.props.dataRemoved && !isWaiting(m) && (w < 0 || Date.now() - +new Date(m.createdAt) < w * 1000)
}
export const canDelete = (m: Message, c?: MyChannel) => !m.deletedAt && !isWaiting(m) && !c?.archivedAt && (isMine(m) || !!c?.canManage)

export const toggleReaction = (id: ID, emoji: string) => { const m = get().messages[id]; if (m) react(m, emoji).catch(fail) }
export async function toggleSaved(m: Message, source?: HTMLElement) {
  const fly = m.saved ? undefined : bookmarkFrom(m.id, source)
  try { await saveMessage(m, !m.saved); fly?.(); toast(m.saved ? 'Removed from saved.' : 'Saved for later.') } catch (e) { fail(e) }
}
export async function remind(m: Message, at: Date) { try { await saveMessage(m, true, at.toISOString()); toast(`Reminder set for ${whenText(at)}.`) } catch (e) { fail(e) } }
export async function togglePin(m: Message) {
  const on = !m.pinnedAt; patchMessage(m.id, { pinnedAt: on ? new Date().toISOString() : null })
  try { await (on ? api.put : api.del)(`/messages/${m.id}/pin`) } catch (e) { patchMessage(m.id, { pinnedAt: m.pinnedAt }); fail(e) }
}
export async function setMark(m: Message, kind: 'decision' | 'answer' | null, ended = false) {
  const said = { decision: ended ? 'Marked as an earlier decision.' : 'Marked as a decision.', answer: 'Marked as the answer.' }
  try { const r = await (kind ? api.put<Message>(`/messages/${m.id}/mark`, { kind, ended }) : api.del<Message>(`/messages/${m.id}/mark`)); putMessages([r]); toast(kind ? said[kind] : 'Mark removed.', kind ? { action: { label: 'Show the list', run: () => openPanel({ kind: 'channel', channelId: m.channelId, tab: 'decisions' }) } } : {}) } catch (e) { fail(e) }
}
/** Idaten keeps some messages up to date where they are, so they cannot move. */
export const canMove = (m: Message, c?: MyChannel) => ['user', 'bot', 'jira'].includes(m.kind) && !m.deletedAt && !m.burnSeconds && !isWaiting(m) && !m.props.runId && !m.props.upgradeId && !m.props.callId && !!c?.role && !c.archivedAt && (isMine(m) || !!c.canManage)
export async function remove(m: Message) {
  const text = plainText(m.body).split('\n')[0].slice(0, 140)
  if (!(await ask({ title: 'Delete this message?', body: text ? `“${text}” is removed for everyone.` : 'It is removed for everyone, with its files.', action: 'Delete message', danger: true }))) return
  try { await deleteMessage(m.id) } catch (e) { fail(e) }
}
export async function acknowledge(m: Message) {
  const me = get().me!.id
  try {
    await api.post(`/messages/${m.id}/ack`)
    // The socket may already have supplied the server's timestamp and other readers' acknowledgements.
    const acks = get().messages[m.id]?.acks
    if (acks && !acks.some((a) => a.userId === me)) patchMessage(m.id, { acks: [...acks, { userId: me, at: new Date().toISOString() }] })
    toast('Acknowledged.', { success: true })
  } catch (e) { fail(e) }
}

/** Channels marked unread by hand stay unread until the person leaves them. */
export const heldUnread = new Set<ID>()
export async function unreadFrom(m: Message) { heldUnread.add(m.channelId); try { await markUnread(m.channelId, m.seq); toast('Marked unread from here.') } catch (e) { heldUnread.delete(m.channelId); fail(e) } }

/** How the thread that opens next was reached: from the keyboard, the message it opens at gets the focus. */
export const arrival = { rootId: '' as ID, keys: false }
export function openThread(m: Message, focusId?: ID, keys = false) { const rootId = m.rootId ?? m.id; Object.assign(arrival, { rootId, keys }); openPanel({ kind: 'thread', rootId, focusId }) }
const newSubs = new Set<(rootId: ID) => void>()
/** For an open thread: somebody asked to see its new replies. */
export const onShowNew = (f: (rootId: ID) => void) => { newSubs.add(f); return () => { newSubs.delete(f) } }
/** The replies of a question, at the first one I have not read. An open thread goes there without being opened again. */
export function openReplies(m: Message, keys: boolean) {
  const p = usePanel.getState().panel, fresh = !!get().newReplies[m.id]
  if (fresh && p?.kind === 'thread' && p.rootId === m.id && newSubs.size) { Object.assign(arrival, { rootId: m.id, keys }); newSubs.forEach((f) => f(m.id)) } else openThread(m, undefined, fresh && keys)
}
export async function openPerson(name: string) {
  let u = userByName(name); if (!u) { try { const r = await api.get<{ items: User[] }>('/users', { q: name, limit: 5 }); addUsers(r.items); u = r.items.find((x) => x.username === name) } catch (e) { return fail(e) } }
  if (u) openPanel({ kind: 'user', userId: u.id })
}

// ───── times people pick
const at = (days: number, h: number, m = 0) => { const d = new Date(); d.setDate(d.getDate() + days); d.setHours(h, m, 0, 0); return d }
const inMinutes = (n: number) => new Date(Date.now() + n * 60000)
const monday = () => at(((8 - new Date().getDay()) % 7) || 7, 9)
export const whenText = (d: Date) => `${dayName(d)} at ${clock(d)}`.replace(/^(Today|Tomorrow)/, (x) => x.toLowerCase())
export const remindTimes = (): [string, Date][] => [['In 20 minutes', inMinutes(20)], ['In 1 hour', inMinutes(60)], ['In 3 hours', inMinutes(180)], ['Tomorrow at 9:00', at(1, 9)], ['Next Monday at 9:00', monday()]]
export const sendTimes = (): [string, Date][] => [...(new Date().getHours() < 13 ? [['This afternoon at 13:00', at(0, 13)] as [string, Date]] : []), ['Tomorrow at 9:00', at(1, 9)], ['Next Monday at 9:00', monday()]]
export const localInput = (d: Date) => new Date(+d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16)

// ───── how many people a channel has
const useCounts = create<Record<ID, number>>(() => ({})); const wanted = new Set<ID>()
async function count(id: ID) { try { const r = await api.get<{ total?: number }>(`/channels/${id}/members`, { limit: 1 }); if (r.total !== undefined) useCounts.setState({ [id]: r.total }) } catch { /* shown without a number */ } }
for (const [t, d] of [['channel.member_added', 1], ['channel.member_removed', -1]] as const) on(t, (e: { channelId: ID }) => useCounts.setState((s) => (s[e.channelId] === undefined ? {} : { [e.channelId]: Math.max(0, s[e.channelId] + d) })))
on('hello', () => { for (const id of wanted) void count(id) })
export function useMemberCount(id: ID): number | undefined { const n = useCounts((s) => s[id]); if (!wanted.has(id)) { wanted.clear(); wanted.add(id); queueMicrotask(() => void count(id)) } return n }
