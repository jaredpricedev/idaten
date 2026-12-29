// Who can read what is written here: one quiet line above the message box, and the details behind it.
import { Lock, Users } from 'lucide-react'
import { useEffect, useState } from 'react'
import { create } from 'zustand'
import { api, type Failure } from '@/api/client'
import type { Audience, ID, MyChannel } from '@/api/types'
import { openPanel } from '@/state/panel'
import { on } from '@/state/socket'
import { addUsers, displayName, useStore } from '@/state/store'
import { Avatar, Popover, cx } from '@/ui'
import { audienceAdmins, audienceLine, audienceNotes, audienceOpen, audienceRule, lineText } from './audience'

// The last known answer for each channel stays here, and stays on screen while a newer one is fetched.
const useAudiences = create<{ by: Record<ID, Audience>; failed: Record<ID, boolean> }>(() => ({ by: {}, failed: {} }))

const watched = new Map<ID, number>() // channels whose line is on screen
const due = new Map<ID, { at: number; timer: number }>(), flying = new Set<ID>(), stale = new Set<ID>(), asked = new Map<ID, number>()

function later(id: ID, wait: number) {
  const at = Date.now() + wait, old = due.get(id)
  if (old && old.at <= at) return
  clearTimeout(old?.timer)
  due.set(id, { at, timer: window.setTimeout(() => { due.delete(id); void load(id) }, wait) })
}
async function load(id: ID) {
  if (flying.has(id)) { stale.add(id); return }
  flying.add(id); asked.set(id, Date.now())
  try {
    const a = await api.get<Audience>(`/channels/${id}/audience`)
    addUsers(a.users)
    useAudiences.setState((s) => ({ by: { ...s.by, [id]: a }, failed: { ...s.failed, [id]: false } }))
  } catch (e) {
    const status = (e as Failure).status
    if (status === 404 || status === 403) useAudiences.setState((s) => { const { [id]: _, ...by } = s.by; return { by } })
    else { useAudiences.setState((s) => ({ failed: { ...s.failed, [id]: true } })); if (watched.has(id)) later(id, 15000) } // a count that may be old is tried again
  } finally {
    flying.delete(id)
    if (stale.delete(id) && watched.has(id)) later(id, 300)
  }
}
/** Something changed. Bursts become one request, and many people hearing of it do not all ask in the same instant. */
function changed(id: ID, spread = 800) { if (watched.has(id)) later(id, Math.max(200 + Math.random() * spread, 2000 - (Date.now() - (asked.get(id) ?? 0)))) }
/** The same for what every open window hears. Counting a team of thousands takes the server some milliseconds, so a few thousand windows spread out. */
const allChanged = () => { for (const id of watched.keys()) later(id, Math.max(500 + Math.random() * 10000, 10000 - (Date.now() - (asked.get(id) ?? 0)))) }
/** Looked at, or about to matter: ask again if the answer has some age. Not every change reaches every reader. */
const freshen = (id: ID) => { if (watched.has(id) && Date.now() - (asked.get(id) ?? 0) > 20000) later(id, 0) }

on('channel.member_added', (d) => changed(d.channelId))
on('channel.member_removed', (d) => changed(d.channelId))
on('channel.updated', (d) => changed(d.channel.id)) // shared, unshared, made private, or a new access rule
on('membership.changed', (d) => (d.channelId ? changed(d.channelId) : allChanged()))
for (const t of ['team.member_added', 'team.member_removed', 'team.updated']) on(t, allChanged)
// People change their status all day. Only an account that was closed, or became or stopped being a guest, can change a count.
on('user.updated', (d) => { for (const id of watched.keys()) { const a = useAudiences.getState().by[id]; if (a && (d.user.deactivatedAt || d.user.isGuest !== a.guests.includes(d.user.id))) changed(id, 10000) } })
let connected = false
on('hello', () => { if (connected) allChanged(); connected = true })
on('signed-out', () => { useAudiences.setState({ by: {}, failed: {} }); asked.clear(); connected = false })
if (typeof window !== 'undefined') addEventListener('focus', () => { for (const id of watched.keys()) freshen(id) })

/** `loaded` is for a place that shows messages without the channel or thread being open, such as Catch up. */
export function AudienceLine({ channel, rootId = null, firm = false, loaded }: { channel: MyChannel; rootId?: ID | null; firm?: boolean; loaded?: boolean }) {
  const id = channel.id, shown = channel.kind === 'public' || channel.kind === 'private'
  // Not before the messages are there: they matter more.
  const here = useStore((s) => !!(rootId ? s.threads[rootId] : s.timelines[id])?.loaded), ready = loaded ?? here
  const a = useAudiences((s) => s.by[id]), failed = useAudiences((s) => !!s.failed[id])
  const [open, setOpen] = useState(false)
  useEffect(() => {
    if (!shown || !ready) return
    watched.set(id, (watched.get(id) ?? 0) + 1)
    if (loaded === undefined) later(id, 0); else freshen(id) // every time the channel is opened; going through Catch up asks less often
    return () => {
      const n = watched.get(id)! - 1
      if (n) return void watched.set(id, n)
      watched.delete(id); stale.delete(id); clearTimeout(due.get(id)?.timer); due.delete(id)
    }
  }, [id, shown, ready]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (firm) freshen(id) }, [firm, id])
  if (!shown) return null
  const line = a && audienceLine(a), Icon = channel.kind === 'private' ? Lock : Users
  // The row has its height before the answer arrives, so nothing moves when it does.
  return <div className={cx('aud', firm && 'firm')}>
    {a && line ? <Popover side="top" className="aud-pop" open={open} onOpenChange={(o) => { setOpen(o); if (o) freshen(id) }} trigger={
      <button type="button" className="aud-line" aria-label={`${lineText(a)}. Show who.`} title={lineText(a)}><Icon size={13} aria-hidden /><span className="aud-part">{line.lead}</span>{line.name && <span className="aud-name truncate">{line.name}</span>}{line.tail && <span className="aud-part">{line.tail}</span>}</button>}>
      <Details a={a} channel={channel} old={failed} close={() => setOpen(false)} />
    </Popover> : failed && <button type="button" className="aud-line" onClick={() => void load(id)}><Icon size={13} aria-hidden /><span className="aud-part">Could not check who can read this. Try again</span></button>}
  </div>
}

function Details({ a, channel, old, close }: { a: Audience; channel: MyChannel; old: boolean; close: () => void }) {
  const users = useStore((s) => s.users), more = a.guestCount - a.guests.length
  const byId = new Map(a.users.map((u) => [u.id, u])), rule = !!channel.accessPolicy?.all.length
  const notes = audienceNotes(a, rule).join(' '), open = audienceOpen(a, rule)
  return <div className="aud-box" role="group" aria-label="Who can read this">
    <h3>Who can read this</h3>
    <p>{audienceRule(a)}</p>
    {a.teams.length > 0 && <ul className="aud-teams">{a.teams.map((t) => <li key={t.id}><span className="truncate">{t.name}</span><span className="num">{t.people === 1 ? '1 person' : `${t.people.toLocaleString('en')} people`}</span></li>)}</ul>}
    {notes && <p>{notes}</p>}
    {open && <p>{open}</p>}
    <h4>{a.guestCount === 0 ? 'No guests' : a.guestCount === 1 ? '1 guest' : `${a.guestCount.toLocaleString('en')} guests`}</h4>
    {a.guests.length > 0 && <ul className="aud-guests">{a.guests.map((g) => { const u = users[g] ?? byId.get(g); return <li key={g}><Avatar user={u} size={20} /><span className="truncate">{displayName(u)}</span></li> })}</ul>}
    {more > 0 && <p>And {more.toLocaleString('en')} more.</p>}
    <div className="aud-foot">
      <p>Bots and deactivated accounts are not counted.</p>
      {audienceAdmins(a).map((t) => <p key={t}>{t}</p>)}
      {old && <p role="status">This could not be refreshed, so it may be out of date.</p>}
    </div>
    <button type="button" className="aud-link" onClick={() => { close(); openPanel({ kind: 'channel', channelId: channel.id, tab: 'members' }) }}>See the members</button>
  </div>
}
