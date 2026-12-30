// Read receipts, where a channel has turned them on: a line under my last message, and the list behind it.
import { useEffect, useMemo } from 'react'
import type { ID, Message, MyChannel } from '@/api/types'
import { on } from '@/state/socket'
import { displayName, get, loadReceipts, useStore } from '@/state/store'
import { Avatar, Popover } from '@/ui'

/** Loads who has read how far when a channel or thread opens, and again after a lost connection. */
export function useReceipts(c?: MyChannel, root?: ID) {
  const id = c?.id, live = !!c && c.receiptsSince != null && !!c.role
  useEffect(() => { if (!id || !live) return; const load = () => { loadReceipts(id, root).catch(() => {}) }; load(); return on('hello', load) }, [id, live, root])
}
/** The newest of my own messages: the one place that shows receipts, so the channel stays quiet. */
export function useLastMine(c: MyChannel | undefined, ids: ID[]): ID | null {
  const since = c?.receiptsSince ?? null
  return useMemo(() => { if (since === null) return null; const { messages, me } = get(); for (let i = ids.length; i--;) { const m = messages[ids[i]]; if (m?.userId === me!.id && m.kind === 'user' && !m.deletedAt) return m.pending || m.seq > since ? m.id : null } return null }, [ids, since])
}
const split = (reads: Record<ID, number> | undefined, m: Message) => { const all = Object.entries(reads ?? {}).filter(([u]) => u !== m.userId); return { read: all.filter(([, q]) => q >= m.seq).map(([u]) => u), not: all.filter(([, q]) => q < m.seq).map(([u]) => u) } }

export function ReadBy({ m, thread }: { m: Message; thread: boolean }) {
  const reads = useStore((s) => s.receipts[thread && m.rootId ? m.rootId : m.channelId]), dm = useStore((s) => s.channels[m.channelId]?.kind === 'dm')
  const { read, not } = split(reads, m), all = read.length + not.length; if (!all) return null
  if (dm) return <p className="readby">{read.length ? 'Read' : 'Not read yet'}</p>
  return <Popover className="roster" trigger={<button type="button" className="readby num">{!read.length ? 'Not read yet' : !not.length ? 'Read by everyone' : `Read by ${read.length} of ${all}`}</button>}><Readers m={m} thread={thread} /></Popover>
}
export function Readers({ m, thread }: { m: Message; thread?: boolean }) {
  const users = useStore((s) => s.users), reads = useStore((s) => s.receipts[thread && m.rootId ? m.rootId : m.channelId]); const { read, not } = split(reads, m)
  const names = (l: ID[]) => [...l].sort((a, b) => displayName(users[a]).localeCompare(displayName(users[b])))
  const List = ({ title, ids, none }: { title: string; ids: ID[]; none: string }) => <section><h3 className="menu-label num">{title}{ids.length ? `, ${ids.length}` : ''}</h3>{names(ids).map((i) => <div key={i} className="roster-row"><Avatar user={users[i]} size={22} /><span className="grow truncate">{displayName(users[i])}</span></div>)}{!ids.length && <p className="muted small">{none}</p>}</section>
  return <div className="roster-in"><List title="Read" ids={read} none="Nobody yet." /><List title="Not read yet" ids={not} none="Everyone has read it." /></div>
}
