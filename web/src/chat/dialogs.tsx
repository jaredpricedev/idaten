// Dialogs of the chat screens, loaded when first opened: moving messages, who has read one, sharing a channel.
import { Hash, Lock, MessageSquareReply, MessagesSquare, Users } from 'lucide-react'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { api } from '@/api/client'
import type { Channel, ID, Message, MessagePage, MyChannel } from '@/api/types'
import { plainText } from '@/lib/markdown'
import { stamp } from '@/lib/time'
import { rank } from '@/shell/fuzzy'
import { Load, useLoad } from '@/shell/hooks'
import { go, useNav } from '@/shell/nav'
import type { AppDialog } from '@/state/panel'
import { addUsers, channelTitle, displayName, faceOf, get, inTeam, loadReceipts, putMessages, useShared, useStore } from '@/state/store'
import { Avatar, Button, Dialog, Input, cx, toast } from '@/ui'
import { canMove } from './actions'
import { Readers } from './Receipts'
import './dialogs.css'

export function ChatDialogs({ dialog, onClose }: { dialog: AppDialog; onClose: () => void }) {
  if (dialog.kind === 'move') return <Move id={dialog.messageId} onClose={onClose} />
  if (dialog.kind === 'readers') return <WhoRead id={dialog.messageId} onClose={onClose} />
  if (dialog.kind === 'share') return <Share id={dialog.channelId} onClose={onClose} />
  return null
}
const line = (m: Message) => plainText(m.body).split('\n').find((x) => x.trim()) || m.files[0]?.name || 'A message without text'
const icon = (c: Pick<Channel, 'kind'>) => (c.kind === 'private' ? <Lock size={16} /> : c.kind === 'public' ? <Hash size={17} /> : <Users size={16} />)

// ───── move or split
type Where = 'new' | 'join' | 'channel'
interface Around { start: Message; list: Message[] /* the conversation it is in, or what follows it in the channel */ }

function Move({ id, onClose }: { id: ID; onClose: () => void }) {
  const l = useLoad<Around>(async () => {
    const start = get().messages[id] ?? (await api.get<Message>('/messages/' + id)), s = get()
    if (start.rootId) { const t = s.threads[start.rootId]; if (t?.loaded) return { start, list: t.ids.map((i) => s.messages[i]) }; const p = await api.get<MessagePage>(`/messages/${start.rootId}/thread`, { limit: 200 }); addUsers(p.users); return { start, list: p.messages.filter((m) => m.rootId) } }
    const p = await api.get<MessagePage>(`/channels/${start.channelId}/messages`, { after: start.seq, limit: 40 }); addUsers(p.users); return { start, list: [start, ...p.messages.filter((m) => !m.rootId)] }
  }, [id])
  const c = useStore((s) => (l.data ? s.channels[l.data.start.channelId] : undefined))
  return l.data && c ? <MoveForm a={{ ...l.data, list: l.data.list.filter((m) => canMove(m, c)) }} from={c} onClose={onClose} /> : <Dialog open onClose={onClose} title="Move messages"><Load from={l} lines={5}>{() => <p>You are not in this channel any more.</p>}</Load></Dialog>
}

function MoveForm({ a, from, onClose }: { a: Around; from: MyChannel; onClose: () => void }) {
  const reply = !!a.start.rootId, [picked, setPicked] = useState<Set<ID>>(new Set([a.start.id])), [where, setWhere] = useState<Where>(reply ? 'new' : 'channel')
  const [to, setTo] = useState<ID | null>(null), [root, setRoot] = useState<ID | null>(null), [together, setTogether] = useState(false), [note, setNote] = useState(true), [busy, setBusy] = useState(false), [err, setErr] = useState('')
  const chosen = a.list.filter((m) => picked.has(m.id)), replies = chosen.reduce((n, m) => n + m.replyCount, 0), after = a.list.filter((m) => m.seq >= a.start.seq)
  const toggle = (i: ID) => setPicked((p) => { const n = new Set(p); if (!n.delete(i)) n.add(i); return n })
  const dest = useStore((s) => (to ? s.channels[to] : undefined)), team = useStore((s) => (dest?.teamId ? s.teams[dest.teamId]?.name : '')), n = chosen.length + replies
  const ready = chosen.length > 0 && (where === 'new' || (where === 'join' ? !!root : !!to))
  const move = async () => {
    if (!ready) return; setBusy(true); setErr('')
    try {
      const r = await api.post<{ moved: number; messageId: ID; channelId: ID }>('/messages/move', { messageIds: chosen.map((m) => m.id), channelId: where === 'channel' ? to : null, rootId: where === 'join' ? root : null, together: where === 'channel' && together, note })
      onClose(); toast(`${r.moved === 1 ? 'The message was' : `${r.moved} messages were`} moved.`, { ms: 7000, action: { label: 'Go there', run: () => go('/m/' + r.messageId) } })
    } catch (e) { setErr((e as Error).message) } finally { setBusy(false) }
  }
  const what = n === 1 ? 'message' : `${n} messages`
  return <Dialog open onClose={onClose} title={reply ? 'Move or split' : 'Move messages'} width={580} onSubmit={() => void move()} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!ready}>Move {chosen.length ? what : 'messages'}</Button></>}>
    <section className="mv-what" aria-label="Messages to move">
      <div className="mv-head"><h3>{reply ? 'From this conversation' : 'From this channel'}</h3>{after.length > 1 && (picked.size < after.length || !after.every((m) => picked.has(m.id)) ? <button type="button" className="link-btn" onClick={() => setPicked(new Set(after.map((m) => m.id)))}>{reply ? 'Choose this and everything after it' : 'Choose all below'}</button> : <button type="button" className="link-btn" onClick={() => setPicked(new Set([a.start.id]))}>Choose only the first</button>)}</div>
      <div className="mv-list scroll">{a.list.map((m) => <Line key={m.id} m={m} on={picked.has(m.id)} toggle={() => toggle(m.id)} start={m.id === a.start.id} />)}</div>
    </section>
    <fieldset className="mv-where"><legend>Where to</legend>
      <div className={cx('mv-seg', !reply && 'two')}>
        {reply && <Choice on={where === 'new'} pick={() => setWhere('new')} icon={<MessagesSquare size={17} />} name={chosen.length > 1 ? 'Their own conversation' : 'Its own conversation'} />}
        <Choice on={where === 'channel'} pick={() => setWhere('channel')} icon={<Hash size={17} />} name="Another channel" />
        <Choice on={where === 'join'} pick={() => setWhere('join')} icon={<MessageSquareReply size={17} />} name={reply ? 'Another conversation' : 'A conversation here'} /></div>
      {where === 'new' && <p className="mv-hint">{chosen.length > 1 ? `The first one starts a new conversation in ${channelTitle(from)}. The others become its replies.` : `It starts a new conversation in ${channelTitle(from)}.`}</p>}
      {where === 'channel' && <Channels from={from} to={to} setTo={setTo} />}
      {where === 'join' && <Conversations from={from} skip={[...picked, a.start.rootId ?? '']} root={root} setRoot={setRoot} />}
    </fieldset>
    <div className="mv-opts"><Tick label={`Leave a note where ${chosen.length > 1 ? 'they were' : 'it was'}`} on={note} set={setNote} />{where === 'channel' && !reply && chosen.length > 1 && <Tick label="Make them one conversation" on={together} set={setTogether} />}</div>
    {where === 'channel' && dest && <p className="mv-effect" role="status">{effect(from, dest, team ?? '')}</p>}
    {err && <div className="gate-error" role="alert">{err}</div>}
  </Dialog>
}
/** Who gains or loses sight of the messages, said before the move. */
function effect(from: MyChannel, to: MyChannel, team: string) {
  const name = channelTitle(to)
  if (to.kind === 'public') return from.kind === 'public' ? `Links to them keep working. Everyone in ${team || 'the team'} can read ${name}.` : `Everyone in ${team || 'the team'} will be able to read them in ${name}.`
  return `Only people in ${name} will be able to read them.`
}
const Tick = ({ label, on, set }: { label: string; on: boolean; set: (v: boolean) => void }) => <label className="mv-tick"><input type="checkbox" checked={on} onChange={(e) => set(e.target.checked)} />{label}</label>

function Line({ m, on, toggle, start }: { m: Message; on: boolean; toggle: () => void; start: boolean }) {
  const u = useStore((s) => s.users[m.userId]); useEffect(() => { if (start) document.getElementById('mv' + m.id)?.scrollIntoView({ block: 'nearest' }) }, [start, m.id])
  return <label id={'mv' + m.id} className={cx('mv-line', on && 'on')}><input type="checkbox" checked={on} onChange={toggle} /><Avatar {...faceOf(m, u)} size={22} /><span className="mv-text"><b className="truncate">{m.props.overrideName || displayName(u)}</b><time className="num">{stamp(m.createdAt)}</time><span className="mv-body truncate">{line(m)}</span></span>{m.replyCount > 0 && <span className="small muted num mv-replies">{m.replyCount === 1 ? '1 reply' : `${m.replyCount} replies`}</span>}</label>
}
function Choice({ on, pick, icon, name }: { on: boolean; pick: () => void; icon: ReactNode; name: string }) {
  return <label className={cx('mv-choice', on && 'on')}><input type="radio" className="sr" name="mv-where" checked={on} onChange={pick} />{icon}<span>{name}</span></label>
}
/** Arrows walk the results from the search field; Enter takes the first one, and then sends the form. */
const pickKeys = (ids: ID[], now: ID | null, set: (id: ID) => void) => (e: React.KeyboardEvent) => {
  const i = ids.indexOf(now ?? ''), d = e.key === 'ArrowDown' ? 1 : e.key === 'ArrowUp' ? -1 : 0
  if (!ids.length || !(d || (e.key === 'Enter' && i < 0))) return
  e.preventDefault(); set(ids[Math.max(0, Math.min(ids.length - 1, i < 0 ? 0 : i + d))])
}
function Channels({ from, to, setTo }: { from: MyChannel; to: ID | null; setTo: (id: ID) => void }) {
  const [q, setQ] = useState(''), teams = useStore((s) => s.teams), many = Object.values(teams).filter((t) => t.role).length > 1
  const list = useMemo(() => { const s = get(), rec = useNav.getState().recent, l = Object.values(s.channels).filter((c) => c.canPost && !c.archivedAt && c.id !== from.id && c.teamId), near = (c: MyChannel) => { const i = rec.indexOf(c.id); return i < 0 ? 0 : 60 - i }; return q.trim() ? rank(q, l, (c) => [c.name, c.slug], near, 6) : l.sort((x, y) => near(y) - near(x)).slice(0, 6) }, [q, from.id])
  return <div className="mv-sub"><Input type="search" autoFocus aria-label="Find a channel" placeholder="Find a channel" value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={pickKeys(list.map((c) => c.id), to, setTo)} />
    <div role="radiogroup" aria-label="Channel">{list.map((c) => <button key={c.id} type="button" role="radio" aria-checked={to === c.id} className={cx('sh-pick', to === c.id && 'on')} onClick={() => setTo(c.id)}><span className="sh-pick-icon">{icon(c)}</span><span className="grow truncate">{c.name}</span>{many && <span className="small muted sh-pick-end">{teams[c.teamId!]?.name}</span>}</button>)}{!list.length && <p className="mv-hint">No channel you can post in matches.</p>}</div></div>
}
function Conversations({ from, skip, root, setRoot }: { from: MyChannel; skip: ID[]; root: ID | null; setRoot: (id: ID) => void }) {
  const l = useLoad(async (s) => { const p = await api.get<MessagePage>(`/channels/${from.id}/messages`, { limit: 100 }, s); addUsers(p.users); return p.messages.filter((m) => !m.rootId && !m.deletedAt && m.kind !== 'system' && !m.burnSeconds).reverse() }, [from.id]), [q, setQ] = useState(''), users = useStore((s) => s.users)
  const find = (all: Message[]) => all.filter((m) => !skip.includes(m.id) && line(m).toLowerCase().includes(q.trim().toLowerCase())).slice(0, 6)
  return <div className="mv-sub"><Input type="search" autoFocus aria-label="Find a conversation" placeholder="Find a conversation by its first message" value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={pickKeys(find(l.data ?? []).map((m) => m.id), root, setRoot)} />
    <Load from={l} lines={3}>{(all) => { const list = find(all); return <div role="radiogroup" aria-label="Conversation">{list.map((m) => <button key={m.id} type="button" role="radio" aria-checked={root === m.id} className={cx('sh-pick', root === m.id && 'on')} onClick={() => setRoot(m.id)}><Avatar {...faceOf(m, users[m.userId])} size={22} /><span className="grow truncate">{line(m)}</span><span className="small muted num sh-pick-end">{stamp(m.createdAt)}</span></button>)}{!list.length && <p className="mv-hint">No recent conversation matches.</p>}</div> }}</Load></div>
}

// ───── who has read a message
function WhoRead({ id, onClose }: { id: ID; onClose: () => void }) {
  const l = useLoad(async () => { const m = get().messages[id] ?? (await api.get<Message>('/messages/' + id)); putMessages([m]); await loadReceipts(m.channelId); return m }, [id])
  return <Dialog open onClose={onClose} title="Who has read this" width={400}><Load from={l} lines={4}>{(m) => <><p className="mv-quote truncate">{line(m)}</p><Readers m={m} /></>}</Load></Dialog>
}

// ───── share a channel with another team
function Share({ id, onClose }: { id: ID; onClose: () => void }) {
  const c = useStore((s) => s.channels[id]), teams = useShared((s) => Object.values(s.teams).filter((t) => t.role && !t.archivedAt && c && !inTeam(c, t.id)).sort((a, b) => a.name.localeCompare(b.name))), home = useStore((s) => (c?.teamId ? s.teams[c.teamId]?.name : '')) ?? 'its own team'
  const [to, setTo] = useState<ID | null>(null), [busy, setBusy] = useState(false), [err, setErr] = useState(''), pick = to ?? (teams.length === 1 ? teams[0].id : null)
  if (!c) return null
  const share = async () => { if (!pick) return; setBusy(true); setErr(''); try { await api.put(`/channels/${id}/teams/${pick}`); toast(`${c.name} is shared with ${get().teams[pick]?.name}.`); onClose() } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  return <Dialog open onClose={onClose} title={`Share ${c.name} with a team`} width={460} onSubmit={() => void share()} footer={<><Button onClick={onClose}>{teams.length ? 'Cancel' : 'Close'}</Button>{teams.length > 0 && <Button type="submit" kind="primary" busy={busy} disabled={!pick}>Share channel</Button>}</>}>
    {!teams.length ? <p>You are not in another team that could get this channel. Ask someone who is in both to share it.</p> : <>
      <div role="radiogroup" aria-label="Team">{teams.map((t) => <button key={t.id} type="button" role="radio" aria-checked={pick === t.id} className={cx('sh-pick', pick === t.id && 'on')} onClick={() => setTo(t.id)}><span className="sh-pick-icon"><Users size={17} /></span><span className="grow truncate">{t.name}</span><span className="small muted num sh-pick-end">{t.memberCount} people</span></button>)}</div>
      <p className="mv-effect">{c.kind === 'public' ? 'Everyone in that team will be able to read it, earlier messages included, and to join it.' : 'People in that team can then be added to it. Nobody gets in by themselves.'} {home} still runs the channel: its admins, its integrations and how long messages are kept.</p></>}
    {err && <div className="gate-error" role="alert">{err}</div>}
  </Dialog>
}
