import { useRef, useState } from 'react'
import { useSearch } from 'wouter'
import { CalendarClock, Pencil, SendHorizontal, Trash2 } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { Draft, Scheduled } from '@/api/types'
import { Button, Dialog, Empty, Field, IconButton, Input, TextArea, toast, Tabs } from '@/ui'
import { Landscape } from '@/ui/Landscape'
import { channelTitle, setDraft, useStore } from '@/state/store'
import { openPanel } from '@/state/panel'
import { full, stamp } from '@/lib/time'
import { localInput, whenText } from '@/chat/actions'
import { fail, Load, useLoad } from '@/shell/hooks'
import { go } from '@/shell/nav'
import { ChannelIcon } from './CatchUp'
import { Page, useListKeys } from './List'
import { strip } from './text'

export function DraftsView() {
  const scheduled = new URLSearchParams(useSearch()).get('tab') === 'scheduled'
  const drafts = useStore((s) => s.drafts); const list = Object.values(drafts).sort((a, b) => (a.updatedAt < b.updatedAt ? 1 : -1)); const box = useRef<HTMLDivElement>(null); useListKeys(box)
  const l = useLoad((s) => api.get<List<Scheduled>>('/scheduled', undefined, s), []); const [picked, setTab] = useState<'drafts' | 'scheduled' | null>(null); const [edit, setEdit] = useState<Scheduled | null>(null); const n = l.data?.items.length ?? 0; const tab = picked ?? (scheduled || (!list.length && n) ? 'scheduled' : 'drafts')
  const drop = (d: Draft) => { setDraft(d.channelId, d.rootId, ''); toast('Draft deleted.', { action: { label: 'Undo', run: () => setDraft(d.channelId, d.rootId, d.body) } }) }
  const without = (id: string) => l.setData((d) => d && { ...d, items: d.items.filter((x) => x.id !== id) })
  const cancel = async (x: Scheduled) => { without(x.id); try { await api.del('/scheduled/' + x.id); toast('Scheduled message deleted.', +new Date(x.sendAt) > Date.now() ? { action: { label: 'Undo', run: () => void api.post('/scheduled', { channelId: x.channelId, rootId: x.rootId, body: x.body, fileIds: x.fileIds, priority: x.priority, sendAt: x.sendAt }).then(l.reload).catch(fail) } } : {}) } catch (e) { l.reload(); fail(e) } }
  const send = async (x: Scheduled) => { without(x.id); try { await api.post(`/scheduled/${x.id}/send`); toast('Sent.', { action: { label: 'Open', run: () => go('/c/' + x.channelId) } }) } catch (e) { l.reload(); fail(e) } }
  return <Page title="Drafts and scheduled"><div className="sh-list-tabs"><Tabs label="Unsent messages" value={tab} onChange={setTab} items={[{ id: 'drafts', label: `Drafts${list.length ? ` (${list.length})` : ''}` }, { id: 'scheduled', label: `Scheduled${n ? ` (${n})` : ''}` }]} /></div>
    <div ref={box}>{tab === 'drafts' ? list.length ? <ul className="sh-list">{list.map((d) => <DraftRow key={d.channelId + d.rootId} d={d} drop={() => drop(d)} />)}</ul> : <Empty illustration={<Landscape scene="harbour" />} title="No drafts">A message you start and do not send is kept here, and on your other devices.</Empty>
      : <Load from={l}>{(d) => d.items.length ? <ul className="sh-list">{[...d.items].sort((a, b) => (a.sendAt < b.sendAt ? -1 : 1)).map((x) => <Later key={x.id} x={x} edit={() => setEdit(x)} send={() => void send(x)} drop={() => void cancel(x)} />)}</ul> : <Empty illustration={<Landscape scene="harbour" />} title="Nothing scheduled">To send a message later, write it and open the menu beside the Send button.</Empty>}</Load>}</div>
    {edit && <Edit x={edit} onClose={() => setEdit(null)} saved={(v) => { setEdit(null); l.setData((d) => d && { ...d, items: d.items.map((y) => (y.id === v.id ? v : y)) }); toast(`Will be sent ${whenText(new Date(v.sendAt))}.`) }} />}</Page>
}
function Where({ id, root }: { id: string; root: string | null }) { const c = useStore((s) => s.channels[id]); return <b className="cu-where in">{c && <ChannelIcon kind={c.kind} size={14} />}{root ? 'Thread in ' : ''}{c ? channelTitle(c) : 'A channel you left'}</b> }
function DraftRow({ d, drop }: { d: Draft; drop: () => void }) {
  const open = () => { go('/c/' + d.channelId); if (d.rootId) openPanel({ kind: 'thread', rootId: d.rootId }) }
  return <li className="sh-list-row" data-list-row={d.channelId}><button className="sh-list-main" data-open-row onClick={open}><span className="cu-line"><span className="cu-who truncate"><Where id={d.channelId} root={d.rootId} /></span><time className="cu-at num" title={full(d.updatedAt)}>{stamp(d.updatedAt)}</time></span><span className="cu-snip">{strip(d.body)}</span></button><IconButton small label="Delete draft" onClick={drop}><Trash2 size={16} /></IconButton></li>
}
function Later({ x, edit, send, drop }: { x: Scheduled; edit: () => void; send: () => void; drop: () => void }) {
  return <li className="sh-list-row" data-list-row={x.id}><button className="sh-list-main" data-open-row onClick={edit}><span className="cu-line"><span className="cu-who truncate"><Where id={x.channelId} root={x.rootId} /></span></span><span className="cu-snip">{strip(x.body) || `${x.fileIds.length} files`}</span><span className={x.error ? 'small sh-list-err' : 'small muted row'}>{x.error ? `Not sent. ${x.error}` : <><CalendarClock size={13} aria-hidden />{whenText(new Date(x.sendAt))}</>}</span></button>
    <IconButton small label="Edit or reschedule" onClick={edit}><Pencil size={16} /></IconButton><IconButton small label="Send now" onClick={send}><SendHorizontal size={16} /></IconButton><IconButton small label="Delete" onClick={drop}><Trash2 size={16} /></IconButton></li>
}
function Edit({ x, onClose, saved }: { x: Scheduled; onClose: () => void; saved: (v: Scheduled) => void }) {
  const [body, setBody] = useState(x.body); const [at, setAt] = useState(localInput(new Date(x.sendAt))); const [busy, setBusy] = useState(false); const [err, setErr] = useState(''); const d = new Date(at), ok = +d > Date.now()
  const save = async () => { if (!ok) return; setBusy(true); setErr(''); try { saved(await api.patch<Scheduled>('/scheduled/' + x.id, { body, sendAt: d.toISOString() })) } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  return <Dialog open onClose={onClose} title="Scheduled message" onSubmit={() => void save()} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!ok || (!body.trim() && !x.fileIds.length)}>Save</Button></>}>
    <Field label="Message">{(a) => <TextArea {...a} rows={6} value={body} onChange={(e) => setBody(e.target.value)} />}</Field>
    <Field label="Send at" error={ok ? undefined : 'Choose a time in the future.'} hint={ok ? `${whenText(d)}, your time` : undefined}>{(a) => <Input {...a} type="datetime-local" value={at} min={localInput(new Date())} onChange={(e) => setAt(e.target.value)} />}</Field>{err && <p className="error small" role="alert">{err}</p>}</Dialog>
}
