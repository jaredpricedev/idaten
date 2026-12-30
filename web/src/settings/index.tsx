import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { PROFILES } from '@/shell/shortcuts'
import { Macros } from './Macros'
import { Workflow, Info, Bell, CircleUser, Copy, KeyRound, Keyboard, LogOut, MonitorSmartphone, Palette, SquareCheck, Upload } from 'lucide-react'
import { api, upload, type List } from '@/api/client'
import type { AccessToken, FileInfo, ID, JiraStatus, Me, Prefs } from '@/api/types'
import { ask, Avatar, Button, Dialog, Empty, Field, Input, Pill, Select, Switch, toast } from '@/ui'
import { addUsers, inTeam, savePrefs, set, useMe, useStore } from '@/state/store'
import { openDialog } from '@/state/panel'
import { ago, full, stamp } from '@/lib/time'
import { fail, Load, useLoad } from '@/shell/hooks'
import { go } from '@/shell/nav'
import { chime, isQuiet } from '@/shell/notify'
import { copy, signOut } from '@/shell/actions'
import { KeyList } from '@/shell/Dialogs'
import { disablePush, enablePush, usePush } from './push'
import { openMute } from '@/shell/Mute'
import { currentTeam } from '@/shell/nav'
import { isDirect } from '@/shell/sections'
import './settings.css'

const TABS = [['profile', 'Profile', CircleUser], ['appearance', 'Appearance', Palette], ['notifications', 'Notifications', Bell], ['sessions', 'Signed-in devices', MonitorSmartphone], ['tokens', 'Access tokens', KeyRound], ['jira', 'Jira account', SquareCheck], ['macros', 'Command macros', Workflow], ['keyboard', 'Keyboard', Keyboard], ['about', 'About', Info]] as const
export function SettingsView({ tab = 'profile' }: { tab?: string }) {
  const jira = useStore((s) => !!s.settings?.jiraEnabled), guest = useStore((s) => !!s.me?.isGuest); const list = TABS.filter(([k]) => (k !== 'jira' || jira) && (k !== 'tokens' || !guest)); const cur = list.find(([k]) => k === tab); const nav = useRef<HTMLElement>(null)
  useEffect(() => { nav.current?.querySelector('[aria-current]')?.scrollIntoView({ inline: 'center', block: 'nearest' }) }, [tab])
  return <><header className="view-head"><h1 className="grow">Settings</h1><Button small kind="quiet" onClick={() => void signOut()}><LogOut size={15} aria-hidden />Sign out</Button></header>
    <div className="set"><nav ref={nav} className="set-nav" aria-label="Settings">{list.map(([k, n, I]) => <a key={k} href={'/settings/' + k} aria-current={k === cur?.[0] ? 'page' : undefined} onClick={(e) => { if (e.metaKey || e.ctrlKey) return; e.preventDefault(); go('/settings/' + k) }}><I size={17} aria-hidden />{n}</a>)}</nav>
      <div className="set-body scroll" key={cur?.[0]}>{!cur ? <Empty title="There is no such setting">Pick one from the list.</Empty> : <div className="set-page"><h2>{cur[1]}</h2>{cur[0] === 'profile' && <Profile />}{cur[0] === 'appearance' && <Appearance />}{cur[0] === 'notifications' && <Notifications />}{cur[0] === 'sessions' && <Sessions />}{cur[0] === 'tokens' && <Tokens />}{cur[0] === 'jira' && <Jira />}{cur[0] === 'about' && <About />}{cur[0] === 'macros' && <Macros />}{cur[0] === 'keyboard' && <KeyList />}</div>}</div></div></>
}
const save = (p: Prefs) => void savePrefs(p).catch(fail)
function Row({ name, note, children }: { name: string; note?: ReactNode; children: ReactNode }) { return <div className="set-row"><span className="grow"><b>{name}</b>{note && <span className="small muted sh-block">{note}</span>}</span>{children}</div> }
function Choice<K extends string>({ name, value, items, onChange }: { name: string; value: K; items: [K, string][]; onChange: (k: K) => void }) { return <fieldset className="sh-seg"><legend className="sr">{name}</legend>{items.map(([k, n]) => <label key={k}><input type="radio" name={name} checked={value === k} onChange={() => onChange(k)} /><span>{n}</span></label>)}</fieldset> }

function About() {
  const s = useStore((x) => x.settings), site = s?.siteName ?? 'Idaten'
  return <div className="sh-form"><Row name={site === 'Idaten' ? 'Idaten' : `${site}, running Idaten`} note={`Version ${s?.version ?? 'unknown'}`}>{null}</Row>
    <Row name="Software it is built on" note="The open source parts inside, with their licenses."><a href="/third-party-notices.txt" target="_blank" rel="noreferrer">Read the list</a></Row></div>
}

function Profile() {
  const me = useMe(); const local = me.authSource === 'local'; const [name, setName] = useState(me.displayName); const [title, setTitle] = useState(me.title); const [zone, setZone] = useState(me.timezone || 'UTC'); const [busy, setBusy] = useState(false); const [up, setUp] = useState(false); const pick = useRef<HTMLInputElement>(null)
  const here = Intl.DateTimeFormat().resolvedOptions().timeZone; const zones = useMemo(() => { const l = Intl.supportedValuesOf('timeZone'); return l.includes(zone) ? l : [zone, ...l] }, [zone]); const dirty = title !== me.title || zone !== me.timezone || (local && name !== me.displayName)
  const store = (m: Partial<Me>) => { set((s) => ({ me: { ...s.me!, ...m } })); addUsers([{ ...useStore.getState().me! }]) }
  const submit = async () => { setBusy(true); try { store(await api.patch<Me>('/me', { title: title.trim(), timezone: zone, prefs: { timezoneChosen: true }, ...(local ? { displayName: name.trim() } : {}) })); toast('Profile saved.') } catch (e) { fail(e) } finally { setBusy(false) } }
  const photo = async (f?: File) => { if (!f) return; setUp(true); try { const d = new FormData(); d.append('file', f); const r = await upload<FileInfo>('/me/avatar', d); store({ avatarFileId: r.id }); toast('Picture updated.') } catch (e) { fail(e) } finally { setUp(false); if (pick.current) pick.current.value = '' } }
  return <form className="sh-form" onSubmit={(e) => { e.preventDefault(); void submit() }}>
    <div className="sh-who"><Avatar user={me} size={76} /><div><input ref={pick} type="file" accept="image/png,image/jpeg,image/gif,image/webp" hidden onChange={(e) => void photo(e.target.files?.[0])} /><Button busy={up} onClick={() => pick.current?.click()}><Upload size={15} />Change picture</Button><p className="small muted">PNG, JPEG, GIF or WebP, up to 10 MB.</p></div></div>
    <Field label="Name" hint={local ? undefined : 'Your name comes from your sign-in account. Change it there.'}>{(a) => <Input {...a} value={name} disabled={!local} maxLength={128} onChange={(e) => setName(e.target.value)} />}</Field>
    <Field label="Username">{(a) => <Input {...a} className="mono" value={me.username} disabled />}</Field><Field label="Email">{(a) => <Input {...a} value={me.email} disabled />}</Field>
    <Field label="Title" hint="Shown on your profile, such as Platform engineer.">{(a) => <Input {...a} value={title} maxLength={128} onChange={(e) => setTitle(e.target.value)} />}</Field>
    <Field label="Time zone" hint={zone !== here && zones.includes(here) ? <>This device is in {here}. <button type="button" className="sh-linkish" onClick={() => setZone(here)}>Use it</button></> : 'Used for quiet hours, reminders and email, and shown on your profile.'}>{(a) => <Select {...a} value={zone} onChange={(e) => setZone(e.target.value)}>{zones.map((z) => <option key={z} value={z}>{z.replace(/_/g, ' ')}</option>)}</Select>}</Field>
    <div className="row"><Button type="submit" kind="primary" busy={busy} disabled={!dirty || (local && !name.trim())}>Save</Button><Button kind="quiet" onClick={() => openDialog({ kind: 'status' })}>Set a status</Button></div></form>
}

function Appearance() {
  const p = useMe().prefs
  return <div className="sh-form"><Row name="Theme"><Choice name="Theme" value={p.theme ?? 'system'} items={[['system', 'Same as device'], ['light', 'Light'], ['dark', 'Dark']]} onChange={(theme) => save({ theme })} /></Row>
    <Row name="Density" note="Compact fits more channels and messages on the screen."><Choice name="Density" value={p.density ?? 'comfortable'} items={[['comfortable', 'Comfortable'], ['compact', 'Compact']]} onChange={(density) => save({ density })} /></Row>
    <Row name="Ultra mode" note="Bring landscapes, reactions and transitions to life. Explore the map of a thread from its header."><Switch label="Ultra mode" checked={!!p.ultra} onChange={(ultra) => save({ ultra })} /></Row>
    {p.ultra && <>
      <Row name="Pause animations" note="Reduced motion on your device and Incident mode also pause Ultra motion."><Switch label="Pause animations" checked={!!p.ultraPaused} onChange={(ultraPaused) => save({ ultraPaused })} /></Row>
      <Row name="Confirmation sounds" note="A short tone when you finish a Catch up item. Silent during quiet hours, Deep Work and Incident mode."><Switch label="Confirmation sounds" checked={!!p.ultraSounds} onChange={(ultraSounds) => save({ ultraSounds })} /></Row>
    </>}
    <Row name="Landscape illustrations" note="Show scenery for teams, channels and empty lists."><Switch label="Landscape illustrations" checked={p.landscapes !== false} onChange={(landscapes) => save({ landscapes })} /></Row>
    <Row name="Clock"><Choice name="Clock" value={p.clock24 ? '24' : '12'} items={[['12', '2:30 PM'], ['24', '14:30']]} onChange={(v) => save({ clock24: v === '24' })} /></Row><h3>Messages</h3>
    <Row name="Undo send" note="Hold ordinary messages before sending. Urgent posts, scheduled posts and slash commands skip this delay."><Select aria-label="Undo send" value={p.undoSendSeconds ?? 0} onChange={(e) => save({ undoSendSeconds: Number(e.target.value) })}>{[0, 5, 10, 15, 30].map((v) => <option key={v} value={v}>{v ? v + ' seconds' : 'Off'}</option>)}</Select></Row>
    <Row name="Enter sends the message" note="When off, Enter starts a new line and Ctrl+Enter sends."><Switch label="Enter sends the message" checked={p.enterSends !== false} onChange={(enterSends) => save({ enterSends })} /></Row>
    <Row name="Follow threads I reply in"><Switch label="Follow threads I reply in" checked={p.threadFollowOnReply !== false} onChange={(threadFollowOnReply) => save({ threadFollowOnReply })} /></Row>
    <Row name="Show who joins and leaves"><Switch label="Show who joins and leaves" checked={p.showJoinMessages !== false} onChange={(showJoinMessages) => save({ showJoinMessages })} /></Row></div>
}

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
type Level = 'all' | 'mentions' | 'none'; const LEVELS: [Level, string][] = [['all', 'Every message'], ['mentions', 'Mentions only'], ['none', 'Nothing']]
function Notifications() {
  const p = useMe().prefs; const q = p.quietHours ?? { enabled: false, from: '20:00', to: '07:00', days: [0, 1, 2, 3, 4, 5, 6] }; const [words, setWords] = useState((p.keywords ?? []).join(', ')); const [perm, setPerm] = useState(() => ('Notification' in window ? Notification.permission : 'denied')); const list = words.split(',').map((w) => w.trim()).filter(Boolean)
  const quiet = (x: Partial<typeof q>) => save({ quietHours: { ...q, ...x } })
  return <div className="sh-form">
    {perm !== 'granted' && (p.notifyDesktop ?? 'mentions') !== 'none' && <div className="sh-note"><p>{perm === 'denied' ? 'This browser is blocking notifications for Idaten. Allow them in the site settings beside the address.' : 'This browser has not been allowed to show notifications yet.'}</p>{perm === 'default' && <Button small kind="primary" onClick={() => void Notification.requestPermission().then(setPerm)}>Allow notifications</Button>}</div>}
    <Row name="Focus profile" note={PROFILES.find(([v]) => v === (p.focusProfile ?? 'available'))?.[2]}><Select aria-label="Focus profile" value={p.focusProfile ?? 'available'} onChange={(e) => save({ focusProfile: e.target.value as Prefs['focusProfile'] })}>{PROFILES.map(([k, n]) => <option key={k} value={k}>{n}</option>)}</Select></Row>
    <p className="muted small">Focus profiles affect open tabs. Your notification permissions, muted channels, quiet hours, push and email settings stay in place.</p>
    <Row name="On this device" note="While Idaten is open in a tab."><Select aria-label="On this device" value={p.notifyDesktop ?? 'mentions'} onChange={(e) => save({ notifyDesktop: e.target.value as Level })}>{LEVELS.map(([k, n]) => <option key={k} value={k}>{n}</option>)}</Select></Row>
    <Row name="Push" note="When you are not using Idaten. Turn it on for each browser or phone below."><Select aria-label="Push" value={p.notifyPush ?? 'mentions'} onChange={(e) => save({ notifyPush: e.target.value as Level })}>{LEVELS.map(([k, n]) => <option key={k} value={k}>{n}</option>)}</Select></Row>
    <Device />
    <Row name="Email" note="For mentions and direct messages you have not read."><Select aria-label="Email" value={p.notifyEmail ?? 'never'} onChange={(e) => save({ notifyEmail: e.target.value as NonNullable<Prefs['notifyEmail']> })}><option value="immediate">Straight away</option><option value="hourly">Once an hour</option><option value="never">Never</option></Select></Row>
    <Row name="Sound" note={<button type="button" className="sh-linkish" onClick={chime}>Play it</button>}><Switch label="Sound" checked={!!p.sound} onChange={(sound) => { if (sound) chime(); save({ sound }) }} /></Row>
    <Field label="Keywords" hint="Separate them with commas. A message with one of these words counts as a mention. Names of systems you own work well.">{(a) => <Input {...a} value={words} onChange={(e) => setWords(e.target.value)} onBlur={() => { if (list.join() !== (p.keywords ?? []).join()) save({ keywords: [...new Set(list)] }) }} onKeyDown={(e) => { if (e.key === 'Enter') e.currentTarget.blur() }} />}</Field>
    <Muted />
    <h3>Quiet hours</h3><Row name="Hold notifications at these times" note="They arrive when quiet hours end. A persistent urgent message to you still comes through."><Switch label="Quiet hours" checked={q.enabled} onChange={(enabled) => quiet({ enabled })} /></Row>
    {q.enabled && <div className="sh-quiet"><div className="row"><Field label="From">{(a) => <Input {...a} type="time" value={q.from} onChange={(e) => e.target.value && quiet({ from: e.target.value })} />}</Field><Field label="To">{(a) => <Input {...a} type="time" value={q.to} onChange={(e) => e.target.value && quiet({ to: e.target.value })} />}</Field></div>
      <fieldset className="sh-days"><legend>Starting on</legend>{DAYS.map((d, i) => <label key={d}><input type="checkbox" checked={q.days.includes(i)} onChange={(e) => { const days = e.target.checked ? [...q.days, i].sort() : q.days.filter((x) => x !== i); if (days.length) quiet({ days }); else toast('Pick at least one day, or turn quiet hours off.') }} /><span>{d.slice(0, 3)}</span></label>)}</fieldset>
      <p className="small muted">{q.from === q.to ? 'Choose two different times.' : isQuiet(q) ? 'Quiet hours are on right now.' : q.from > q.to ? 'These hours run past midnight, into the next morning.' : ''}</p></div>}
    <Log /></div>
}
function Device() {
  const [st, check] = usePush(); const [busy, setBusy] = useState(''); const run = async (k: string, f: () => Promise<unknown>, said?: string) => { setBusy(k); try { await f(); if (said) toast(said) } catch (e) { fail(e) } finally { setBusy(''); check() } }
  const say: Record<typeof st, string> = { checking: '', unsupported: 'This browser cannot receive push. On an iPhone, add Idaten to the Home Screen first.', 'no-server': 'Push is not set up on this server.', blocked: 'This browser is blocking notifications. Allow them in the site settings beside the address.', off: 'Off in this browser.', on: 'On in this browser.' }
  return <div className="sh-device"><span className="grow small">{say[st]}</span>{st === 'on' && <><Button small busy={busy === 'test'} onClick={() => void run('test', () => api.post('/push/test'), 'Test sent. It should appear in a few seconds.')}>Send a test</Button><Button small kind="quiet" busy={busy === 'off'} onClick={() => void run('off', disablePush)}>Turn off</Button></>}{st === 'off' && <Button small busy={busy === 'on'} onClick={() => void run('on', enablePush, 'Push is on in this browser.')}>Turn on push here</Button>}</div>
}
function Muted() {
  const team = currentTeam(); const name = useStore((s) => s.teams[team ?? '']?.name); const n = useStore((s) => Object.values(s.channels).filter((c) => c.muted && !isDirect(c) && inTeam(c, team) && !c.archivedAt).length)
  if (!name) return null
  return <Row name="Muted channels" note={n ? `${n} ${n === 1 ? 'channel' : 'channels'} in ${name} ${n === 1 ? 'is' : 'are'} muted.` : `No channel in ${name} is muted.`}><Button onClick={openMute}>Choose channels</Button></Row>
}
const KIND: Record<string, string> = { push: 'Push', email: 'Email', persistent: 'Urgent repeat', test: 'Test' }
function Log() {
  const [open, setOpen] = useState(false); return <section className="sh-log"><h3>Why was I, or wasn’t I, notified?</h3>{open ? <LogList /> : <><p className="small muted">Every push and email Idaten considered for you in the last 30 days, and what happened to it.</p><Button onClick={() => setOpen(true)}>Show the record</Button></>}</section>
}
function LogList() {
  const l = useLoad((s) => api.get<List<{ at: string; kind: string; messageId: ID | null; outcome: string }>>('/notifications/log', undefined, s), [])
  return <Load from={l} lines={4}>{(d) => d.items.length ? <><div className="sh-log-scroll"><table className="table"><thead><tr><th>When</th><th>Way</th><th>What happened</th><th><span className="sr">Message</span></th></tr></thead><tbody>{d.items.map((x, i) => <tr key={i}><td className="num sh-nowrap" title={full(x.at)}>{stamp(x.at)}</td><td className="sh-nowrap">{KIND[x.kind] ?? x.kind}</td><td>{x.outcome}</td><td>{x.messageId && <button className="sh-linkish" onClick={() => go('/m/' + x.messageId)}>Open</button>}</td></tr>)}</tbody></table></div><Button small onClick={l.reload}>Refresh</Button></> : <p className="muted">Nothing yet. When someone mentions you while you are away, it is recorded here.</p>}</Load>
}

interface Session { id: ID; userAgent: string; ip: string; createdAt: string; lastSeenAt: string; current: boolean }
const agent = (u: string) => { const b = /Edg\//.test(u) ? 'Edge' : /Firefox\//.test(u) ? 'Firefox' : /Chrome\//.test(u) ? 'Chrome' : /Safari\//.test(u) ? 'Safari' : 'Unknown browser', o = /Android/.test(u) ? 'Android' : /iPhone|iPad/.test(u) ? 'iOS' : /Windows/.test(u) ? 'Windows' : /Mac OS/.test(u) ? 'macOS' : /Linux/.test(u) ? 'Linux' : ''; return o ? `${b} on ${o}` : b }
function Sessions() {
  const l = useLoad((s) => api.get<List<Session>>('/me/sessions', undefined, s), []); const [busy, setBusy] = useState('')
  const end = async (ids: ID[]) => { setBusy(ids[0]); try { await Promise.all(ids.map((i) => api.del('/me/sessions/' + i))); l.setData((d) => d && { ...d, items: d.items.filter((x) => !ids.includes(x.id)) }) } catch (e) { fail(e); l.reload() } finally { setBusy('') } }
  return <Load from={l}>{(d) => { const other = d.items.filter((x) => !x.current); return <><p className="muted">If you do not recognise a device, sign it out and tell your security team.</p><ul className="sh-list sh-tight">{d.items.map((x) => <li key={x.id} className="sh-list-row"><span className="sh-list-main"><b>{agent(x.userAgent)}</b><span className="small muted">{x.ip}, signed in {stamp(x.createdAt)}, {x.current ? 'active now' : `last used ${ago(x.lastSeenAt)}`}</span></span>{x.current ? <Pill tone="ok">This device</Pill> : <Button small busy={busy === x.id} onClick={() => void end([x.id])}>Sign out</Button>}</li>)}</ul>
    {other.length > 1 && <Button kind="danger" onClick={async () => { if (await ask({ title: 'Sign out everywhere else?', body: `${other.length} other devices will have to sign in again.`, action: 'Sign out all others', danger: true })) void end(other.map((x) => x.id)) }}>Sign out all other devices</Button>}</> }}</Load>
}

function Tokens() {
  const l = useLoad((s) => api.get<List<AccessToken>>('/me/tokens', undefined, s), []); const [make, setMake] = useState(false); const [fresh, setFresh] = useState<AccessToken | null>(null)
  const drop = async (t: AccessToken) => { if (!(await ask({ title: `Delete the token “${t.name}”?`, body: 'Anything that uses it stops working at once.', action: 'Delete token', danger: true }))) return; try { await api.del('/me/tokens/' + t.id); l.setData((d) => d && { ...d, items: d.items.filter((x) => x.id !== t.id) }) } catch (e) { fail(e) } }
  return <><p className="muted">A token lets a script act as you. For a shared integration, ask for a bot instead, so it keeps working if you leave.</p><Load from={l}>{(d) => d.items.length ? <ul className="sh-list sh-tight">{d.items.map((t) => { const dead = t.expiresAt && +new Date(t.expiresAt) < Date.now(); return <li key={t.id} className="sh-list-row"><span className="sh-list-main"><b>{t.name}</b><span className="small muted">Created {stamp(t.createdAt)}, {t.lastUsedAt ? `last used ${ago(t.lastUsedAt)}` : 'never used'}, {t.expiresAt ? `${dead ? 'expired' : 'expires'} ${stamp(t.expiresAt)}` : 'does not expire'}</span></span><Button small kind="danger" onClick={() => void drop(t)}>Delete</Button></li> })}</ul> : <p>You have no tokens.</p>}</Load>
    <Button kind="primary" onClick={() => setMake(true)}>New token</Button>{make && <NewToken onClose={() => setMake(false)} done={(t) => { setMake(false); setFresh(t); l.reload() }} />}
    {fresh && <Dialog open onClose={() => setFresh(null)} title="Copy your token now" footer={<Button kind="primary" onClick={() => setFresh(null)}>I have copied it</Button>}><p>Idaten stores only a fingerprint of it, so it cannot be shown again.</p><div className="sh-secret"><code>{fresh.token}</code><Button small onClick={() => void copy(fresh.token!, 'Token copied.')}><Copy size={14} />Copy</Button></div><p className="small muted">Send it as <code>Authorization: Bearer</code> followed by the token.</p></Dialog>}</>
}
function NewToken({ onClose, done }: { onClose: () => void; done: (t: AccessToken) => void }) {
  const [name, setName] = useState(''); const [days, setDays] = useState('90'); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const make = async () => { setBusy(true); setErr(''); try { done(await api.post<AccessToken>('/me/tokens', { name: name.trim(), expiresAt: days ? new Date(Date.now() + +days * 864e5).toISOString() : null })) } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  return <Dialog open onClose={onClose} title="New access token" width={440} onSubmit={() => void make()} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!name.trim()}>Create token</Button></>}><Field label="What is it for?" error={err}>{(a) => <Input {...a} autoFocus maxLength={80} placeholder="Deploy notifications" value={name} onChange={(e) => setName(e.target.value)} />}</Field><Field label="Expires after">{(a) => <Select {...a} value={days} onChange={(e) => setDays(e.target.value)}><option value="30">30 days</option><option value="90">90 days</option><option value="365">1 year</option><option value="">Never</option></Select>}</Field></Dialog>
}

function Jira() {
  const l = useLoad((s) => api.get<JiraStatus>('/jira/status', undefined, s), []); const [token, setToken] = useState(''); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const linked = (v: boolean) => set((s) => ({ me: { ...s.me!, jiraLinked: v } }))
  const link = async () => { setBusy(true); setErr(''); try { await api.put('/jira/account', { token: token.trim() }); setToken(''); linked(true); l.reload(); toast('Jira account linked.') } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  const unlink = async () => { if (!(await ask({ title: 'Unlink your Jira account?', body: 'You can still see issue cards. To change issues from Idaten you must link it again. The token itself stays valid in Jira until you revoke it there.', action: 'Unlink', danger: true }))) return; try { await api.del('/jira/account'); linked(false); l.reload() } catch (e) { fail(e) } }
  return <Load from={l}>{(d) => { const base = d.url.replace(/\/$/, ''); return !d.configured ? <p>Jira is not connected to this server. An administrator can connect it.</p> : <div className="sh-form">{d.linked && <div className="sh-note ok"><p>Linked as <b>{d.displayName || d.username}</b>. What you do to an issue here is done under your name in Jira.</p><Button small kind="danger" onClick={() => void unlink()}>Unlink</Button></div>}
    <h3>{d.linked ? 'Replace the token' : 'Link your account'}</h3><p>Idaten changes Jira issues with your own permissions, so it needs a personal access token from you.</p>
    <ol className="sh-steps"><li>Open {base ? <a href={base + '/secure/ViewProfile.jspa'} target="_blank" rel="noreferrer">your Jira profile</a> : 'your Jira profile'}. It is under your picture at the top right of Jira, then <b>Profile</b>.</li><li>Choose <b>Personal Access Tokens</b> on the left, then <b>Create token</b>.</li><li>Name it <b>Idaten</b>. Pick an expiry date your policy allows, then choose <b>Create</b>.</li><li>Copy the token. Jira shows it only once. Paste it here.</li></ol>
    <form className="sh-form" onSubmit={(e) => { e.preventDefault(); void link() }}><Field label="Personal access token" error={err} hint="Checked with Jira, then stored encrypted.">{(a) => <Input {...a} type="password" autoComplete="off" className="mono" value={token} onChange={(e) => { setToken(e.target.value); setErr('') }} />}</Field><div><Button type="submit" kind="primary" busy={busy} disabled={!token.trim()}>{d.linked ? 'Replace token' : 'Link Jira account'}</Button></div></form></div> }}</Load>
}
