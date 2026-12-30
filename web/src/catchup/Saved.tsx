import { Suspense, lazy, useEffect, useRef, useState } from 'react'
import { AlarmClock, BookmarkX } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { Saved } from '@/api/types'
import { Avatar, Empty, IconButton, Menu, toast } from '@/ui'
import { Landscape } from '@/ui/Landscape'
import { displayName, faceOf, need, putMessages, saveMessage, useStore } from '@/state/store'
import { on } from '@/state/socket'
import { full, stamp } from '@/lib/time'
import { remindTimes, whenText } from '@/chat/actions'
import { fail, Load, useLoad } from '@/shell/hooks'
import { go } from '@/shell/nav'
import { ChannelIcon, placeName } from './CatchUp'
import { Page, useListKeys } from './List'
import { plain } from './text'

const When = lazy(() => import('@/chat/Host').then((m) => ({ default: m.When })))
export function SavedView() {
  const l = useLoad(async (s) => { const r = await api.get<List<Saved>>('/saved', undefined, s); putMessages(r.items.map((x) => ({ ...x.message, saved: true }))); need(r.items.map((x) => x.message.userId)); return r }, []); const box = useRef<HTMLDivElement>(null); useListKeys(box); const [ask, setAsk] = useState<Saved | null>(null)
  useEffect(() => on('saved.changed', l.reload), [l.reload])
  const put = (id: string, p: Partial<Saved> | null) => l.setData((d) => d && { ...d, items: p ? d.items.map((x) => (x.message.id === id ? { ...x, ...p } : x)) : d.items.filter((x) => x.message.id !== id) })
  const remind = async (x: Saved, d: Date | null) => { put(x.message.id, { remindAt: d?.toISOString() ?? null }); try { await saveMessage(x.message, true, d?.toISOString() ?? null); toast(d ? `Reminder set for ${whenText(d)}.` : 'Reminder removed.') } catch (e) { put(x.message.id, { remindAt: x.remindAt }); fail(e) } }
  const drop = async (x: Saved) => { put(x.message.id, null); try { await saveMessage(x.message, false); toast('Removed from saved.', { action: { label: 'Undo', run: () => void saveMessage(x.message, true, x.remindAt && +new Date(x.remindAt) > Date.now() ? x.remindAt : null).then(l.reload).catch(fail) } }) } catch (e) { l.reload(); fail(e) } }
  return <Page title="Saved"><div ref={box}><Load from={l}>{(d) => d.items.length ? <ul className="sh-list">{d.items.map((x) => <SavedRow key={x.message.id} x={x} remind={(w) => void remind(x, w)} choose={() => setAsk(x)} drop={() => void drop(x)} />)}</ul> : <Empty illustration={<Landscape scene="summit" />} title="Nothing saved">Save a message from its toolbar to keep it here, and set a reminder if it needs an answer later.</Empty>}</Load></div>
    {ask && <Suspense><When title="Remind me" action="Set reminder" onClose={() => setAsk(null)} onPick={(w) => { const x = ask; setAsk(null); void remind(x, w) }} /></Suspense>}</Page>
}
function SavedRow({ x, remind, choose, drop }: { x: Saved; remind: (d: Date | null) => void; choose: () => void; drop: () => void }) {
  const m = x.message, u = useStore((s) => s.users[m.userId]); const past = x.remindAt && +new Date(x.remindAt) < Date.now()
  return <li className="sh-list-row" data-list-row={m.id}><Avatar {...faceOf(m, u)} size={32} /><button className="sh-list-main" data-open-row onClick={() => go('/m/' + m.id)}><span className="cu-line"><span className="cu-who truncate"><b>{m.props?.overrideName || displayName(u)}</b> <span className="cu-where in"><ChannelIcon kind={x.channel.kind} size={13} />{placeName(x.channel)}</span></span><time className="cu-at num" title={full(m.createdAt)}>{stamp(m.createdAt)}</time></span><span className="cu-snip">{plain(m)}</span>{x.remindAt && <span className="small muted row"><AlarmClock size={13} aria-hidden />{past ? 'Reminded' : 'Reminder'} {whenText(new Date(x.remindAt))}</span>}</button>
    <Menu align="end" trigger={<button className="icon-btn sm" aria-label="Set a reminder"><AlarmClock size={16} /></button>} items={[...remindTimes().map(([label, d]) => ({ label, onSelect: () => remind(d) })), { label: 'Choose a time', onSelect: choose }, { label: 'Remove the reminder', hidden: !x.remindAt, onSelect: () => remind(null) }]} />
    <IconButton small label="Remove from saved" onClick={drop}><BookmarkX size={16} /></IconButton></li>
}
