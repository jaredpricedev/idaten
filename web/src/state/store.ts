// All shared client state. Components read with useStore(selector) and change things through the functions below,
// so socket events and local actions meet in one place.
import { create } from 'zustand'
import { hasDelayed } from './delayed'
import { useShallow } from 'zustand/react/shallow'
import { api, Failure, setSignedOut } from '@/api/client'
import type { CatchUp, Channel, ChannelEdits, Draft, Group, ID, Me, Message, MessagePage, MyChannel, Prefs, PublicSettings, SidebarSection, Team, ThreadSummary, User } from '@/api/types'
import { countNew, fromPage, mergeEdits, MOST_EDITS, onlySeen, sawIt, seenThrough, tellsMe, unseen, withReply, without, type Edits, type NewReplies } from './changes'
import { usePanel } from './panel'
import { inPractice, isMadeUp, leave } from '@/practice/on'
import { connect, disconnect, on, send } from './socket'

export interface LocalMessage extends Message { pending?: boolean; failed?: string }
export interface Timeline { ids: ID[]; loaded: boolean; loading: boolean; hasOlder: boolean; hasNewer: boolean; error?: string }
export interface ThreadInfo { following: boolean; lastReadSeq: number }
export interface State {
  phase: 'loading' | 'signed-out' | 'ready' | 'failed'; error: string
  settings: PublicSettings | null; me: Me | null
  teams: Record<ID, Team>; channels: Record<ID, MyChannel>; sections: Record<ID, SidebarSection[]>; users: Record<ID, User>; groups: Record<ID, Group>
  emoji: Record<string, ID> // custom name → file id
  drafts: Record<string, Draft> // key: channelId or channelId:rootId
  messages: Record<ID, LocalMessage>; timelines: Record<ID, Timeline>; threads: Record<ID, Timeline>
  threadUnread: number; catchUpCount: number; catchUp: CatchUp | null // last loaded list
  typing: Record<string, Record<ID, number>> // channelId[:rootId] → userId → expiry
  threadInfo: Record<ID, ThreadInfo> // root id → my place in that thread
  myCall: ID | null // channel whose call I am in, from this tab
  viewing: ID | null // channel on screen
  receipts: Record<ID, Record<ID, number>> // channel or thread root → person → read up to this seq; only where receipts are on
  newFrom: Record<ID, number> // channelId → seq the "New" line sits after, fixed while the channel stays open
  newReplies: Record<ID, NewReplies> // question → replies of others I have not read
  answers: NonNullable<MessagePage['answers']> // question → its answer in short, where the reply itself is not loaded
  edits: Record<ID, Edits> // channelId → what changed since I read it, kept while the channel stays open
}
export const useStore = create<State>(() => ({ phase: 'loading', error: '', settings: null, me: null, teams: {}, channels: {}, sections: {}, users: {}, groups: {}, emoji: {}, drafts: {}, messages: {}, timelines: {}, threads: {}, threadUnread: 0, catchUpCount: 0, catchUp: null, typing: {}, threadInfo: {}, myCall: null, viewing: null, receipts: {}, newFrom: {}, newReplies: {}, answers: {}, edits: {} }))
export const useShared = <T,>(f: (s: State) => T) => useStore(useShallow(f))
export const get = useStore.getState
export const set = useStore.setState
export const useMe = () => useStore((s) => s.me!)
export const useUser = (id?: ID | null) => useStore((s) => (id ? s.users[id] : undefined))
export const can = (p: string) => { const m = get().me; return !!m && (m.permissions.includes('*') || m.permissions.includes(p)) }
const byId = <T extends { id: ID }>(l: T[]) => Object.fromEntries(l.map((x) => [x.id, x])) as Record<ID, T>
const patch = <T,>(m: Record<ID, T>, id: ID, p: Partial<T>) => (m[id] ? { ...m, [id]: { ...m[id], ...p } } : m)
export const draftKey = (c: ID, r?: ID | null) => (r ? c + ':' + r : c)
/** The face of a message: the person, or the name and picture a webhook or bot gave itself. Props for Avatar. */
export const faceOf = (m: Pick<Message, 'props'>, user?: User | null) => { const n = m.props?.overrideName, i = m.props?.overrideIcon; return { user: n ? { id: n, username: n, displayName: n, avatarFileId: null } : user, src: i?.startsWith('/') ? i : undefined } }
export const displayName = (u?: Pick<User, 'displayName' | 'username'> | null) => u?.displayName || u?.username || 'Unknown'
export function channelTitle(c: Pick<MyChannel, 'kind' | 'name'> & { memberIds?: ID[] }, s = get()): string {
  if (c.kind !== 'dm' && c.kind !== 'group') return c.name
  const o = (c.memberIds ?? []).filter((i) => i !== s.me?.id); return o.length ? o.map((i) => displayName(s.users[i])).join(', ') : displayName(s.me) + ' (you)'
}
/** Does this channel show up in a team: its own, or one it is shared with. */
export const inTeam = (c: Pick<Channel, 'teamId' | 'sharedTeamIds'>, team: ID | null | undefined) => !!team && (c.teamId === team || !!c.sharedTeamIds?.includes(team))
/** The team I work in when I am in this channel: its own when I am in it, else the one it reaches me through. */
export const myTeamIn = (c: Pick<Channel, 'teamId' | 'sharedTeamIds'> | undefined, s = get()): ID | null => (!c?.teamId ? null : [c.teamId, ...(c.sharedTeamIds ?? [])].find((t) => s.teams[t]?.role) ?? c.teamId)

// ───── start
interface Bootstrap { me: Me; teams: Team[]; channels: MyChannel[]; sections: Record<ID, SidebarSection[]>; users: User[]; drafts: Draft[]; groups: Group[]; emoji: { name: string; fileId: ID }[]; eventId: number; threadUnread: number; catchUpCount: number }
async function load(): Promise<number> {
  const b = await api.get<Bootstrap>('/bootstrap')
  set((s) => ({ phase: 'ready', me: b.me, teams: byId(b.teams), channels: byId(b.channels), sections: b.sections, users: { ...s.users, ...byId(b.users), [b.me.id]: b.me }, groups: byId(b.groups), emoji: Object.fromEntries(b.emoji.map((e) => [e.name, e.fileId])), drafts: { ...Object.fromEntries(b.drafts.map((d) => [draftKey(d.channelId, d.rootId), d]).filter(([k]) => !unsaved.has(k as string))), ...Object.fromEntries([...unsaved.keys()].flatMap((k) => (s.drafts[k] ? [[k, s.drafts[k]]] : []))) }, threadUnread: b.threadUnread, catchUpCount: b.catchUpCount }))
  return b.eventId
}
export async function start() {
  setSignedOut(() => { disconnect(); set({ phase: 'signed-out', me: null }) })
  try {
    set({ settings: await api.get<PublicSettings>('/public') })
    const id = await load()
    connect(id, async () => { // fell too far behind: drop cached timelines and read again what is on screen, which stays up meanwhile
      const e = await load(); const { viewing, timelines, edits } = get(), p = usePanel.getState().panel, here = viewing ? timelines[viewing] : undefined; counted.clear()
      set({ timelines: here?.loaded ? { [viewing!]: here } : {}, threads: {} })
      if (viewing) await (here?.loaded ? rereadTimeline(viewing) : loadTimeline(viewing))
      await Promise.all([...(p?.kind === 'thread' ? [loadThread(p.rootId)] : []), ...Object.keys(edits).map((c) => (get().channels[c]?.edited ? loadEdits(c) : setEdits(c, onlySeen(edits[c]), 0)))]); return e
    })
  } catch (e) { if ((e as Failure).status === 401) set({ phase: 'signed-out' }); else set({ phase: 'failed', error: (e as Error).message }) }
}
export async function signOut() { if (inPractice) return leave(); const r = await api.post<{ redirect: string }>('/auth/logout'); disconnect(); sessionStorage.setItem('idaten.signed-out', '1'); location.assign(r?.redirect || '/') }

// ───── people
const wanted = new Set<ID>(); let wantTimer = 0
/** Ask for people we have not seen; batched. */
export function need(ids: (ID | null | undefined)[]) {
  const { users } = get(); for (const i of ids) if (i && !users[i]) wanted.add(i)
  if (wanted.size && !wantTimer) wantTimer = window.setTimeout(async () => { const l = [...wanted].slice(0, 100); l.forEach((i) => wanted.delete(i)); wantTimer = 0; try { const r = await api.get<{ items: User[] }>('/users/by-ids', { ids: l.join(',') }); addUsers(r.items) } catch { /* shown as Unknown */ } if (wanted.size) need([]) }, 30)
}
// Every page of messages repeats its authors; an unchanged person keeps the same object, so rows showing them do not redraw.
// Field by field: a live event names the same fields in another order than a page does.
const samePerson = (a: User, b: User) => (Object.keys(b) as (keyof User)[]).every((k) => a[k] === b[k] || JSON.stringify(a[k]) === JSON.stringify(b[k]))
export const addUsers = (l: User[]) => { const { users } = get(); const news = l.filter((u) => { const o = users[u.id]; return !o || !samePerson(o, u) }); if (news.length) set((s) => ({ users: { ...s.users, ...byId(news) } })) }
export async function savePrefs(p: Prefs) { const old = get().me!; set({ me: { ...old, prefs: { ...old.prefs, ...p } } }); applyPrefs(); try { await api.patch('/me', { prefs: p }) } catch (e) { set({ me: old }); applyPrefs(); throw e } }
export function applyPrefs() {
  const p = get().me?.prefs ?? {}; const dark = p.theme === 'dark' || ((p.theme ?? 'system') === 'system' && matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'; document.documentElement.dataset.density = p.density ?? 'comfortable'
  const d = document.documentElement.dataset
  d.ultra = p.ultra ? 'on' : 'off'
  d.incident = p.incidentMode ? 'on' : 'off'
  d.motion = p.ultra && !p.ultraPaused && !p.incidentMode && !matchMedia('(prefers-reduced-motion: reduce)').matches ? 'ultra' : 'standard'
}

// ───── messages
const EMPTY: Timeline = { ids: [], loaded: false, loading: false, hasOlder: false, hasNewer: false }
export const emptyTimeline = EMPTY
type Key = 'timelines' | 'threads'
const seqOf = (id: ID) => { const m = get().messages[id]; return m?.pending || m?.failed ? Infinity : (m?.seq ?? 0) }
// Unsent messages have no seq: they sit at the end in the order they were written.
const sorted = (ids: Iterable<ID>) => { const { messages } = get(); const at = (i: ID) => messages[i]?.createdAt ?? ''; return [...new Set(ids)].map((i) => [i, seqOf(i)] as const).sort(([a, x], [b, y]) => (x === y ? 0 : x - y) || at(a).localeCompare(at(b)) || (a < b ? -1 : 1)).map(([i]) => i) }
/** Messages that arrived by socket while a page was loading. */
const since = (l: Message[], fits: (m: Message) => boolean) => { const after = l.at(-1)?.seq ?? 0; return Object.values(get().messages).filter((m) => m.seq > after && !m.deletedAt && fits(m)).map((m) => m.id) }
const inChannel = (ch: ID) => (m: Message) => m.channelId === ch && (!m.rootId || !!m.props?.broadcast)
/** Broadcast copies of a burn-on-read message never carry its text; keep what this reader has already been shown. */
const revealed = (n: Message, o?: LocalMessage): Message => (o && n.burnSeconds && n.burned && !o.burned && (o.body || o.files.length) ? { ...n, body: o.body, files: o.files, props: o.props, burned: false, expiresAt: o.expiresAt } : n)
export function putMessages(l: Message[]) { if (!l.length) return; set((s) => { const m = { ...s.messages }; for (const x of l) { const o = m[x.id]; m[x.id] = o ? { ...x, saved: x.saved || o.saved } : x }; return { messages: m } }); need(l.flatMap((m) => [m.userId, ...(m.repliers ?? []), m.props?.mark?.by, m.props?.moved?.by])) }
/** A page of a channel: its messages, and what it says about the replies and answers that are not in it. */
export function putPage(p: MessagePage) {
  const late = outrun(p); addUsers(p.users); putMessages(p.messages); putSaid(p, p.messages.map((m) => m.id).filter((i) => !late.includes(i))); if (late.length) recount(late)
}
const setLine = (k: Key, id: ID, p: Partial<Timeline>) => set((s) => ({ [k]: { ...s[k], [id]: { ...(s[k][id] ?? EMPTY), ...p } } }) as Partial<State>)

/** Load the newest page, or the page around a seq for permalinks. */
export async function loadTimeline(ch: ID, around?: number) {
  const t = get().timelines[ch]; if (t?.loading || (t?.loaded && !around && !t.hasNewer)) return
  setLine('timelines', ch, { loading: true, error: undefined })
  try { const p = await api.get<MessagePage>(`/channels/${ch}/messages`, { limit: 50, around }); putPage(p)
    const pend = (get().timelines[ch]?.ids ?? []).filter((i) => { const m = get().messages[i]; return m?.pending || m?.failed })
    setLine('timelines', ch, { ids: sorted([...p.messages.map((m) => m.id), ...pend, ...(p.hasNewer ? [] : since(p.messages, inChannel(ch)))]), loaded: true, loading: false, hasOlder: p.hasOlder, hasNewer: p.hasNewer })
  } catch (e) { setLine('timelines', ch, { loading: false, error: (e as Error).message }) }
}
/** Reads the part of a channel that is on screen again, keeping the rows that are still there. */
async function rereadTimeline(ch: ID) {
  const t = get().timelines[ch]; if (!t?.loaded) return
  const seqs = t.ids.map((i) => get().messages[i]?.seq ?? 0).filter(Boolean)
  setLine('timelines', ch, { ids: t.ids.filter((i) => get().messages[i]) })
  try { const p = await api.get<MessagePage>(`/channels/${ch}/messages`, { limit: Math.min(200, Math.max(50, t.ids.length)), ...(t.hasNewer && seqs.length ? { around: seqs[seqs.length >> 1] } : {}) }); putPage(p)
    const pend = (get().timelines[ch]?.ids ?? []).filter((i) => { const m = get().messages[i]; return m?.pending || m?.failed })
    setLine('timelines', ch, { ids: sorted([...p.messages.map((m) => m.id), ...pend, ...(p.hasNewer ? [] : since(p.messages, inChannel(ch)))]), hasOlder: p.hasOlder, hasNewer: p.hasNewer })
  } catch { setLine('timelines', ch, { loaded: false }); void loadTimeline(ch) }
}
export async function loadMore(ch: ID, dir: 'older' | 'newer') {
  const t = get().timelines[ch]; if (!t?.loaded || t.loading || !(dir === 'older' ? t.hasOlder : t.hasNewer)) return
  const real = t.ids.filter((i) => seqOf(i) !== Infinity); const edge = dir === 'older' ? real[0] : real.at(-1); if (!edge) return
  setLine('timelines', ch, { loading: true })
  try { const p = await api.get<MessagePage>(`/channels/${ch}/messages`, { limit: 50, [dir === 'older' ? 'before' : 'after']: seqOf(edge) }); putPage(p)
    setLine('timelines', ch, { ids: sorted([...get().timelines[ch].ids, ...p.messages.map((m) => m.id), ...(dir === 'newer' && !p.hasNewer ? since(p.messages.length ? p.messages : [get().messages[edge]], inChannel(ch)) : [])]), loading: false, ...(dir === 'older' ? { hasOlder: p.hasOlder } : { hasNewer: p.hasNewer }) })
  } catch (e) { setLine('timelines', ch, { loading: false, error: (e as Error).message }) }
}
export async function loadThread(root: ID) {
  setLine('threads', root, { loading: true, error: undefined })
  try { let after = 0; const ids: ID[] = []; for (;;) { const p = await api.get<MessagePage & { thread?: ThreadSummary }>(`/messages/${root}/thread`, { limit: 200, after }); addUsers(p.users); putMessages(p.messages); if (p.thread && !after) { const { following, lastReadSeq } = p.thread; set((s) => ({ threadInfo: { ...s.threadInfo, [root]: { following, lastReadSeq } } })) } ids.push(...p.messages.map((m) => m.id)); if (!p.hasNewer || !p.messages.length) break; after = p.messages.at(-1)!.seq }
    const pend = (get().threads[root]?.ids ?? []).filter((i) => { const m = get().messages[i]; return m?.pending || m?.failed })
    setLine('threads', root, { ids: sorted([...ids.filter((i) => i !== root), ...pend, ...since(ids.map((i) => get().messages[i]).filter((m) => m && m.id !== root), (m) => m.rootId === root)]), loaded: true, loading: false })
  } catch (e) { setLine('threads', root, { loading: false, error: (e as Error).message }) }
}
export interface Outgoing { channelId: ID; rootId?: ID | null; body: string; fileIds?: ID[]; files?: Message['files']; priority?: Message['priority']; ackRequested?: boolean; persistent?: boolean; burnSeconds?: number | null; broadcast?: boolean }
/** Shows at once, sends with an idempotency key, and keeps retrying while offline, so a message is never lost or doubled. */
export async function sendMessage(o: Outgoing, retryId?: string): Promise<void> {
  const me = get().me!; const cid = retryId ?? crypto.randomUUID()
  const local: LocalMessage = { id: cid, seq: 0, channelId: o.channelId, userId: me.id, rootId: o.rootId ?? null, kind: 'user', body: o.body, props: o.broadcast ? { broadcast: true } : {}, priority: o.priority ?? '', ackRequested: !!o.ackRequested, persistent: !!o.persistent, burnSeconds: o.burnSeconds ?? null, burned: false, expiresAt: null, clientId: cid, pinnedAt: null, replyCount: 0, lastReplyAt: null, repliers: [], editedAt: null, deletedAt: null, createdAt: new Date().toISOString(), files: o.files ?? [], reactions: [], acks: [], saved: false, pending: true }
  set((s) => ({ messages: { ...s.messages, [cid]: local } })); outbox.set(cid, o); place(local)
  for (let i = 0; ; i++) {
    try { const m = await api.post<Message>(`/channels/${o.channelId}/messages`, { body: o.body, rootId: o.rootId, fileIds: o.fileIds, priority: o.priority, ackRequested: o.ackRequested, persistent: o.persistent, burnSeconds: o.burnSeconds, broadcast: o.broadcast, clientId: cid }); outbox.delete(cid); arrive(m); return }
    catch (e) { const f = e as Failure; if ((f.status === 0 || f.status === 429 || f.status >= 500) && i < 8) { await new Promise((r) => setTimeout(r, Math.min(15000, 800 * 2 ** i))); continue }
      set((s) => ({ messages: patch(s.messages, cid, { pending: false, failed: f.message }) })); return }
  }
}
const outbox = new Map<string, Outgoing>()
export const hasUnsent = () => outbox.size > 0 || hasDelayed()
export const retrySend = (id: ID) => { const o = outbox.get(id); if (o) void sendMessage(o, id) }
export function discardFailed(id: ID) { outbox.delete(id); const m = get().messages[id]; if (m) drop(m) }
function place(m: LocalMessage) {
  const s = get()
  if (m.rootId) { if (s.threads[m.rootId]?.loaded) setLine('threads', m.rootId, { ids: sorted([...s.threads[m.rootId].ids, m.id]) }); if (!m.props?.broadcast) return }
  const t = s.timelines[m.channelId]; if (t?.loaded && !t.hasNewer) setLine('timelines', m.channelId, { ids: sorted([...t.ids, m.id]) })
}
function drop(m: LocalMessage) { const f = (t?: Timeline) => t && { ...t, ids: t.ids.filter((i) => i !== m.id) }; set((s) => { const x: Partial<State> = {}; if (s.timelines[m.channelId]) x.timelines = { ...s.timelines, [m.channelId]: f(s.timelines[m.channelId])! }; if (m.rootId && s.threads[m.rootId]) x.threads = { ...s.threads, [m.rootId]: f(s.threads[m.rootId])! }; const { [m.id]: _, ...rest } = s.messages; return { ...x, messages: rest } }) }
/** A real message replaces its local copy; safe to call twice (HTTP reply and socket event race). */
function arrive(m: Message) { const mine = m.clientId && m.userId === get().me?.id ? get().messages[m.clientId] : undefined; if (mine) { drop(mine); outbox.delete(m.clientId!); if (m.burned) m = revealed(m, mine) } putMessages([revealed(m, get().messages[m.id])]); place(m)
  if (m.rootId && m.userId === get().me?.id) set((s) => ({ threadInfo: patch(s.threadInfo, m.rootId!, { lastReadSeq: m.seq, ...(s.me!.prefs.threadFollowOnReply === false ? {} : { following: true }) }) }))
  if (m.rootId && m.userId === get().me?.id) readReplies(m.rootId, m.seq) // whoever answers has read what is above
}

export const editMessage = async (id: ID, body: string) => putMessages([await api.patch<Message>('/messages/' + id, { body })])
export const deleteMessage = (id: ID) => api.del('/messages/' + id)
export async function react(m: Message, emoji: string) {
  const me = get().me!.id; const has = m.reactions.find((r) => r.emoji === emoji)?.userIds.includes(me); const old = m.reactions
  const next = has ? old.map((r) => r.emoji === emoji ? { ...r, userIds: r.userIds.filter((u) => u !== me) } : r).filter((r) => r.userIds.length) : old.some((r) => r.emoji === emoji) ? old.map((r) => r.emoji === emoji ? { ...r, userIds: [...r.userIds, me] } : r) : [...old, { emoji, userIds: [me] }]
  set((s) => ({ messages: patch(s.messages, m.id, { reactions: next }) }))
  try { await (has ? api.del : api.put)(`/messages/${m.id}/reactions/${encodeURIComponent(emoji)}`) } catch (e) { set((s) => ({ messages: patch(s.messages, m.id, { reactions: old }) })); throw e }
}
export async function saveMessage(m: Message, saved: boolean, remindAt?: string | null, ifNoReply = false) { await (saved ? api.put(`/messages/${m.id}/saved`, { remindAt: remindAt ?? null, ifNoReply }) : api.del(`/messages/${m.id}/saved`)); set((s) => ({ messages: patch(s.messages, m.id, { saved }) })) }

// ───── reading
export async function followThread(root: ID, following: boolean) {
  const old = get().threadInfo[root]; set((s) => ({ threadInfo: { ...s.threadInfo, [root]: { lastReadSeq: old?.lastReadSeq ?? 0, following } } }))
  try { await api.put(`/messages/${root}/follow`, { following }) } catch (e) { set((s) => ({ threadInfo: { ...s.threadInfo, [root]: old ?? { lastReadSeq: 0, following: !following } } })); throw e }
}
export function markThreadRead(root: ID, seq: number) { readReplies(root, seq); const i = get().threadInfo[root]; if (!i || i.lastReadSeq >= seq) return; set((s) => ({ threadInfo: patch(s.threadInfo, root, { lastReadSeq: seq }) })); api.post(`/messages/${root}/thread/read`, { seq }).catch(() => {}) }
export function openChannel(ch: ID | null) {
  const s = get(); const c = ch ? s.channels[ch] : null; if (s.viewing && s.viewing !== ch) leaveReplies(s.viewing); placeAt = c?.lastReadSeq ?? 0
  set({ viewing: ch, newFrom: c ? { ...s.newFrom, [c.id]: c.unread ? c.lastReadSeq : -1 } : s.newFrom }); if (!isMadeUp(ch)) send('view', { channelId: ch })
}
const readTimers = new Map<ID, number>()
/** Mark read up to seq. Call when the newest message is actually on screen and the window is focused. */
export function markRead(ch: ID, seq: number) {
  const c = get().channels[ch]; if (!c || (c.lastReadSeq >= seq && !c.unread && !c.mentionCount)) return
  set((s) => ({ channels: patch(s.channels, ch, { lastReadSeq: seq, unread: 0, mentionCount: 0 }) })); clearTimeout(readTimers.get(ch)); readTimers.set(ch, window.setTimeout(() => api.post(`/channels/${ch}/read`, { seq }).catch(() => {}), 250))
}
export async function markUnread(ch: ID, seq: number) { set((s) => ({ newFrom: { ...s.newFrom, [ch]: seq - 1 } })); await api.post(`/channels/${ch}/read`, { seq: seq - 1 }) }
// ───── read receipts
export const loadReceipts = (ch: ID, root?: ID) => { const key = root ?? ch; return api.get<{ since: number | null; items: { userId: ID; seq: number }[] }>(`/channels/${ch}/receipts`, { root }).then((r) => { need(r.items.map((x) => x.userId)); set((s) => ({ receipts: { ...s.receipts, [key]: Object.fromEntries(r.items.map((x) => [x.userId, x.seq])) } })) }) }
const readTo = (key: ID, l: { userId: ID; seq: number }[]) => set((s) => (s.receipts[key] ? { receipts: { ...s.receipts, [key]: { ...s.receipts[key], ...Object.fromEntries(l.map((x) => [x.userId, x.seq])) } } } : {}))

export async function refreshCatchUp() {
  const c = await api.get<CatchUp>('/catch-up'); addUsers(c.users)
  set((s) => ({ catchUp: c, catchUpCount: c.items.length, channels: c.channels.reduce((m, x) => (m[x.channelId] && !s.edits[x.channelId] && x.edited !== undefined && x.edited !== m[x.channelId].edited ? patch(m, x.channelId, { edited: x.edited }) : m), s.channels) })); return c
}

// ───── new replies on a question
const pageAt = new Map<ID, number>() // question → its last reply when a page counted them
const repliesTo = (root: ID) => Object.values(get().messages).filter((m) => m.rootId === root)
const setNew = (root: ID, n: NewReplies | undefined) => set((s) => { const l = fromPage(s.newReplies, n ? { [root]: n } : {}, [root]); return l === s.newReplies ? s : { newReplies: l } })
const time = (t?: string | null) => (t ? +new Date(t) : 0)
/** Questions that got a reply by socket while this page was on its way: what the page counts for them is too old. */
const outrun = (p: MessagePage) => { const { messages } = get(); return p.messages.filter((m) => time(messages[m.id]?.lastReplyAt) > time(m.lastReplyAt)).map((m) => m.id) }
function putSaid(p: MessagePage, ids: ID[]) {
  for (const m of p.messages) if (m.lastReplyAt && ids.includes(m.id)) pageAt.set(m.id, time(m.lastReplyAt))
  const s = get(), me = s.me!.id, said = p.newReplies && { ...p.newReplies }
  // The server may not have heard yet that I read this thread a moment ago.
  if (said) for (const [root, n] of Object.entries(said)) { const read = s.threadInfo[root]?.lastReadSeq ?? 0, first = s.messages[n.first]; if (first && first.seq <= read) { const left = countNew(repliesTo(root), me, read); if (left) said[root] = left; else delete said[root] } }
  const newReplies = fromPage(s.newReplies, said, ids), answers = fromPage(s.answers, p.answers, ids)
  if (newReplies !== s.newReplies || answers !== s.answers) set({ newReplies, answers })
}
const doubt = new Set<ID>(); let doubtTimer = 0
/** Asks the server again how much is new on these questions; for the few cases that cannot be told from here. */
function recount(roots: ID[], after = 300) {
  for (const r of roots) doubt.add(r); if (!doubt.size) return; clearTimeout(doubtTimer)
  doubtTimer = window.setTimeout(async () => { const l = [...doubt].slice(0, 10); doubt.clear()
    for (const r of l) { const m = get().messages[r]; if (m) try { putSaid(await api.get<MessagePage>(`/channels/${m.channelId}/messages`, { around: m.seq, limit: 1 }), [r]) } catch { /* the next page says it */ } }
  }, after)
}
/** This thread is read up to seq. */
function readReplies(root: ID, seq: number) {
  const s = get(), old = s.newReplies[root]; if (!old) return
  const me = s.me!.id, known = repliesTo(root), first = s.messages[old.first]
  // Everything after seq is known here if the thread is loaded, if every new reply came by socket, or if I just wrote the one at seq.
  const all = s.threads[root]?.loaded || (!!first && (countNew(known, me, first.seq - 1)?.count ?? 0) >= old.count) || known.some((m) => m.seq === seq && m.userId === me)
  if (all) setNew(root, countNew(known, me, seq)); else recount([root])
}
let placeAt = 0 // where I had read to when I opened the channel that is on screen
/** Reading on in a channel also passes the threads I do not follow. That is settled after I leave, not under my eyes, and
 * with one question to the server about the part that is loaded here. */
function leaveReplies(ch: ID) {
  const s = get(), read = s.channels[ch]?.lastReadSeq ?? 0, t = s.timelines[ch]; if (read <= placeAt || !t?.loaded) return
  const passed = (r: ID) => { const f = s.messages[s.newReplies[r]?.first ?? '']; return !!s.newReplies[r] && !s.threadInfo[r]?.following && !(f && f.seq > read) }
  if (!t.ids.some(passed)) return
  const middle = t.hasNewer ? s.messages[t.ids[t.ids.length >> 1]]?.seq : undefined
  setTimeout(async () => { try { const p = await api.get<MessagePage>(`/channels/${ch}/messages`, { limit: Math.min(200, Math.max(50, t.ids.length)), around: middle }), late = outrun(p); putSaid(p, p.messages.map((m) => m.id).filter((i) => !late.includes(i))) } catch { /* the next page says it */ } }, 1200)
}

// ───── edits to what I have read
const seenEdits = new Map<ID, string>() // message → the time of its last edit that I saw; the newest 500
const noteSeen = (id: ID, at: string) => { seenEdits.delete(id); seenEdits.set(id, at); if (seenEdits.size > 500) seenEdits.delete(seenEdits.keys().next().value!) }
const listed = new Map<ID, { items: ChannelEdits['items']; end: number }>() // channel → the server's list as last asked for
const behind = new Set<ID>() // channels where something changed after that list
const counted = new Set<ID>() // messages counted for a channel that is not open, so that a second edit is not a second message
const watching = new Map<ID, number>(), asking = new Map<ID, Promise<void>>(), telling = new Map<ID, number>()
const setEdits = (ch: ID, e: Edits | undefined, edited?: number) => set((s) => ({ edits: e ? { ...s.edits, [ch]: e } : without(s.edits, [ch]), ...(edited !== undefined && s.channels[ch] && s.channels[ch].edited !== edited ? { channels: patch(s.channels, ch, { edited }) } : {}) }))
const askEdits = async (ch: ID) => { behind.delete(ch); const r = await api.get<ChannelEdits>(`/channels/${ch}/edits`); listed.set(ch, { items: r.items, end: r.position }); return r }
export function loadEdits(ch: ID): Promise<void> {
  const busy = asking.get(ch); if (busy) return busy
  const began = Date.now(), p = askEdits(ch).then((r) => {
    addUsers(r.users); putMessages(r.items.flatMap((x) => (x.root ? [x.root, x.message] : [x.message]))); for (const x of r.items) counted.delete(x.message.id)
    const e = mergeEdits(r.items, get().edits[ch], seenEdits, began); setEdits(ch, watching.has(ch) ? e : undefined, unseen(e)); if (r.items.length && !unseen(e)) tell(ch)
  }, () => { behind.add(ch) }).finally(() => asking.delete(ch))
  asking.set(ch, p); return p
}
/** Somebody has this channel, or a thread of it, on screen. Returns the function that ends it. */
export function watchEdits(ch: ID) {
  watching.set(ch, (watching.get(ch) ?? 0) + 1)
  return () => { const n = watching.get(ch)! - 1; if (n) return void watching.set(ch, n); watching.delete(ch); if (telling.has(ch)) tell(ch, 0); if (get().edits[ch]) setEdits(ch, undefined) }
}
/** Takes what I have seen off my list on the server, a little later: many people see the same edit at the same moment. */
function tell(ch: ID, after = 1500 + Math.random() * 4000) {
  clearTimeout(telling.get(ch)); telling.set(ch, window.setTimeout(async () => { telling.delete(ch)
    try { if (behind.has(ch) || !listed.has(ch)) await askEdits(ch); const l = listed.get(ch)!, to = seenThrough(l.items, seenEdits, l.end); if (to) await sendSeen(ch, to) } catch { /* it is listed again next time */ }
  }, after))
}
async function sendSeen(ch: ID, position: number) { await api.post(`/channels/${ch}/edits/seen`, { position }); listed.delete(ch) }
/** One changed message was in front of me long enough to read. */
export function sawEdit(m: Message) {
  const e = get().edits[m.channelId], x = e?.[m.id]; if (!x || x.seen) return; noteSeen(m.id, m.editedAt ?? x.at)
  const next = { ...e, [m.id]: { ...x, seen: true } }; setEdits(m.channelId, next, unseen(next)); tell(m.channelId)
}
/** I opened the list of changes, or put it away: all of them are seen. Says whether the server knows it now. */
export async function sawAllEdits(ch: ID, drop = false): Promise<boolean> {
  const all = () => { const e = get().edits[ch]; setEdits(ch, drop || !e ? undefined : Object.fromEntries(Object.values(e).map((x) => [x.id, { ...x, seen: true }])), 0) }
  all(); clearTimeout(telling.get(ch)); telling.delete(ch)
  try { if (behind.has(ch) || !listed.has(ch)) { if (drop) await askEdits(ch); else { await asking.get(ch); await loadEdits(ch); all() } } await sendSeen(ch, listed.get(ch)!.end); return true } catch { return false /* it is listed again next time */ }
}
/** Is this message in front of me: in the window I am using, most of it in view and nothing on top of it. */
export function inView(id: ID): boolean {
  if (!document.hasFocus() || document.hidden) return false
  return [...document.querySelectorAll(`[data-mid="${CSS.escape(id)}"] > [data-row]`)].some((el) => {
    const r = el.getBoundingClientRect(), b = el.closest('.tl-box, .ctx-list')?.getBoundingClientRect(); if (!b || !r.height) return false
    const top = Math.max(r.top, b.top), end = Math.min(r.bottom, b.bottom); return end - top >= Math.min(r.height, b.height) * 0.6 && el.contains(document.elementFromPoint(r.left + Math.min(70, r.width / 2), (top + end) / 2))
  })
}
/** How far I have read where this message is: in its thread if I follow it, else in the channel. */
function placeOf(m: Message, s = get()): number {
  const ch = s.channels[m.channelId]?.lastReadSeq ?? 0; if (!m.rootId) return ch
  const i = s.threadInfo[m.rootId]; if (i) return i.following ? i.lastReadSeq : Math.max(i.lastReadSeq, ch)
  const n = s.newReplies[m.rootId]; return n && m.id >= n.first ? 0 : ch // ids are in the order of time
}
function noteEdit(m: Message, before?: Message) {
  const s = get(), c = s.channels[m.channelId], at = m.editedAt; if (!c?.role || !tellsMe(m, before, s.me!.id, placeOf(m, s)) || sawIt(seenEdits, m.id, at!)) return
  behind.add(c.id); const had = s.edits[c.id]?.[m.id], known = had ? !had.seen : c.edited > 0 && counted.has(m.id)
  if (inView(m.id)) { noteSeen(m.id, at!); if (had) sawEdit(m); tell(c.id); return }
  const n = known ? c.edited : Math.min(MOST_EDITS, (c.edited ?? 0) + 1)
  if (!watching.has(c.id)) { counted.add(m.id); if (n !== c.edited) set({ channels: patch(s.channels, c.id, { edited: n }) }); return }
  if (!before) putMessages([m]); setEdits(c.id, { ...s.edits[c.id], [m.id]: { id: m.id, at: at!, seen: false, came: Date.now() } }, n)
}

// ───── drafts: kept locally at once, synced to other devices shortly after
const unsaved = new Map<string, { channelId: ID; rootId: ID | null }>(); let draftTimer = 0, draftQueue: Promise<unknown> = Promise.resolve()
export function setDraft(channelId: ID, rootId: ID | null, body: string) {
  const k = draftKey(channelId, rootId); if ((get().drafts[k]?.body ?? '') === body) return
  set((s) => { const d = { ...s.drafts }; if (body.trim()) d[k] = { channelId, rootId, body, props: {}, updatedAt: new Date().toISOString() }; else delete d[k]; return { drafts: d } })
  unsaved.set(k, { channelId, rootId }); clearTimeout(draftTimer); draftTimer = window.setTimeout(saveDrafts, body ? 900 : 0)
}
/** Sends every draft the server has not confirmed; run again when the connection returns and when the page is closed. */
export function saveDrafts(leaving = false) {
  if (leaving === true && inPractice) return
  for (const [k, { channelId, rootId }] of [...unsaved]) {
    const now = () => get().drafts[k]?.body ?? ''; let body = now()
    if (leaving === true) { void fetch('/api/v1/drafts', { method: 'PUT', keepalive: true, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ channelId, rootId, body, props: {} }) }).catch(() => {}); continue }
    // One at a time, so an old text can never land after a newer one.
    draftQueue = draftQueue.then(() => { if (!unsaved.has(k)) return; body = now(); return api.put('/drafts', { channelId, rootId, body, props: {} }) }).then(() => { if (now() === body) unsaved.delete(k) }, (e: Failure) => { if (e.status >= 400 && e.status < 500 && e.status !== 429) unsaved.delete(k) })
  }
}
on('hello', () => saveDrafts())
if (typeof window !== 'undefined') addEventListener('pagehide', () => saveDrafts(true))
// A message still waiting for the network lives only in this tab, so the browser asks before closing it.
if (typeof window !== 'undefined') addEventListener('beforeunload', (e) => { if (hasUnsent()) e.preventDefault() })

// ───── channels
export const putChannel = (c: MyChannel) => set((s) => ({ channels: { ...s.channels, [c.id]: c } }))
export async function fetchChannel(id: ID) { try { const c = await api.get<MyChannel>('/channels/' + id); need(c.memberIds); if (c.role) putChannel(c); return c } catch (e) { if ((e as Failure).status === 404) forget(id); throw e } }
function forget(id: ID) { set((s) => { const { [id]: _, ...channels } = s.channels; const { [id]: __, ...timelines } = s.timelines; return { channels, timelines } }) }
export async function openDirect(userIds: ID[]) { const c = await api.post<MyChannel>('/direct', { userIds }); need(c.memberIds); putChannel(c); return c }
export async function reloadTeam() { const e = await load(); return e }

// ───── events
const sound = () => {}
on('signed-out', () => { disconnect(); set({ phase: 'signed-out', me: null }) })
on('message.new', (d: { message: Message; user: User; mentions: ID[] }) => {
  if (d.user) addUsers([d.user]); arrive(d.message); const s = get(); const m = d.message; readTo(m.rootId ?? m.channelId, [{ userId: m.userId, seq: m.seq }]) // whoever writes has read what is above
  const c = s.channels[m.channelId]; if (!c) return
  if (m.rootId && s.messages[m.rootId] && +new Date(m.createdAt) > (pageAt.get(m.rootId) ?? 0)) setNew(m.rootId, withReply(s.newReplies[m.rootId], m, s.me!.id, s.threadInfo[m.rootId]?.lastReadSeq ?? 0))
  const typing = { ...s.typing[draftKey(m.channelId, m.rootId)] }; delete typing[m.userId]; set({ typing: { ...s.typing, [draftKey(m.channelId, m.rootId)]: typing } })
  if (m.rootId && !m.props?.broadcast) return
  const mine = m.userId === s.me?.id
  set((s) => ({ channels: patch(s.channels, c.id, { lastSeq: m.seq, lastMessageAt: m.createdAt, hidden: false, ...(mine ? { lastReadSeq: m.seq, unread: 0 } : { unread: m.kind === 'system' ? c.unread : Math.min(100, c.unread + 1) }) }) }))
})
on('message.updated', (d: { message: Message }) => { const m = d.message, old = get().messages[m.id]; if (old) putMessages([{ ...revealed(m, old), saved: old.saved }]); else if (m.rootId && m.props?.mark?.kind === 'answer' && get().messages[m.rootId]) putMessages([m]) /* its question shows it */; noteEdit(m, old) })
on('message.deleted', (d: { id: ID; channelId: ID; rootId: ID | null }) => { const s = get(), m = s.messages[d.id], e = s.edits[d.channelId]
  if (e?.[d.id]) { const rest = without(e, [d.id]); setEdits(d.channelId, rest, unseen(rest)) }
  if (d.rootId && s.answers[d.rootId]?.id === d.id) set({ answers: without(s.answers, [d.rootId]) })
  if (d.rootId && s.newReplies[d.rootId] && !(m && (m.userId === s.me?.id || m.seq <= (s.threadInfo[d.rootId]?.lastReadSeq ?? 0)))) { if (s.threads[d.rootId]?.loaded) queueMicrotask(() => setNew(d.rootId!, countNew(repliesTo(d.rootId!), get().me!.id, get().threadInfo[d.rootId!]?.lastReadSeq ?? 0))); else recount([d.rootId]) }
  if (!m) return; if (m.replyCount) set((s) => ({ messages: patch(s.messages, d.id, { deletedAt: new Date().toISOString(), body: '', files: [], reactions: [], props: {} }) })); else drop(m) })
on('reaction.changed', (d) => set((s) => ({ messages: patch(s.messages, d.messageId, { reactions: d.reactions }) })))
on('message.acked', (d) => set((s) => ({ messages: patch(s.messages, d.messageId, { acks: d.acks }) })))
on('receipts', (d: { channelId: ID; rootId: ID | null; reads: { userId: ID; seq: number }[] }) => readTo(d.rootId ?? d.channelId, d.reads))
/** Messages went to another place. Their copies here are out of date: drop them, and read again what is on screen. */
on('messages.moved', (d: { channelId: ID | null; toChannelId: ID | null; messageIds: ID[]; rootId: ID | null; oldRootIds: ID[] }) => {
  const gone = new Set(d.messageIds), old = get(), chans = [d.channelId, d.toChannelId].filter((x): x is ID => !!x), roots = new Set([...d.oldRootIds, ...(d.rootId ? [d.rootId] : []), ...d.messageIds])
  set((s) => ({
    messages: Object.fromEntries(Object.entries(s.messages).filter(([i]) => !gone.has(i))),
    timelines: Object.fromEntries(Object.entries(s.timelines).filter(([i]) => !chans.includes(i) || i === s.viewing)),
    threads: Object.fromEntries(Object.entries(s.threads).filter(([i]) => !roots.has(i))),
    newReplies: without(s.newReplies, roots), answers: without(s.answers, roots),
  }))
  if (old.viewing && chans.includes(old.viewing)) void rereadTimeline(old.viewing)
  emitMoved(roots)
  for (const c of chans) if (get().channels[c]?.unread || get().channels[c]?.mentionCount) setTimeout(() => fetchChannel(c).catch(() => {}), Math.random() * 2000)
})
const movedSubs = new Set<(roots: Set<ID>) => void>()
/** For an open thread: tells it that some of these conversations changed place. */
export const onMoved = (f: (roots: Set<ID>) => void) => { movedSubs.add(f); return () => { movedSubs.delete(f) } }
const emitMoved = (roots: Set<ID>) => movedSubs.forEach((f) => f(roots))
on('thread.read', (d: { rootId: ID; seq: number }) => { set((s) => ({ threadInfo: patch(s.threadInfo, d.rootId, { lastReadSeq: d.seq }) })); readReplies(d.rootId, d.seq) })
on('thread.updated', (d) => { set((s) => ({ messages: patch(s.messages, d.rootId, { replyCount: d.replyCount, lastReplyAt: d.lastReplyAt, repliers: d.repliers }) })); need(d.repliers) })
on('channel.read', (d: { channelId: ID; seq: number; unread: number; mentionCount: number; edited?: number }) => {
  set((s) => ({ channels: patch(s.channels, d.channelId, { lastReadSeq: d.seq, unread: d.unread, mentionCount: d.mentionCount }) }))
  if (d.edited === undefined) return; const e = get().edits[d.channelId], n = unseen(e) // changes were marked as seen, here or in another window of mine
  if (!e) setEdits(d.channelId, undefined, d.edited); else if (!d.edited) setEdits(d.channelId, n ? onlySeen(e) : e, 0); else if (d.edited < n) void loadEdits(d.channelId)
})
on('mention', (d: { channelId: ID; messageId: ID; reason: string }) => { if (d.reason !== 'thread') set((s) => { const c = s.channels[d.channelId]; return s.viewing === d.channelId && !document.hidden ? {} : { channels: patch(s.channels, d.channelId, { mentionCount: (c?.mentionCount ?? 0) + 1 }) } }) })
let cu = 0; on('catchup.changed', () => { clearTimeout(cu); cu = window.setTimeout(() => refreshCatchUp().catch(() => {}), 400) })
for (const t of ['channel.created', 'channel.updated', 'channel.archived']) on(t, (d: { channel: Channel }) => {
  const old = get().channels[d.channel.id]; if (!old) return; const archived = !!d.channel.archivedAt
  set((s) => ({ channels: patch(s.channels, old.id, { ...d.channel, ...(archived ? { canPost: false } : {}) }) }))
  if (archived !== !!old.archivedAt || d.channel.posting !== old.posting || d.channel.kind !== old.kind) fetchChannel(old.id).catch(() => {}) // what I may do there has changed
})
// Muting a long list changes many memberships at once, so channels are read again a few at a time.
const stale = new Set<ID>(); let reading = 0
function readStale() { while (reading < 4 && stale.size) { const id = stale.values().next().value!; stale.delete(id); reading++; fetchChannel(id).catch(() => {}).finally(() => { reading--; readStale() }) } }
on('membership.changed', (d) => { if (d.channelId) { if (d.joined) { stale.add(d.channelId); readStale() } else { stale.delete(d.channelId); forget(d.channelId) } } else if (d.teamId) void load() })
on('user.updated', (d: { user: User }) => { addUsers([d.user]); if (d.user.id === get().me?.id) set((s) => ({ me: { ...s.me!, ...d.user } })) })
on('presence', (d) => set((s) => ({ users: patch(s.users, d.userId, { presence: d.presence }), me: s.me?.id === d.userId ? { ...s.me!, presence: d.presence } : s.me })))
on('prefs.changed', (d) => { set((s) => ({ me: { ...s.me!, prefs: d.prefs } })); applyPrefs() })
on('draft.changed', (d: { draft: Draft }) => { const k = draftKey(d.draft.channelId, d.draft.rootId); if (unsaved.has(k) || document.activeElement?.closest(`[data-draft="${k}"]`)) return; set((s) => { const n = { ...s.drafts }; if (d.draft.body) n[k] = d.draft; else delete n[k]; return { drafts: n } }) })
on('sections.changed', () => void load()); on('team.updated', (d) => set((s) => ({ teams: patch(s.teams, d.team.id, d.team) })))
on('saved.changed', (d) => set((s) => ({ messages: patch(s.messages, d.messageId, { saved: d.saved }) })))
on('settings.changed', async () => set({ settings: await api.get<PublicSettings>('/public') }))
on('emoji.changed', async () => { const r = await api.get<{ items: { name: string; fileId: ID }[] }>('/emoji'); set({ emoji: Object.fromEntries(r.items.map((e) => [e.name, e.fileId])) }) })
on('call.updated', (d) => set((s) => ({ channels: patch(s.channels, d.call.channelId, { liveCallId: d.call.endedAt ? null : d.call.id }) })))
on('typing', (d) => { if (d.userId === get().me?.id) return; need([d.userId]); const k = draftKey(d.channelId, d.rootId); set((s) => ({ typing: { ...s.typing, [k]: { ...s.typing[k], [d.userId]: Date.now() + 5000 } } })) })
if (typeof window !== 'undefined') setInterval(() => { const { typing } = get(); const now = Date.now(); let ch = false; const n: State['typing'] = {}; for (const [k, v] of Object.entries(typing)) { const l = Object.entries(v).filter(([, t]) => t > now || ((ch = true), false)); if (l.length) n[k] = Object.fromEntries(l) } if (ch) set({ typing: n }) }, 1500)
void sound
