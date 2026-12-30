// Counting what changed while I was not looking: new replies on a question, and edits to what I had read.
// Plain functions, so that the store, the socket events and the tests all count the same way.
import type { ChannelEdits, ID, Message, Time } from '@/api/types'

export interface NewReplies { count: number; first: ID }
export const MOST_REPLIES = 100, MOST_EDITS = 20 // where the server stops counting
/** Corrections right after sending are part of writing; the server leaves them out as well. */
const SETTLING = 2 * 60000

type Reply = Pick<Message, 'id' | 'seq' | 'userId' | 'kind' | 'deletedAt'>
/** Mine never count, nor do the notes Idaten leaves, nor what I have read. */
const isNew = (m: Reply, me: ID, read: number) => m.userId !== me && m.kind !== 'system' && !m.deletedAt && m.seq > read
/** What is new among replies that are all known here. */
export function countNew(replies: Reply[], me: ID, read: number): NewReplies | undefined {
  const l = replies.filter((m) => isNew(m, me, read)).sort((a, b) => a.seq - b.seq)
  return l.length ? { count: Math.min(MOST_REPLIES, l.length), first: l[0].id } : undefined
}
/** One more reply has arrived. */
export function withReply(old: NewReplies | undefined, m: Reply, me: ID, read: number): NewReplies | undefined {
  return isNew(m, me, read) ? { count: Math.min(MOST_REPLIES, (old?.count ?? 0) + 1), first: old?.first ?? m.id } : old
}
/** What a page says about the messages in it replaces what was known; it says nothing about the others. An older server
 * leaves the field out. The same object comes back when nothing changed, so nothing is drawn again. */
export function fromPage<T>(old: Record<ID, T>, said: Record<ID, T> | undefined, ids: ID[]): Record<ID, T> {
  if (!said) return old
  const next = { ...old }; let changed = false
  for (const id of ids) {
    if (JSON.stringify(old[id]) === JSON.stringify(said[id])) continue
    changed = true; if (said[id]) next[id] = said[id]; else delete next[id]
  }
  return changed ? next : old
}
export function without<T>(old: Record<ID, T>, ids: Iterable<ID>): Record<ID, T> {
  const l = [...ids].filter((i) => i in old); if (!l.length) return old
  const next = { ...old }; for (const i of l) delete next[i]; return next
}

type Edited = Pick<Message, 'id' | 'userId' | 'seq' | 'createdAt' | 'editedAt' | 'deletedAt'>
/** Is this an edit to tell me about: somebody else changed the text, well after posting it, and I had read it. `before`
 * is the copy known here. Pins, marks and previews also send a new copy, with the time of the last edit unchanged; for a
 * message that is not here, only an edit made just now can be told from those. */
export function tellsMe(m: Edited, before: Pick<Message, 'editedAt'> | undefined, me: ID, read: number, now = Date.now()): boolean {
  if (!m.editedAt || m.deletedAt || m.userId === me || m.seq > read) return false
  if (+new Date(m.editedAt) - +new Date(m.createdAt) <= SETTLING) return false
  return before ? before.editedAt !== m.editedAt : Math.abs(now - +new Date(m.editedAt)) < 60000
}

/** A change on the list of this visit to a channel. The message itself is read from the store, so it is always the newest text. */
export interface Edit { id: ID; at: Time; seen: boolean; came?: number /* when it came by socket; not set: the server listed it */ }
export type Edits = Record<ID, Edit>
export const newestFirst = (e: Edits | undefined): Edit[] => Object.values(e ?? {}).sort((a, b) => +new Date(b.at) - +new Date(a.at))
export const unseen = (e: Edits | undefined) => Object.values(e ?? {}).filter((x) => !x.seen).length
/** What I saw on this visit keeps its label until I leave; the rest was dealt with in another window. */
export function onlySeen(e: Edits | undefined): Edits | undefined { const l = Object.entries(e ?? {}).filter(([, x]) => x.seen); return l.length ? Object.fromEntries(l) : undefined }
/** Which edits I have seen: message id → the time of the edit. */
export type Seen = ReadonlyMap<ID, Time>
export const sawIt = (seen: Seen, id: ID, at: Time) => { const t = seen.get(id); return !!t && +new Date(t) >= +new Date(at) }

type Listed = ChannelEdits['items'][number]
/** The message's own time, which is also what came by socket, so that both name the same change. */
const editOf = (x: Listed) => x.message.editedAt ?? x.at
/** The server's list as this visit shows it: without what I saw on an earlier visit, with what I saw on this one, and with
 * what came by socket after I asked. */
export function mergeEdits(items: Listed[], old: Edits | undefined, seen: Seen, asked: number): Edits {
  const out: Edits = {}
  for (const x of items) { const saw = sawIt(seen, x.message.id, editOf(x)); if (!saw || old?.[x.message.id]) out[x.message.id] = { id: x.message.id, at: editOf(x), seen: saw } }
  for (const x of Object.values(old ?? {})) if (!out[x.id] && (x.seen || (x.came ?? 0) >= asked)) out[x.id] = x
  return out
}
/** How far my list can be cleared. The server takes everything up to one position off it, so this stops before the first
 * change I have not seen. A full list may have more behind it; only opening or dismissing it clears that. */
export function seenThrough(items: Listed[], seen: Seen, end: number): number {
  if (!items.length || items.length >= MOST_EDITS) return 0
  let to = 0
  for (const x of [...items].sort((a, b) => a.position - b.position)) { if (!sawIt(seen, x.message.id, editOf(x))) return to; to = x.position }
  return Math.max(to, end)
}

export const newReplies = (n: number) => `${n >= MOST_REPLIES ? n + '+' : n} new ${n === 1 ? 'reply' : 'replies'}`
export const allReplies = (n: number) => (n === 1 ? '1 reply' : `${n} replies`)
export const changedLine = (n: number) => (n === 1 ? '1 message changed since you read it' : `${n >= MOST_EDITS ? `${MOST_EDITS} or more` : n} messages changed since you read them`)
