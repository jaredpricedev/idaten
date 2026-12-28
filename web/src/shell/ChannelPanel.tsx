import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react'
import { Archive, Download, Ellipsis, FileText, Link2, LogOut, Pencil, PinOff, UserPlus, X } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { ChannelMember, FileInfo, ID, Message, MyChannel, User } from '@/api/types'
import { ask, Avatar, Button, Empty, Field, IconButton, Input, Menu, Select, Switch, TextArea, toast } from '@/ui'
import { bytes } from '@/lib/bytes'
import { channelTitle, displayName, need, addUsers, putMessages, get, set, useStore, useUser } from '@/state/store'
import { openDialog, openPanel, type Panel } from '@/state/panel'
import { on } from '@/state/socket'
import { dayTime, stamp } from '@/lib/time'
import { copyLink, leaveChannel, setMine } from './actions'
import { KindField, MarkingField, policy, PostingField, PurposeField, ruleError, RulesField, type ChannelValues } from './ChannelForm'
import { fail, Load, useDebounced, useLoad, Wait } from './hooks'
import { go } from './nav'
import { isDirect } from './sections'

const Integrations = lazy(() => import('@/work').then((m) => ({ default: m.ChannelIntegrations }))), Subscriptions = lazy(() => import('@/work').then((m) => ({ default: m.JiraSubscriptions })))
const Markdown = lazy(() => import('@/lib/markdown').then((m) => ({ default: m.Markdown })))
type Tab = NonNullable<Extract<Panel, { kind: 'channel' }>['tab']>

export function ChannelPanel({ channelId, tab }: { channelId: ID; tab?: Tab }) {
  const mine = useStore((s) => s.channels[channelId]); const jira = useStore((s) => !!s.settings?.jiraEnabled); const l = useLoad((s) => (get().channels[channelId] ? Promise.resolve(null) : api.get<MyChannel>('/channels/' + channelId, undefined, s)), [channelId]); const c = mine ?? l.data ?? undefined
  const [t, setT] = useState<Tab>(tab ?? 'about'); useEffect(() => { if (tab) setT(tab) }, [tab])
  if (!c) return <><Head title="Channel" /><Load from={l}>{() => <Wait />}</Load></>
  const direct = isDirect(c); const tabs: [Tab, string][] = [['about', 'About'], ['members', 'Members'], ['pins', 'Pins'], ['files', 'Files'], ...(mine ? [['notifications', 'Notifications'] as [Tab, string]] : []), ...(!direct ? [['integrations', 'Integrations'] as [Tab, string]] : []), ...(!direct && jira ? [['jira', 'Jira'] as [Tab, string]] : [])]
  return <><Head title={channelTitle(c)} />
    <div className="tabs panel-tabs" role="tablist" aria-label="Channel details" onKeyDown={(e) => { const d = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0; if (!d) return; const i = tabs.findIndex(([k]) => k === t), n = tabs[(i + d + tabs.length) % tabs.length][0]; setT(n); (e.currentTarget.children[(i + d + tabs.length) % tabs.length] as HTMLElement).focus() }}>{tabs.map(([k, n]) => <button key={k} role="tab" className="tab" aria-selected={t === k} tabIndex={t === k ? 0 : -1} onClick={() => setT(k)}>{n}</button>)}</div>
    <div className="panel-body scroll" role="tabpanel">
      {t === 'about' && <About c={c} joined={!!mine} />}{t === 'members' && <Members c={c} />}{t === 'pins' && <Pins c={c} />}{t === 'files' && <FilesTab c={c} />}{t === 'notifications' && mine && <Notify c={mine} />}
      {t === 'integrations' && c.teamId && <div className="panel-pad"><Suspense fallback={<Wait />}><Integrations channelId={c.id} teamId={c.teamId} /></Suspense></div>}{t === 'jira' && <div className="panel-pad"><Suspense fallback={<Wait />}><Subscriptions channelId={c.id} /></Suspense></div>}
    </div></>
}
function Head({ title }: { title: string }) { return <header className="view-head"><h2 className="grow truncate">{title}</h2><IconButton label="Close" onClick={() => openPanel(null)}><X size={18} /></IconButton></header> }
const Fact = ({ name, children }: { name: string; children: ReactNode }) => <div className="sh-fact"><dt>{name}</dt><dd>{children}</dd></div>

function About({ c, joined }: { c: MyChannel; joined: boolean }) {
  const [edit, setEdit] = useState(false); const by = useUser(c.creatorId); const marks = useStore((s) => s.settings?.classification); const mark = marks?.enabled ? marks.markings.find((m) => m.key === c.classification) : undefined; const direct = isDirect(c); useEffect(() => need([c.creatorId]), [c.creatorId])
  if (edit) return <EditChannel c={c} done={() => setEdit(false)} />
  const archive = async () => { if (!c.archivedAt && !(await ask({ title: `Archive ${c.name}?`, body: 'Nobody can post in it any more. Its messages stay searchable, and an admin can bring it back.', action: 'Archive channel', danger: true }))) return; try { await api.post(`/channels/${c.id}/${c.archivedAt ? 'unarchive' : 'archive'}`); toast(c.archivedAt ? 'The channel is open again.' : 'Channel archived.') } catch (e) { fail(e) } }
  return <div className="panel-pad">
    {c.archivedAt && <p className="sh-note">This channel was archived on {dayTime(c.archivedAt)}.</p>}
    {!direct && <dl className="sh-facts"><Fact name="Purpose">{c.purpose || <span className="muted">Not set</span>}</Fact>{c.header && <Fact name="Header"><Suspense fallback={c.header}><Markdown text={c.header} /></Suspense></Fact>}
      <Fact name="Access">{c.kind === 'public' ? 'Public. Anyone in the team can read and join.' : 'Private. Only members can see it.'}</Fact>{c.posting === 'admins' && <Fact name="Posting">Only channel admins can post.</Fact>}
      {mark && <Fact name="Marking"><span className="sh-mark-chip" style={{ background: mark.background, color: mark.color }}>{mark.label}</span></Fact>}
      {!!c.accessPolicy?.all.length && <Fact name="Access rules"><ul className="sh-rule-list">{c.accessPolicy.all.map((r, i) => <li key={i}><span className="mono">{r.attr}</span> {r.op === 'in' ? 'is one of' : r.op === 'not_in' ? 'is none of' : 'includes all of'} <span className="mono">{r.values.join(', ')}</span></li>)}</ul></Fact>}
      {c.retentionDays !== null && <Fact name="Kept for">{c.retentionDays} days</Fact>}<Fact name="Created">{dayTime(c.createdAt)}{by && ` by ${displayName(by)}`}</Fact></dl>}
    <div className="panel-acts">{c.canManage && !direct && <Button onClick={() => setEdit(true)}><Pencil size={15} />Edit channel</Button>}<Button onClick={() => void copyLink('/c/' + c.id)}><Link2 size={15} />Copy link</Button>
      {c.canManage && !direct && <a className="btn" href={`/api/v1/channels/${c.id}/export?format=csv`} download><Download size={15} />Export messages</a>}
      {joined && !direct && <Button onClick={() => void leaveChannel(c.id).then((ok) => { if (ok) { openPanel(null); if (location.pathname.startsWith('/c/' + c.id)) go('/catch-up') } })}><LogOut size={15} />Leave</Button>}{c.canManage && !direct && c.slug !== 'general' && <Button kind="danger" onClick={() => void archive()}><Archive size={15} />{c.archivedAt ? 'Unarchive' : 'Archive'}</Button>}</div></div>
}
function EditChannel({ c, done }: { c: MyChannel; done: () => void }) {
  const [v, setV] = useState<ChannelValues & { header: string }>({ name: c.name, kind: c.kind, purpose: c.purpose, header: c.header, posting: c.posting, classification: c.classification, rules: c.accessPolicy?.all ?? [], retentionDays: c.retentionDays }); const [days, setDays] = useState(c.retentionDays === null ? '' : String(c.retentionDays)); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const up = (p: Partial<typeof v>) => { setV({ ...v, ...p }); setErr('') }
  const save = async () => {
    const bad = ruleError(v.rules) || (days && !(Number.isInteger(+days) && +days > 0) ? 'Enter the number of days to keep messages, or leave it empty.' : ''); if (bad) return setErr(bad)
    const old: Record<string, unknown> = { name: c.name, kind: c.kind, purpose: c.purpose, header: c.header, posting: c.posting, classification: c.classification, accessPolicy: c.accessPolicy, retentionDays: c.retentionDays }; const now: Record<string, unknown> = { name: v.name.trim(), kind: v.kind, purpose: v.purpose.trim(), header: v.header.trim(), posting: v.posting, classification: v.classification, accessPolicy: policy(v.rules), retentionDays: days ? +days : null }
    const p = Object.fromEntries(Object.entries(now).filter(([k, x]) => JSON.stringify(x) !== JSON.stringify(old[k]))); if (!Object.keys(p).length) return done()
    if (p.kind && !(await ask({ title: p.kind === 'public' ? `Make ${c.name} public?` : `Make ${c.name} private?`, body: p.kind === 'public' ? 'Everyone in the team will be able to read all of it, including earlier messages.' : 'Only its current members will be able to see it.', action: p.kind === 'public' ? 'Make public' : 'Make private', danger: p.kind === 'public' }))) return
    setBusy(true); try { const r = await api.patch<MyChannel | undefined>('/channels/' + c.id, p); set((s) => (s.channels[c.id] ? { channels: { ...s.channels, [c.id]: { ...s.channels[c.id], ...(r?.id ? r : (p as Partial<MyChannel>)) } } } : {})); toast('Channel updated.'); done() } catch (e) { setErr((e as Error).message) } finally { setBusy(false) }
  }
  return <form className="panel-pad sh-form" onSubmit={(e) => { e.preventDefault(); void save() }}>
    <Field label="Name">{(a) => <Input {...a} maxLength={64} value={v.name} onChange={(e) => up({ name: e.target.value })} />}</Field><PurposeField value={v.purpose} onChange={(purpose) => up({ purpose })} />
    <Field label="Header" hint="Shown at the top of the channel. Links work here.">{(a) => <TextArea {...a} rows={2} maxLength={1024} value={v.header} onChange={(e) => up({ header: e.target.value })} />}</Field>
    <KindField value={v.kind} onChange={(kind) => up({ kind })} /><PostingField value={v.posting} onChange={(posting) => up({ posting })} /><MarkingField value={v.classification} onChange={(classification) => up({ classification })} /><RulesField value={v.rules} onChange={(rules) => up({ rules })} />
    <Field label="Keep messages for (days)" hint="Leave empty to follow the team’s setting.">{(a) => <Input {...a} inputMode="numeric" value={days} onChange={(e) => { setDays(e.target.value); setErr('') }} />}</Field>
    {err && <div className="gate-error" role="alert">{err}</div>}<div className="row"><Button type="submit" kind="primary" busy={busy} disabled={!v.name.trim()}>Save</Button><Button kind="quiet" onClick={done}>Cancel</Button></div></form>
}

function Members({ c }: { c: MyChannel }) {
  const [q, setQ] = useState(''); const dq = useDebounced(q.trim(), 150); const me = useStore((s) => s.me!.id), direct = isDirect(c)
  const page = async (cursor?: string, s?: AbortSignal) => { const r = await api.get<List<ChannelMember>>(`/channels/${c.id}/members`, { q: dq, cursor }, s); addUsers(r.items.map((x) => x.user)); return r }
  const l = useLoad((s) => page(undefined, s), [c.id, dq])
  useEffect(() => { const f = (d: { channelId: ID }) => { if (d.channelId === c.id) l.reload() }; const a = on('channel.member_added', f), b = on('channel.member_removed', f); return () => { a(); b() } }, [c.id, l.reload])
  const role = async (u: User, r: 'member' | 'admin') => { l.setData((d) => d && { ...d, items: d.items.map((x) => (x.user.id === u.id ? { ...x, role: r } : x)) }); try { await api.patch(`/channels/${c.id}/members/${u.id}`, { role: r }) } catch (e) { l.reload(); fail(e) } }
  const remove = async (u: User) => { if (!(await ask({ title: `Remove ${displayName(u)}?`, body: c.kind === 'private' ? 'They lose access to this channel and its history at once.' : 'They can join again, because this channel is public.', action: 'Remove from channel', danger: true }))) return; try { await api.del(`/channels/${c.id}/members/${u.id}`); l.setData((d) => d && { ...d, items: d.items.filter((x) => x.user.id !== u.id) }) } catch (e) { fail(e) } }
  return <div className="panel-pad"><div className="row"><Input type="search" aria-label="Find a member" placeholder="Find a member" value={q} onChange={(e) => setQ(e.target.value)} />{!direct && !c.archivedAt && <Button onClick={() => openDialog({ kind: 'invite', channelId: c.id })}><UserPlus size={16} />Add</Button>}</div>
    <Load from={l}>{(d) => <ul className="sh-list sh-tight">{d.items.map(({ user: u, role: r }) => <Member key={u.id} u={u} admin={r === 'admin'} menu={!direct && c.canManage && u.id !== me ? <Menu align="end" trigger={<button className="icon-btn sm" aria-label={`Options for ${displayName(u)}`}><Ellipsis size={16} /></button>} items={[r === 'admin' ? { label: 'Make a regular member', onSelect: () => void role(u, 'member') } : { label: 'Make channel admin', onSelect: () => void role(u, 'admin'), hidden: u.isGuest }, { label: 'Remove from channel', danger: true, onSelect: () => void remove(u) }]} /> : null} />)}
      {!d.items.length && <li className="side-none">Nobody matches “{dq}”.</li>}{d.nextCursor && <li className="sh-list-more"><Button onClick={() => page(d.nextCursor).then((r) => l.setData((x) => x && { ...r, items: [...x.items, ...r.items] })).catch(fail)}>Show more</Button></li>}</ul>}</Load></div>
}
function Member({ u, admin, menu }: { u: User; admin: boolean; menu: ReactNode }) { const live = useStore((s) => s.users[u.id]?.presence ?? u.presence); return <li className="sh-list-row"><Avatar user={u} size={30} presence={u.kind === 'bot' ? undefined : live} /><button className="sh-list-main" onClick={() => openPanel({ kind: 'user', userId: u.id })}><b className="truncate">{displayName(u)}</b><span className="small muted truncate">{[admin && 'Admin', u.isGuest && 'Guest', u.kind === 'bot' && 'Bot', u.title || '@' + u.username].filter(Boolean).join(', ')}</span></button>{menu}</li> }

function Pins({ c }: { c: MyChannel }) {
  const l = useLoad(async (s) => { const r = await api.get<List<Message>>(`/channels/${c.id}/pins`, undefined, s); putMessages(r.items); return r }, [c.id]); useEffect(() => on('message.updated', (d: { message: Message }) => { if (d.message.channelId === c.id) l.reload() }), [c.id, l.reload])
  const unpin = async (m: Message) => { l.setData((d) => d && { ...d, items: d.items.filter((x) => x.id !== m.id) }); try { await api.del(`/messages/${m.id}/pin`) } catch (e) { l.reload(); fail(e) } }
  return <Load from={l}>{(d) => d.items.length ? <ul className="sh-list">{d.items.map((m) => <li key={m.id} className="sh-list-row"><Pinned m={m} />{c.canPost && <IconButton small label="Unpin" onClick={() => void unpin(m)}><PinOff size={16} /></IconButton>}</li>)}</ul> : <Empty title="No pinned messages">Pin a message from its menu to keep it easy to find for everyone here.</Empty>}</Load>
}
function Pinned({ m }: { m: Message }) { const u = useUser(m.userId); return <div className="sh-list-main"><button className="cu-line sh-plain" onClick={() => go('/m/' + m.id)}><b className="cu-who truncate">{m.props?.overrideName || displayName(u)}</b><time className="cu-at num">{stamp(m.createdAt)}</time></button><Suspense fallback={m.body}><Markdown text={m.body} compact /></Suspense>{m.files.map((f) => <a key={f.id} className="small" href={'/api/v1/files/' + f.id} download={f.name}>{f.name}</a>)}</div> }

interface ChannelFile { file: FileInfo; messageId: ID; userId: ID; createdAt: string }
function FilesTab({ c }: { c: MyChannel }) {
  const [q, setQ] = useState(''); const dq = useDebounced(q.trim(), 150); const page = async (cursor?: string, s?: AbortSignal) => { const r = await api.get<List<ChannelFile>>(`/channels/${c.id}/files`, { q: dq, cursor }, s); need(r.items.map((f) => f.userId)); return r }; const l = useLoad((s) => page(undefined, s), [c.id, dq])
  return <div className="panel-pad"><Input type="search" aria-label="Find a file" placeholder="Find a file by name" value={q} onChange={(e) => setQ(e.target.value)} /><Load from={l}>{(d) => d.items.length ? <ul className="sh-list sh-tight">{d.items.map((f) => <FileRow key={f.file.id} f={f} />)}{d.nextCursor && <li className="sh-list-more"><Button onClick={() => page(d.nextCursor).then((r) => l.setData((x) => x && { ...r, items: [...x.items, ...r.items] })).catch(fail)}>Show more</Button></li>}</ul> : <p className="side-none">{dq ? `No file matches “${dq}”.` : 'Files shared in this channel are listed here.'}</p>}</Load></div>
}
function FileRow({ f }: { f: ChannelFile }) { const u = useUser(f.userId); return <li className="sh-list-row"><span className="cu-face">{f.file.hasThumb ? <img className="find-thumb" src={`/api/v1/files/${f.file.id}/thumb`} alt="" loading="lazy" /> : <FileText size={19} aria-hidden />}</span><button className="sh-list-main" title="Show the message" onClick={() => go('/m/' + f.messageId)}><b className="truncate">{f.file.name}</b><span className="small muted num">{bytes(f.file.size)} from {displayName(u)}, {stamp(f.createdAt)}</span></button><a className="icon-btn sm" aria-label={`Download ${f.file.name}`} href={'/api/v1/files/' + f.file.id} download={f.file.name}><Download size={16} /></a></li> }

function Notify({ c }: { c: MyChannel }) {
  const def = useStore((s) => s.me?.prefs.notifyDesktop ?? 'mentions')
  return <div className="panel-pad sh-form"><Field label="Notify me about">{(a) => <Select {...a} value={c.notify} disabled={c.muted} onChange={(e) => void setMine(c.id, { notify: e.target.value as MyChannel['notify'] })}><option value="default">My default ({def === 'all' ? 'every message' : def === 'none' ? 'nothing' : 'mentions only'})</option><option value="all">Every message</option><option value="mentions">Mentions only</option><option value="none">Nothing</option></Select>}</Field>
    <div className="set-row"><span className="grow"><b>Mute</b><span className="small muted sh-block">No notifications and no bold name. Mentions still appear in Catch up.</span></span><Switch label="Mute" checked={c.muted} onChange={(muted) => void setMine(c.id, { muted })} /></div>
    <button className="sh-linkish" onClick={() => go('/settings/notifications')}>Notification settings for all channels</button></div>
}
