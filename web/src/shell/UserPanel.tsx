import { lazy, Suspense, useEffect, useState } from 'react'
import { MessageSquare, Phone, Settings, X } from 'lucide-react'
import { api } from '@/api/client'
import type { ID, User } from '@/api/types'
import { Avatar, Button, IconButton } from '@/ui'
import { addUsers, displayName, openDirect, useMe, useStore } from '@/state/store'
import { openDialog, openPanel } from '@/state/panel'
import { dayTime } from '@/lib/time'
import { fail, Load, useLoad } from './hooks'
import { go, goChannel } from './nav'

const Emoji = lazy(() => import('@/lib/emoji').then((m) => ({ default: m.Emoji })))
const PRESENCE = { online: 'Available', away: 'Away', dnd: 'Do not disturb', offline: 'Offline' }
/** Their clock, and how far it is from mine: the thing you want to know before you call. */
function LocalTime({ zone }: { zone: string }) {
  const [now, setNow] = useState(() => new Date()); useEffect(() => { const t = setInterval(() => setNow(new Date()), 15000); return () => clearInterval(t) }, []); const h12 = useStore((s) => !s.me?.prefs.clock24)
  try {
    const at = (timeZone?: string) => { const p = Object.fromEntries(new Intl.DateTimeFormat('en-US', { timeZone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric' }).formatToParts(now).map((x) => [x.type, +x.value])); return Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute) }
    const d = Math.round((at(zone) - at()) / 36e5 * 4) / 4; const abs = Math.abs(d)
    return <>{now.toLocaleTimeString([], { timeZone: zone, hour: 'numeric', minute: '2-digit', hour12: h12, weekday: d ? 'short' : undefined })}<span className="muted">{d ? `, ${abs} ${abs === 1 ? 'hour' : 'hours'} ${d > 0 ? 'ahead of' : 'behind'} you` : ', same as yours'}</span></>
  } catch { return <>{zone}</> }
}
export function UserPanel({ userId }: { userId: ID }) {
  const me = useMe(); const known = useStore((s) => s.users[userId]); const calls = useStore((s) => !!s.settings?.callsEnabled); const l = useLoad(async (s) => { const u = await api.get<User>('/users/' + userId, undefined, s); addUsers([u]); return u }, [userId]); const [busy, setBusy] = useState(''); const u = known ?? l.data; const self = userId === me.id
  const dm = async (call: boolean) => { setBusy(call ? 'call' : 'dm'); try { const c = await openDirect([userId]); goChannel(c.id); if (call) await (await import('@/calls')).startCall(c.id) } catch (e) { fail(e) } finally { setBusy('') } }
  return <><header className="view-head"><h2 className="grow">Profile</h2><IconButton label="Close" onClick={() => openPanel(null)}><X size={18} /></IconButton></header><div className="panel-body scroll">{!u ? <Load from={l}>{() => null}</Load> : <div className="panel-pad">
    <div className="sh-who"><Avatar user={u} size={76} /><div className="grow"><h3>{displayName(u)}</h3>{u.title && <p>{u.title}</p>}<p className="muted mono small">@{u.username}</p></div></div>
    {u.deactivatedAt ? <p className="sh-note">This account was deactivated on {dayTime(u.deactivatedAt)}.</p> : <p className="sh-who-now">{u.kind === 'bot' ? 'Bot' : <><span className={'sh-who-dot presence ' + u.presence} aria-hidden />{PRESENCE[u.presence]}</>}{u.isGuest && ', guest'}</p>}
    {(u.statusText || u.statusEmoji) && <p className="sh-who-status">{u.statusEmoji && <Suspense><Emoji name={u.statusEmoji} size={18} /></Suspense>}<span>{u.statusText}{u.statusUntil && <span className="muted small sh-block">Until {dayTime(u.statusUntil).replace(/^T/, 't')}</span>}</span></p>}
    <div className="panel-acts">{self ? <><Button onClick={() => openDialog({ kind: 'status' })}>Set a status</Button><Button onClick={() => go('/settings/profile')}><Settings size={15} />Edit profile</Button></> : !u.deactivatedAt && <><Button kind="primary" busy={busy === 'dm'} onClick={() => void dm(false)}><MessageSquare size={16} />Message</Button>{calls && u.kind === 'person' && <Button busy={busy === 'call'} onClick={() => void dm(true)}><Phone size={16} />Call</Button>}</>}</div>
    <dl className="sh-facts">{u.kind === 'person' && <div className="sh-fact"><dt>Local time</dt><dd className="num"><LocalTime zone={u.timezone || 'UTC'} /></dd></div>}{u.email && u.kind === 'person' && <div className="sh-fact"><dt>Email</dt><dd><a href={'mailto:' + u.email}>{u.email}</a></dd></div>}</dl>
  </div>}</div></>
}
