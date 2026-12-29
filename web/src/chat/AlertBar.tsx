// The line under an alert: who has it, and the one or two things to do about that.
import { useEffect, useState } from 'react'
import { api, type List } from '@/api/client'
import type { AlertHistory, AlertState, ChannelMember, ID, Message, User } from '@/api/types'
import { full, stamp } from '@/lib/time'
import { openPanel } from '@/state/panel'
import { addUsers, displayName, need, putMessages, useMe, useStore, useUser } from '@/state/store'
import { Button, Input, Popover, Spinner, ask } from '@/ui'
import { fail, patchMessage } from './actions'
import { useOnCall } from './rota'

/** "4 min", "2 h 5 min", "3 days". */
export function lasted(from: string, to: string): string {
  const min = Math.floor((+new Date(to) - +new Date(from)) / 60000)
  if (min < 1) return 'less than a minute'
  if (min < 60) return `${min} min`
  if (min < 1440) return `${Math.floor(min / 60)} h${min % 60 ? ` ${min % 60} min` : ''}`
  const d = Math.floor(min / 1440), h = Math.floor((min % 1440) / 60)
  return `${d} day${d === 1 ? '' : 's'}${h ? ` ${h} h` : ''}`
}
/** What a resolved alert says about itself. */
export function outcome(a: AlertState, owner: string): string {
  return `Resolved in ${lasted(a.firedAt, a.resolvedAt!)}. ${a.owner ? `${owner} had it.` : a.firstTakenAt ? 'Nobody had it at the end.' : 'Nobody took it.'}`
}

export function AlertBar({ m }: { m: Message }) {
  const a = m.props.alert!, me = useMe()
  const canPost = useStore((s) => !!s.channels[m.channelId]?.canPost) && !me.isGuest
  const owner = useUser(a.owner), name = displayName(owner), mine = a.owner === me.id
  const [busy, setBusy] = useState(false)
  useEffect(() => need([a.owner]), [a.owner])
  const give = async (userId: ID | null) => {
    setBusy(true)
    try { const next = await api.put<AlertState>(`/messages/${m.id}/alert/owner`, { userId, expect: a.owner }); patchMessage(m.id, { props: { ...m.props, alert: next } }) }
    catch (e) { fail(e); await api.get<Message>('/messages/' + m.id).then((x) => putMessages([x])).catch(() => {}) } // show who has it now
    setBusy(false)
  }
  const takeOver = async () => { if (await ask({ title: `Take this alert from ${name}?`, body: 'It becomes yours, and the history records that you took it over.', action: 'Take over' })) await give(me.id) }
  const past = a.firstTakenAt && <History m={m} a={a} /> // beside the words it explains, so it never wraps onto a line of its own
  return <div className="alert-bar" role="group" aria-label="Who has this alert">
    {a.state === 'resolved' ? <span className="muted">{outcome(a, mine ? 'You' : name)} {past}</span>
      : !a.owner ? <>{canPost && <Button small kind="primary" busy={busy} onClick={() => void give(me.id)}>I’ve got this</Button>}<Unclaimed channelId={m.channelId} />{past}</>
      : <><span title={full(a.takenAt!)}><strong>{mine ? 'You' : name}</strong> {mine ? 'have' : 'has'} this, since <span className="num">{stamp(a.takenAt!)}</span> {past}</span>
        {canPost && (mine ? <><HandOver channelId={m.channelId} busy={busy} pick={(id) => void give(id)} /><Button small kind="quiet" disabled={busy} onClick={() => void give(null)}>Let go</Button></>
          : <Button small kind="quiet" busy={busy} onClick={() => void takeOver()}>Take over</Button>)}</>}
  </div>
}

function Unclaimed({ channelId }: { channelId: ID }) {
  const on = useOnCall(channelId)
  return <span className="muted">{on ? <>On call: <button type="button" className="link-btn" onClick={() => openPanel({ kind: 'channel', channelId, tab: 'alerts' })}>{on.name}</button></> : 'Nobody has this yet'}</span>
}

function HandOver({ channelId, busy, pick }: { channelId: ID; busy: boolean; pick: (id: ID) => void }) {
  const [open, setOpen] = useState(false)
  return <Popover open={open} onOpenChange={setOpen} className="alert-pick" trigger={<Button small busy={busy}>Hand over</Button>}>
    {open && <People channelId={channelId} pick={(id) => { setOpen(false); pick(id) }} />}
  </Popover>
}
function People({ channelId, pick }: { channelId: ID; pick: (id: ID) => void }) {
  const me = useMe().id; const [q, setQ] = useState(''); const [list, setList] = useState<User[]>()
  useEffect(() => {
    let live = true
    const t = setTimeout(() => api.get<List<ChannelMember>>(`/channels/${channelId}/members`, { q: q.trim(), limit: 50 }).then((r) => { if (!live) return; const l = r.items.map((x) => x.user).filter((u) => u.id !== me && u.kind === 'person' && !u.isGuest); addUsers(l); setList(l) }).catch(fail), q ? 150 : 0)
    return () => { live = false; clearTimeout(t) }
  }, [channelId, q, me])
  return <>
    <Input autoFocus aria-label="Hand over to" placeholder="Hand over to" value={q} onChange={(e) => setQ(e.target.value)} />
    {!list ? <Spinner size={16} /> : <ul className="alert-people">{list.map((u) => <li key={u.id}><button type="button" className="menu-item" onClick={() => pick(u.id)}>{displayName(u)}</button></li>)}
      {!list.length && <li className="muted small">Nobody else {q ? 'matches' : 'here can take it'}.</li>}</ul>}
  </>
}

const DID = { took: 'took it', handed: 'handed it to', released: 'let it go' }
function History({ m, a }: { m: Message; a: AlertState }) {
  const [open, setOpen] = useState(false)
  return <Popover open={open} onOpenChange={setOpen} className="alert-history" trigger={<button type="button" className="link-btn">History</button>}>{open && <><p>First taken {lasted(a.firedAt, a.firstTakenAt!)} after it fired.</p><Events id={m.id} /></>}</Popover>
}
function Events({ id }: { id: ID }) {
  const [h, setH] = useState<AlertHistory>(); const [error, setError] = useState('')
  const users = useStore((s) => s.users)
  useEffect(() => { api.get<AlertHistory>(`/messages/${id}/alert`).then((r) => { addUsers(r.users); setH(r) }).catch((e) => setError((e as Error).message)) }, [id])
  if (error) return <p className="error small" role="alert">{error}</p>
  if (!h) return <Spinner size={16} />
  return <ul>{h.history.map((e, i) => <li key={i}><span className="num muted" title={full(e.at)}>{stamp(e.at)}</span> {displayName(users[e.actorId])} {DID[e.action]}{e.action === 'handed' && e.userId ? ' ' + displayName(users[e.userId]) : ''}</li>)}</ul>
}
