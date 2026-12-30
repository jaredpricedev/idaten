import { useEffect, useRef, useState } from 'react'
import { useLocation, useSearch } from 'wouter'
import { AlarmClock, BookmarkX } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { Message, Saved } from '@/api/types'
import { Avatar, Button, Empty, IconButton, Menu, Tabs, toast } from '@/ui'
import { Landscape } from '@/ui/Landscape'
import { displayName, faceOf, get, need, putMessages, saveMessage, useStore } from '@/state/store'
import { on } from '@/state/socket'
import { full, stamp } from '@/lib/time'
import { remindTimes, whenText } from '@/chat/actions'
import { When } from '@/chat/When'
import { FollowUpDialog } from '@/chat/FollowUp'
import { fail, Load, useLoad } from '@/shell/hooks'
import { go } from '@/shell/nav'
import { inPractice } from '@/practice/on'
import { ChannelIcon, placeName } from './CatchUp'
import { Page, useListKeys } from './List'
import { plain } from './text'

export function SavedView() {
  const [, navigate] = useLocation()
  const followUps = new URLSearchParams(useSearch()).get('followUps') === 'true'
  return <Page title="Saved">
    <div className="sh-list-tabs"><Tabs label="Saved messages" value={followUps ? 'follow' : 'all'}
      items={[{ id: 'all', label: 'All saved' }, { id: 'follow', label: 'Follow-ups' }]}
      onChange={(tab) => navigate(tab === 'follow' ? '/saved?followUps=true' : '/saved', { replace: true })} /></div>
    <SavedMessages key={followUps ? 'follow' : 'all'} followUps={followUps} />
  </Page>
}

function SavedMessages({ followUps }: { followUps: boolean }) {
  const box = useRef<HTMLDivElement>(null); useListKeys(box)
  const [ask, setAsk] = useState<{ item: Saved; follow: boolean } | null>(null)
  const [busy, setBusy] = useState(false)
  const load = async (cursor?: string, signal?: AbortSignal) => {
    const r = await api.get<List<Saved>>('/saved', { followUps, cursor }, signal)
    if (signal?.aborted) return r
    putMessages(r.items.map((x) => ({ ...x.message, saved: true })))
    need(r.items.map((x) => x.message.userId))
    return r
  }
  const l = useLoad((s) => load(undefined, s), [followUps])
  const more = async () => {
    setBusy(true)
    try {
      const page = await load(l.data?.nextCursor)
      l.setData((d) => d && { ...page, items: [...d.items, ...page.items.filter((x) => !d.items.some((y) => x.message.id === y.message.id))] })
    } catch (e) { fail(e) } finally { setBusy(false) }
  }

  useEffect(() => on('saved.changed', l.reload), [l.reload])
  useEffect(() => on('reminder', l.reload), [l.reload])
  useEffect(() => on('messages.moved', ({ messageIds }: { messageIds: string[] }) => {
    if (l.data?.items.some((x) => messageIds.includes(x.message.id))) l.reload()
  }), [l.data, l.reload])
  useEffect(() => on('message.deleted', ({ id }: { id: string }) => {
    if (l.data?.items.some((x) => x.message.id === id)) l.reload()
  }), [l.data, l.reload])
  useEffect(() => on('message.new', ({ message: m }: { message: Message }) => {
    if (m.userId === get().me?.id) return
    if (l.data?.items.some((x) => x.ifNoReply && x.message.channelId === m.channelId &&
      (m.rootId ? m.rootId === (x.message.rootId ?? x.message.id) : x.channel.kind === 'dm' && !x.message.rootId))) l.reload()
  }), [l.data, l.reload])

  const remind = async (x: Saved, d: Date | null) => {
    try {
      await saveMessage(x.message, true, d?.toISOString() ?? null)
      toast(d ? `Reminder set for ${whenText(d)}.` : 'Reminder removed.')
      l.reload()
    } catch (e) { fail(e) }
  }
  const drop = async (x: Saved) => {
    l.setData((d) => d && { ...d, items: d.items.filter((y) => y.message.id !== x.message.id) })
    try {
      await saveMessage(x.message, false)
      toast('Removed from saved.', { action: { label: 'Undo', run: () => {
        const at = x.remindAt && +new Date(x.remindAt) > Date.now() ? x.remindAt : null
        void saveMessage(x.message, true, at, !!at && x.ifNoReply).then(l.reload).catch(fail)
      } } })
    } catch (e) { l.reload(); fail(e) }
  }

  return <>
    <div ref={box}><Load from={l}>{(d) => d.items.length ? <ul className="sh-list">
      {d.items.map((x) => <SavedRow key={x.message.id} x={x} remind={(w) => void remind(x, w)} choose={(follow) => setAsk({ item: x, follow })} drop={() => void drop(x)} />)}
      {d.nextCursor && <li className="sh-list-more"><Button busy={busy} onClick={() => void more()}>Show more</Button></li>}
    </ul> : followUps ? <Empty illustration={<Landscape scene="harbour" />} title="No pending follow-ups">
      Choose “Remind me if no reply” on a message to follow up only if nobody answers.
    </Empty> : <Empty illustration={<Landscape scene="summit" />} title="Nothing saved">Save a message from its toolbar to keep it here, and set a reminder if it needs an answer later.</Empty>}</Load></div>
    {ask && (ask.follow ? <FollowUpDialog message={ask.item.message} onClose={() => setAsk(null)} />
      : <When title="Remind me" action="Set reminder" onClose={() => setAsk(null)} onPick={(w) => { setAsk(null); void remind(ask.item, w) }} />)}
  </>
}
function SavedRow({ x, remind, choose, drop }: { x: Saved; remind: (d: Date | null) => void; choose: (follow: boolean) => void; drop: () => void }) {
  const m = x.message, u = useStore((s) => s.users[m.userId]); const past = x.remindAt && +new Date(x.remindAt) < Date.now()
  return <li className="sh-list-row" data-list-row={m.id}><Avatar {...faceOf(m, u)} size={32} /><button className="sh-list-main" data-open-row onClick={() => go('/m/' + m.id)}><span className="cu-line"><span className="cu-who truncate"><b>{m.props?.overrideName || displayName(u)}</b> <span className="cu-where in"><ChannelIcon kind={x.channel.kind} size={13} />{placeName(x.channel)}</span></span><time className="cu-at num" title={full(m.createdAt)}>{stamp(m.createdAt)}</time></span><span className="cu-snip">{plain(m)}</span>{x.remindAt && <span className="small muted row"><AlarmClock size={13} aria-hidden />{past ? 'Reminded' : x.ifNoReply ? 'If no reply by' : 'Reminder'} {whenText(new Date(x.remindAt))}</span>}</button>
    <Menu align="end" trigger={<button className="icon-btn sm" aria-label="Set a reminder"><AlarmClock size={16} /></button>} items={[
      { label: 'Remind me if no reply', hidden: !!m.burnSeconds || m.burned, onSelect: () => choose(true) },
      { label: 'Simulate reply', hidden: !inPractice || !x.ifNoReply, onSelect: () => { if (inPractice) void api.post('/practice/reply', { id: m.id }).catch(fail) } },
      { label: 'Remove the reminder', hidden: !x.remindAt, onSelect: () => remind(null) },
      { heading: 'Remind me even if someone replies' },
      ...remindTimes().map(([label, d]) => ({ label, onSelect: () => remind(d) })),
      { label: 'Choose a time', onSelect: () => choose(false) },
    ]} />
    <IconButton small label="Remove from saved" onClick={drop}><BookmarkX size={16} /></IconButton></li>
}
