// A channel's alerts that nobody may be looking at, and who is on call for them.
import { ArrowDown, ArrowUp, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { api, Failure, type List } from '@/api/client'
import type { AlertList, ChannelMember, ID, Message, RotaView, User } from '@/api/types'
import { appPath } from '@/lib/markdown'
import { dayName, dayTime, stamp } from '@/lib/time'
import { go } from '@/shell/nav'
import { addUsers, displayName, useStore } from '@/state/store'
import { Button, Field, IconButton, Input, Select, ask } from '@/ui'
import { ErrorBox, Loading, failed, useLoad, useReloadOn } from './common'

type State = 'open' | 'taken' | 'resolved'
const EMPTY: Record<State, string> = { open: 'No alert is waiting for somebody to take it.', taken: 'Nobody has one right now.', resolved: 'None yet.' }

export function Alerts({ channelId }: { channelId: ID }) {
  const [state, setState] = useState<State>('open'); const users = useStore((s) => s.users)
  const q = useLoad(`al${channelId}:${state}`, async () => { const r = await api.get<AlertList>(`/channels/${channelId}/alerts`, { state }); addUsers(r.users); return r })
  useReloadOn(['message.updated', 'message.deleted'], q.reload, (d: { message?: Message; channelId?: ID }) => (d.message ? d.message.channelId === channelId && !!d.message.props.alert : d.channelId === channelId))
  return <section><h3>Alerts</h3>
    <Loading q={q} lines={2}>{(r) => <>
      <p className="small">{!r.firing ? 'Nothing is firing.' : !r.unowned ? `${r.firing} firing, all taken.` : r.unowned === r.firing ? `${r.firing} firing, not taken yet.` : `${r.firing} firing, ${r.unowned} not taken yet.`}</p>
      <Select aria-label="Which alerts" value={state} onChange={(e) => setState(e.target.value as State)}><option value="open">Not taken yet</option><option value="taken">Taken</option><option value="resolved">Resolved</option></Select>
      {!r.items.length ? <p className="muted small">{EMPTY[state]}</p> : <ul className="wk-plainlist">{r.items.map((a) => <li key={a.messageId}>
        <a className="wk-break" href={'/m/' + a.messageId} onClick={(e) => { if (e.ctrlKey || e.metaKey || !appPath('/m/' + a.messageId)) return; e.preventDefault(); go('/m/' + a.messageId) }}>{a.title || 'Alert'}</a>
        <div className="muted small">{a.state === 'resolved' ? `Resolved ${stamp(a.resolvedAt!)}` : `Firing since ${stamp(a.firedAt)}`}{a.owner ? `, ${displayName(users[a.owner])} ${a.state === 'resolved' ? 'had it' : 'has it'}` : ''}</div>
      </li>)}</ul>}
    </>}</Loading>
  </section>
}

export function OnCall({ channelId }: { channelId: ID }) {
  const canManage = useStore((s) => !!s.channels[channelId]?.canManage); const users = useStore((s) => s.users)
  const q = useLoad('rota' + channelId, async () => { const r = await api.get<RotaView>(`/channels/${channelId}/rota`); addUsers(r.users); return r })
  useReloadOn(['rota.changed', 'channel.member_removed'], q.reload, (d: { channelId: ID }) => d.channelId === channelId)
  const [form, setForm] = useState<'rota' | 'swap' | null>(null)
  const name = (id: ID) => displayName(users[id])
  const done = (r: RotaView) => { addUsers(r.users); q.set(r); setForm(null) }
  const removeSwap = async (id: ID) => { try { done(await api.del<RotaView>(`/channels/${channelId}/rota/swaps/${id}`)) } catch (e) { failed(e) } }
  const removeRota = async () => { if (await ask({ title: 'Remove the rota?', body: 'New alerts in this channel will not be sent to anybody on call.', action: 'Remove rota', danger: true })) { try { done(await api.del<RotaView>(`/channels/${channelId}/rota`)) } catch (e) { failed(e) } } }
  return <section><h3>On call</h3>
    <p className="muted small">The person on call is told about each new alert in this channel.</p>
    <Loading q={q} lines={2}>{(v) => <>
      {v.onCall ? <p><strong>{name(v.onCall.userId)}</strong> is on call until {dayTime(v.onCall.until).replace(/^(Today|Tomorrow)/, (x) => x.toLowerCase())}{v.onCall.swap ? ', as a swap' : ''}.</p>
        : <p className="muted small">{v.rota ? 'Nobody in the rota is a member of this channel now.' : 'No rota yet.'}</p>}
      {v.rota && form !== 'rota' && <>
        <ol className="wk-steps">{v.rota.userIds.map((id, i) => <li key={i}>{name(id)}</li>)}</ol>
        <p className="muted small">{v.rota.turnDays === 1 ? 'One day each' : `${v.rota.turnDays} days each`}, changing at {v.rota.changeAt} ({v.rota.timezone}). The first turn {v.rota.startsOn > today() ? 'starts' : 'started'} {dayName(v.rota.startsOn + 'T12:00').replace(/^(Today|Yesterday|Tomorrow)/, (x) => x.toLowerCase())}.</p>
      </>}
      {!!v.swaps.length && <ul className="wk-plainlist" aria-label="Swaps">{v.swaps.map((w) => <li key={w.id}><div className="row"><span className="grow small"><strong>{name(w.userId)}</strong> from {dayTime(w.startsAt)} to {dayTime(w.endsAt)}</span>
        {canManage && <IconButton small label={'Remove the swap for ' + name(w.userId)} onClick={() => void removeSwap(w.id)}><Trash2 size={14} /></IconButton>}</div></li>)}</ul>}
      {canManage && !form && <div className="row wk-wrap"><Button small onClick={() => setForm('rota')}>{v.rota ? 'Change rota' : 'Set up rota'}</Button>{v.rota && <><Button small onClick={() => setForm('swap')}>Add a swap</Button><Button small kind="quiet" onClick={() => void removeRota()}>Remove rota</Button></>}</div>}
      {form === 'rota' && <RotaForm channelId={channelId} view={v} done={done} cancel={() => setForm(null)} />}
      {form === 'swap' && <SwapForm channelId={channelId} done={done} cancel={() => setForm(null)} />}
    </>}</Loading>
  </section>
}

function useMembers(channelId: ID) {
  return useLoad('rm' + channelId, async () => { const r = await api.get<List<ChannelMember>>(`/channels/${channelId}/members`, { limit: 200 }); const l = r.items.map((x) => x.user).filter((u) => u.kind === 'person' && !u.isGuest); addUsers(l); return l })
}
const Who = ({ list, ...p }: { list: User[] } & React.ComponentProps<typeof Select>) => <Select {...p}><option value="">Choose a person</option>{list.map((u) => <option key={u.id} value={u.id}>{displayName(u)}</option>)}</Select>
function useSave(save: () => Promise<RotaView>, done: (r: RotaView) => void) {
  const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  return { busy, error, submit: async (e: React.FormEvent) => { e.preventDefault(); setBusy(true); setError(undefined); try { done(await save()) } catch (x) { setError(x as Failure); setBusy(false) } } }
}
const localZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone
const today = () => new Date().toLocaleDateString('sv') // yyyy-mm-dd

function RotaForm({ channelId, view, done, cancel }: { channelId: ID; view: RotaView; done: (r: RotaView) => void; cancel: () => void }) {
  const members = useMembers(channelId); const users = useStore((s) => s.users); const r = view.rota
  const [ids, setIds] = useState<ID[]>(r?.userIds ?? []); const [days, setDays] = useState(String(r?.turnDays ?? 7)); const [starts, setStarts] = useState(r?.startsOn ?? today()); const [at, setAt] = useState(r?.changeAt ?? '09:00'); const [zone, setZone] = useState(r?.timezone ?? localZone())
  const f = useSave(() => api.put<RotaView>(`/channels/${channelId}/rota`, { userIds: ids, turnDays: Number(days), startsOn: starts, changeAt: at, timezone: zone.trim() }), done)
  const move = (i: number, d: number) => setIds((l) => { const n = [...l]; [n[i], n[i + d]] = [n[i + d], n[i]]; return n })
  const e = f.error?.fields ?? {}
  return <form className="wk-miniform" aria-label="Rota" onSubmit={f.submit}>
    {f.error && <ErrorBox error={f.error} />}
    <fieldset className="wk-fieldset"><legend>People, in order</legend>
      {ids.map((id, i) => <div key={id} className="row wk-rota-row"><span className="grow truncate">{i + 1}. {displayName(users[id])}</span>
        <IconButton small label={`Move ${displayName(users[id])} up`} disabled={!i} onClick={() => move(i, -1)}><ArrowUp size={14} /></IconButton>
        <IconButton small label={`Move ${displayName(users[id])} down`} disabled={i === ids.length - 1} onClick={() => move(i, 1)}><ArrowDown size={14} /></IconButton>
        <IconButton small label={`Take ${displayName(users[id])} out`} onClick={() => setIds(ids.filter((x) => x !== id))}><X size={14} /></IconButton></div>)}
      <Who aria-label="Add a person to the rota" list={(members.data ?? []).filter((u) => !ids.includes(u.id))} value="" onChange={(x) => x.target.value && setIds([...ids, x.target.value])} />
    </fieldset>
    <Field label="Days each turn lasts" error={e.turnDays}>{(a) => <Input {...a} type="number" min={1} max={28} value={days} onChange={(x) => setDays(x.target.value)} />}</Field>
    <Field label="First turn starts on" error={e.startsOn}>{(a) => <Input {...a} type="date" value={starts} onChange={(x) => setStarts(x.target.value)} />}</Field>
    <Field label="Turns change at" error={e.changeAt}>{(a) => <Input {...a} type="time" value={at} onChange={(x) => setAt(x.target.value)} />}</Field>
    <Field label="Time zone" error={e.timezone}>{(a) => <><Input {...a} list="wk-zones" value={zone} onChange={(x) => setZone(x.target.value)} /><datalist id="wk-zones">{['UTC', ...Intl.supportedValuesOf('timeZone')].map((z) => <option key={z} value={z} />)}</datalist></>}</Field>
    <div className="row"><Button type="submit" small kind="primary" busy={f.busy} disabled={!ids.length}>Save rota</Button><Button small onClick={cancel}>Cancel</Button></div>
  </form>
}
function SwapForm({ channelId, done, cancel }: { channelId: ID; done: (r: RotaView) => void; cancel: () => void }) {
  const members = useMembers(channelId); const [who, setWho] = useState(''); const [from, setFrom] = useState(''); const [to, setTo] = useState('')
  const f = useSave(() => api.post<RotaView>(`/channels/${channelId}/rota/swaps`, { userId: who, startsAt: new Date(from).toISOString(), endsAt: new Date(to).toISOString() }), done)
  const e = f.error?.fields ?? {}
  return <form className="wk-miniform" aria-label="Swap" onSubmit={f.submit}>
    {f.error && <ErrorBox error={f.error} />}
    <Field label="Who covers" error={e.userId}>{(a) => <Who {...a} list={members.data ?? []} value={who} onChange={(x) => setWho(x.target.value)} />}</Field>
    <Field label="From">{(a) => <Input {...a} type="datetime-local" value={from} onChange={(x) => setFrom(x.target.value)} />}</Field>
    <Field label="To" error={e.endsAt} hint="Times are in your own time zone.">{(a) => <Input {...a} type="datetime-local" value={to} onChange={(x) => setTo(x.target.value)} />}</Field>
    <div className="row"><Button type="submit" small kind="primary" busy={f.busy} disabled={!who || !from || !to}>Add swap</Button><Button small onClick={cancel}>Cancel</Button></div>
  </form>
}
