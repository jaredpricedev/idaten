import { useEffect, useRef, useState } from 'react'
import { CheckCheck } from 'lucide-react'
import { api } from '@/api/client'
import type { ID, ThreadSummary, User } from '@/api/types'
import { Avatar, Button, cx, Empty, Flag, IconButton, Tabs } from '@/ui'
import { Landscape } from '@/ui/Landscape'
import { addUsers, displayName, faceOf, putMessages, useStore } from '@/state/store'
import { openPanel, usePanel } from '@/state/panel'
import { on } from '@/state/socket'
import { full, stamp } from '@/lib/time'
import { fail, Load, useLoad } from '@/shell/hooks'
import { ChannelIcon, placeName } from './CatchUp'
import { Page, useListKeys } from './List'
import { plain } from './text'

type Result = { items: ThreadSummary[]; users: User[]; nextCursor: string }
export function ThreadsView() {
  const [tab, setTab] = useState<'unread' | 'all'>('unread'); const [busy, setBusy] = useState(false); const box = useRef<HTMLDivElement>(null)
  const fetch = async (cursor?: string, signal?: AbortSignal) => { const r = await api.get<Result>('/threads', { filter: tab, cursor }, signal); addUsers(r.users ?? []); putMessages(r.items.flatMap((t) => [t.root, ...(t.lastReply ? [t.lastReply] : [])])); return r }
  const l = useLoad((s) => fetch(undefined, s), [tab])
  // A thread just read stays in place until the tab is opened again, so the list does not move under the pointer.
  useEffect(() => { let t = 0; const off = [on('thread.read', (d: { rootId: ID }) => l.setData((r) => r && { ...r, items: r.items.map((x) => (x.root.id === d.rootId ? { ...x, unread: 0, mentionCount: 0 } : x)) })), on('thread.updated', () => { clearTimeout(t); t = window.setTimeout(l.reload, 700) })]; return () => { clearTimeout(t); off.forEach((f) => f()) } }, [l.reload, l.setData])
  const read = async (t: ThreadSummary) => { await api.post(`/messages/${t.root.id}/thread/read`, { seq: t.lastReply?.seq ?? t.root.seq }) }
  const all = async () => { setBusy(true); try { await Promise.all((l.data?.items ?? []).filter((t) => t.unread).map(read)) } catch (e) { fail(e) } finally { setBusy(false) } }
  const more = async () => { try { const r = await fetch(l.data!.nextCursor); l.setData((d) => d && { ...r, items: [...d.items, ...r.items.filter((x) => !d.items.some((y) => y.root.id === x.root.id))] }) } catch (e) { fail(e) } }
  useListKeys(box, { e: (row) => { const t = l.data?.items.find((x) => x.root.id === row.dataset.listRow); if (t?.unread) read(t).catch(fail) } })
  return <Page title="Threads" actions={l.data?.items.some((t) => t.unread) && <Button small kind="quiet" busy={busy} onClick={() => void all()}><CheckCheck size={15} aria-hidden />Mark all read</Button>}>
    <div className="sh-list-tabs"><Tabs label="Threads" value={tab} onChange={setTab} items={[{ id: 'unread', label: 'Unread' }, { id: 'all', label: 'All' }]} /></div>
    <div ref={box}><Load from={l}>{(d) => d.items.length ? <ul className="sh-list">{d.items.map((t) => <ThreadRow key={t.root.id} t={t} />)}{d.nextCursor && <li className="sh-list-more"><Button onClick={() => void more()}>Show more</Button></li>}</ul>
      : tab === 'unread' ? <Empty illustration={<Landscape scene="valley" />} title="No unread threads" action={<Button onClick={() => setTab('all')}>Show all threads</Button>}>New replies in threads you follow appear here.</Empty> : <Empty illustration={<Landscape scene="valley" />} title="You follow no threads yet">You follow a thread when you reply in it, are mentioned in it, or choose Follow the thread from a message’s menu.</Empty>}</Load></div>
  </Page>
}
function ThreadRow({ t }: { t: ThreadSummary }) {
  const root = useStore((s) => s.users[t.root.userId]), last = useStore((s) => (t.lastReply ? s.users[t.lastReply.userId] : undefined)); const open = usePanel((s) => s.panel?.kind === 'thread' && s.panel.rootId === t.root.id); const n = Math.max(t.root.replyCount, 0)
  return <li className={cx('sh-list-row', t.unread > 0 && 'unread', open && 'on')} data-list-row={t.root.id}>{t.mentionCount > 0 && <span className="sh-edge"><Flag count={t.mentionCount} label={`${t.mentionCount} mentions`} /></span>}
    <Avatar {...faceOf(t.root, root)} size={32} /><button className="sh-list-main" data-open-row onClick={() => openPanel({ kind: 'thread', rootId: t.root.id })}>
      <span className="cu-line"><span className="cu-who truncate"><b>{t.root.props?.overrideName || displayName(root)}</b> <span className="cu-where in"><ChannelIcon kind={t.channel.kind} size={13} />{placeName(t.channel)}</span></span><time className="cu-at num" title={full(t.root.lastReplyAt ?? t.root.createdAt)}>{stamp(t.root.lastReplyAt ?? t.root.createdAt)}</time></span>
      <span className="cu-snip one">{plain(t.root)}</span>{t.lastReply && <span className="cu-snip one reply"><b>{t.lastReply.props?.overrideName || displayName(last)}</b> {plain(t.lastReply)}</span>}
      <span className="small muted num">{t.unread ? <b className="sh-list-new">{t.unread > 99 ? '99+' : t.unread} new</b> : null}{t.unread ? ' of ' : ''}{n} {n === 1 ? 'reply' : 'replies'}</span></button>
    {t.unread > 0 && <IconButton small label="Mark read" shortcut="E" onClick={() => api.post(`/messages/${t.root.id}/thread/read`, { seq: t.lastReply?.seq ?? t.root.seq }).catch(fail)}><CheckCheck size={16} /></IconButton>}</li>
}
