import { lazy, Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useLocation } from 'wouter'
import { Hash, Lock, Smile, Users } from 'lucide-react'
import { api, Failure, type List } from '@/api/client'
import type { Channel, ID, Message, MyChannel, Team, User } from '@/api/types'
import { Avatar, Button, cx, Dialog, Empty, Field, Input, Popover, Select, Spinner, Switch, TextArea, toast } from '@/ui'
import { can, channelTitle, displayName, get, openDirect, putChannel, reloadTeam, useMe, useStore, useUser } from '@/state/store'
import { openPanel, useDialog, type AppDialog } from '@/state/panel'
import { dayTime } from '@/lib/time'
import { setStatus } from './actions'
import { blank, KindField, MarkingField, policy, PostingField, PurposeField, ruleError, RulesField, type ChannelValues } from './ChannelForm'
import { fail, Load, useDebounced, useLoad } from './hooks'
import { rank } from './fuzzy'
import { currentTeam, go, goChannel, mod, switchTeam, useNav, useTeamId } from './nav'
import { PeoplePicker } from './People'
import { Switcher } from './Switcher'

const Work = lazy(() => import('@/work').then((m) => ({ default: m.WorkDialogs as unknown as (p: { dialog: AppDialog; onClose: () => void }) => ReactNode })))
const Everyday = lazy(() => import('@/chat/dialogs').then((m) => ({ default: m.ChatDialogs })))
const Markdown = lazy(() => import('@/lib/markdown').then((m) => ({ default: m.Markdown })))
const EmojiPicker = lazy(() => import('@/lib/emoji').then((m) => ({ default: m.EmojiPicker })))
const Emoji = lazy(() => import('@/lib/emoji').then((m) => ({ default: m.Emoji })))

export function Dialogs() {
  const dialog = useDialog((s) => s.dialog); const [loc] = useLocation(); const onClose = () => useDialog.setState((s) => (s.dialog === dialog ? { dialog: null } : s))
  useEffect(() => { useDialog.setState({ dialog: null }) }, [loc])
  if (!dialog) return null
  switch (dialog.kind) {
    case 'switcher': return <Switcher onClose={onClose} />
    case 'channel-create': return <CreateChannel onClose={onClose} />
    case 'channel-browse': return <Browse onClose={onClose} />
    case 'direct': return <Direct onClose={onClose} />
    case 'invite': return <Invite onClose={onClose} channelId={dialog.channelId} teamId={dialog.teamId} />
    case 'status': return <Status onClose={onClose} />
    case 'team-create': return <TeamDialog onClose={onClose} />
    case 'shortcuts': return <Shortcuts onClose={onClose} />
    case 'move': case 'readers': case 'share': return <Suspense><Everyday dialog={dialog} onClose={onClose} /></Suspense>
    case 'forward': return <Forward onClose={onClose} id={dialog.messageId} />
    case 'revisions': return <Revisions onClose={onClose} id={dialog.messageId} />
    case 'summary': return <Summary onClose={onClose} channelId={dialog.channelId} rootId={dialog.rootId} />
    case 'jira-create': case 'run-start': return <Suspense><Work dialog={dialog} onClose={onClose} /></Suspense>
  }
}
interface P { onClose: () => void }
function Err({ children }: { children: string }) { const el = useRef<HTMLDivElement>(null); useEffect(() => { if (children) el.current?.scrollIntoView({ block: 'nearest' }) }, [children]); return children ? <div ref={el} className="gate-error" role="alert">{children}</div> : null }

function CreateChannel({ onClose }: P) {
  const team = currentTeam(); const [v, setV] = useState<ChannelValues>(blank); const [people, setPeople] = useState<User[]>([]); const [busy, setBusy] = useState(false); const [err, setErr] = useState<Failure | null>(null); const [more, setMore] = useState(false)
  const up = (p: Partial<ChannelValues>) => { setV({ ...v, ...p }); setErr(null) }
  const save = async () => {
    const bad = ruleError(v.rules); if (bad) return setErr(new Failure(422, 'invalid', bad)); setBusy(true)
    try { const c = await api.post<MyChannel>(`/teams/${team}/channels`, { name: v.name.trim(), kind: v.kind, purpose: v.purpose.trim(), posting: v.posting, classification: v.classification, accessPolicy: policy(v.rules), memberIds: people.map((u) => u.id) }); putChannel(c); onClose(); goChannel(c.id) } catch (e) { setErr(e as Failure) } finally { setBusy(false) }
  }
  if (!team) return <Dialog open onClose={onClose} title="New channel"><p>Join a team first. Channels live inside a team.</p></Dialog>
  return <Dialog open onClose={onClose} title="New channel" onSubmit={save} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!v.name.trim()}>Create channel</Button></>}>
    <Field label="Name" error={err?.fields.name}>{(a) => <Input {...a} autoFocus maxLength={64} placeholder="ingress-migration" value={v.name} onChange={(e) => up({ name: e.target.value })} />}</Field>
    <KindField value={v.kind} onChange={(kind) => up({ kind })} />
    <PurposeField value={v.purpose} onChange={(purpose) => up({ purpose })} />
    <PeoplePicker label="Add people" value={people} onChange={setPeople} query={{ teamId: team }} exclude={[get().me!.id]} />
    <MarkingField value={v.classification} onChange={(classification) => up({ classification })} />
    {more ? <><PostingField value={v.posting} onChange={(posting) => up({ posting })} /><RulesField value={v.rules} onChange={(rules) => up({ rules })} /></> : <button type="button" className="sh-linkish" onClick={() => setMore(true)}>Posting and access rules</button>}
    <Err>{err && !err.fields.name ? err.message : ''}</Err>
  </Dialog>
}

interface Listing { channel: Channel; memberCount: number; joined: boolean }
function Browse({ onClose }: P) {
  const team = useTeamId(); const [q, setQ] = useState(''); const [archived, setArchived] = useState(false); const dq = useDebounced(q.trim(), 150); const [more, setMore] = useState<{ items: Listing[]; cursor: string } | null>(null); const [busy, setBusy] = useState('')
  const l = useLoad((s) => (team ? api.get<List<Listing>>(`/teams/${team}/channels`, { q: dq, archived }, s) : Promise.resolve({ items: [], nextCursor: '' })), [team, dq, archived]); useEffect(() => setMore(null), [l.data])
  const cursor = more ? more.cursor : (l.data?.nextCursor ?? ''); const items = [...(l.data?.items ?? []), ...(more?.items ?? [])]
  const next = async () => { try { const r = await api.get<List<Listing>>(`/teams/${team}/channels`, { q: dq, archived, cursor }); setMore({ items: [...(more?.items ?? []), ...r.items], cursor: r.nextCursor }) } catch (e) { fail(e) } }
  const join = async (x: Listing) => { setBusy(x.channel.id); try { if (!x.joined && !x.channel.archivedAt) { await api.post(`/channels/${x.channel.id}/join`); putChannel(await api.get<MyChannel>('/channels/' + x.channel.id)) } onClose(); goChannel(x.channel.id) } catch (e) { fail(e) } finally { setBusy('') } }
  return <Dialog open onClose={onClose} title="Browse channels" width={620} footer={<><label className="row grow small"><Switch label="Show archived channels" checked={archived} onChange={setArchived} />Show archived</label>{!get().me!.isGuest && <Button onClick={() => useDialog.setState({ dialog: { kind: 'channel-create' } })}>New channel</Button>}</>}>
    <Input type="search" autoFocus aria-label="Find a channel" placeholder="Name or purpose" value={q} onChange={(e) => setQ(e.target.value)} />
    <div className="sh-browse"><Load from={l} lines={5}>{() => items.length ? <>{items.map((x) => <div key={x.channel.id} className="sh-browse-row"><span className="sh-pick-icon">{x.channel.kind === 'private' ? <Lock size={16} /> : <Hash size={17} />}</span><span className="grow"><button className="sh-browse-name" onClick={() => { onClose(); goChannel(x.channel.id) }}>{x.channel.name}</button><span className="small muted truncate sh-block">{x.channel.teamId !== team && <>Shared by {get().teams[x.channel.teamId!]?.name ?? 'another team'}{x.channel.purpose ? '. ' : ''}</>}{x.channel.purpose || (x.channel.teamId !== team ? '' : x.channel.archivedAt ? 'Archived' : 'No purpose set')}</span></span><span className="small muted num row"><Users size={14} aria-hidden />{x.memberCount}<span className="sr"> members</span></span><Button small busy={busy === x.channel.id} onClick={() => void join(x)}>{x.joined ? 'Open' : x.channel.archivedAt ? 'Read' : 'Join'}</Button></div>)}{cursor && <Button onClick={() => void next()}>Show more</Button>}</>
      : <p className="muted">{dq ? `No channel matches “${dq}”.` : 'There are no public channels here yet. Create the first one.'}</p>}</Load></div>
  </Dialog>
}

function Direct({ onClose }: P) {
  const [l, setL] = useState<User[]>([]); const [busy, setBusy] = useState(false)
  const open = async () => { if (!l.length) return; setBusy(true); try { const c = await openDirect(l.map((u) => u.id)); onClose(); goChannel(c.id) } catch (e) { fail(e) } finally { setBusy(false) } }
  return <Dialog open onClose={onClose} title="New message" onSubmit={() => void open()} footer={<Button type="submit" kind="primary" busy={busy} disabled={!l.length}>{l.length > 1 ? 'Open group message' : 'Open conversation'}</Button>}><PeoplePicker autoFocus label="To" value={l} onChange={setL} max={7} hint={l.length >= 7 ? 'A group message holds up to 7 other people. Use a private channel for more.' : 'One person for a direct message, up to 7 for a group.'} /></Dialog>
}

function Invite({ onClose, channelId, teamId }: P & { channelId?: ID; teamId?: ID }) {
  const c = useStore((s) => (channelId ? s.channels[channelId] : undefined)); const t = useStore((s) => (teamId ? s.teams[teamId] : c?.teamId ? s.teams[c.teamId] : undefined)); const [l, setL] = useState<User[]>([]); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const name = c ? c.name : (t?.name ?? 'the team')
  const add = async () => { if (!l.length) return; setBusy(true); setErr(''); try { await api.post(c ? `/channels/${c.id}/members` : `/teams/${teamId}/members`, { userIds: l.map((u) => u.id) }); toast(l.length === 1 ? `${displayName(l[0])} was added to ${name}.` : `${l.length} people were added to ${name}.`); onClose() } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  return <Dialog open onClose={onClose} title={`Add people to ${name}`} onSubmit={() => void add()} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!l.length}>{l.length > 1 ? `Add ${l.length} people` : 'Add'}</Button></>}><PeoplePicker autoFocus label="People" value={l} onChange={(x) => { setL(x); setErr('') }} query={c ? { notInChannelId: c.id } : undefined} hint={c?.accessPolicy ? 'This channel has access rules. People who do not match them cannot be added.' : undefined} /><Err>{err}</Err></Dialog>
}

const PRESETS: { emoji: string; text: string; mins: number | 'day' | 'week' | null }[] = [{ emoji: 'calendar', text: 'In a meeting', mins: 60 }, { emoji: 'pager', text: 'On call', mins: 'week' }, { emoji: 'no_entry', text: 'Focus time', mins: 120 }, { emoji: 'house', text: 'Working remotely', mins: 'day' }, { emoji: 'palm_tree', text: 'On leave', mins: null }]
const until = (m: string) => { if (!m) return null; const d = new Date(); if (m === 'day') d.setHours(23, 59, 0, 0); else if (m === 'week') { d.setDate(d.getDate() + ((7 - d.getDay()) % 7)); d.setHours(23, 59, 0, 0) } else d.setMinutes(d.getMinutes() + Number(m)); return d.toISOString() }
function Status({ onClose }: P) {
  const me = useMe(); const [emoji, setEmoji] = useState(me.statusEmoji); const [text, setText] = useState(me.statusText); const [clear, setClear] = useState(me.statusUntil ? 'keep' : ''); const [pick, setPick] = useState(false); const [busy, setBusy] = useState(false)
  const save = async (e = emoji, t = text, u = clear === 'keep' ? me.statusUntil : until(clear)) => { setBusy(true); if (await setStatus({ emoji: t || e ? e || 'speech_balloon' : '', text: t.trim(), until: t || e ? u : null })) onClose(); setBusy(false) }
  return <Dialog open onClose={onClose} title="Set a status" width={460} onSubmit={() => void save()} footer={<>{(me.statusText || me.statusEmoji) && <Button kind="quiet" onClick={() => void save('', '', null)}>Clear status</Button>}<Button type="submit" kind="primary" busy={busy}>Save</Button></>}>
    <div className="sh-status-in"><Popover open={pick} onOpenChange={setPick} trigger={<button type="button" className="icon-btn" aria-label="Choose an emoji">{emoji ? <Suspense><Emoji name={emoji} size={20} /></Suspense> : <Smile size={19} />}</button>}><Suspense fallback={<Spinner />}><EmojiPicker onPick={(n) => { setEmoji(n); setPick(false) }} /></Suspense></Popover><Input autoFocus aria-label="Status" placeholder="What are you doing?" maxLength={100} value={text} onChange={(e) => setText(e.target.value)} /></div>
    <Field label="Clear after">{(a) => <Select {...a} value={clear} onChange={(e) => setClear(e.target.value)}>{me.statusUntil && <option value="keep">{dayTime(me.statusUntil)}</option>}<option value="">Until I clear it</option><option value="30">30 minutes</option><option value="60">1 hour</option><option value="120">2 hours</option><option value="240">4 hours</option><option value="day">End of today</option><option value="week">End of this week</option></Select>}</Field>
    <div role="group" aria-label="Suggestions">{PRESETS.map((p) => <button key={p.text} type="button" className="sh-pick" onClick={() => { setEmoji(p.emoji); setText(p.text); setClear(p.mins === null ? '' : String(p.mins)) }}><span className="sh-pick-icon"><Suspense><Emoji name={p.emoji} /></Suspense></span>{p.text}</button>)}</div>
  </Dialog>
}

const slugOf = (s: string) => s.toLowerCase().normalize('NFKD').replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 60)
function TeamDialog({ onClose }: P) {
  const l = useLoad((s) => api.get<List<Team>>('/teams', undefined, s), []); const [name, setName] = useState(''); const [slug, setSlug] = useState(''); const [desc, setDesc] = useState(''); const [open, setOpen] = useState(true); const [busy, setBusy] = useState(''); const [err, setErr] = useState('')
  const enter = async (id: ID) => { await reloadTeam(); switchTeam(id); onClose(); go('/catch-up') }
  const join = async (t: Team) => { setBusy(t.id); try { await api.post(`/teams/${t.id}/join`); await enter(t.id) } catch (e) { fail(e) } finally { setBusy('') } }
  const make = async () => { if (!name.trim()) return; setBusy('new'); setErr(''); try { const t = await api.post<Team>('/teams', { name: name.trim(), slug: slug || slugOf(name), description: desc.trim(), open }); await enter(t.id) } catch (e) { setErr((e as Error).message) } finally { setBusy('') } }
  const may = useStore((s) => s.settings?.teamCreation !== 'admins') || can('teams.manage')
  const other = l.data?.items.filter((t) => !t.role && !t.archivedAt) ?? []
  return <Dialog open onClose={onClose} title={!may ? 'Join a team' : other.length ? 'Join or create a team' : 'Create a team'} onSubmit={may ? () => void make() : undefined} footer={may && <Button type="submit" kind="primary" busy={busy === 'new'} disabled={!name.trim()}>Create team</Button>}>
    {!may && l.data && !other.length && <p>There is no open team to join. An admin can create one or add you to theirs.</p>}
    {l.error && <Err>{l.error}</Err>}
    {other.length > 0 && <><div className="sh-browse">{other.map((t) => <div key={t.id} className="sh-browse-row"><span className="grow"><b>{t.name}</b><span className="small muted truncate sh-block">{t.description || `${t.memberCount} members`}</span></span><Button small busy={busy === t.id} onClick={() => void join(t)}>Join</Button></div>)}</div>{may && <h3 className="sh-subh">New team</h3>}</>}
    {may && <><Field label="Name">{(a) => <Input {...a} autoFocus={!other.length} maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />}</Field>
    <Field label="Address name" hint="Lower-case letters, digits and hyphens.">{(a) => <Input {...a} className="mono" maxLength={60} placeholder={slugOf(name) || 'platform'} value={slug} onChange={(e) => setSlug(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, '-'))} />}</Field>
    <Field label="Description">{(a) => <Input {...a} maxLength={250} value={desc} onChange={(e) => setDesc(e.target.value)} />}</Field>
    <div className="set-row"><span className="grow"><b>Open to everyone</b><span className="small muted sh-block">{open ? 'Anyone signed in can find and join this team.' : 'People join only when they are added.'}</span></span><Switch label="Open to everyone" checked={open} onChange={setOpen} /></div>
    <Err>{err}</Err></>}
  </Dialog>
}

export const KEYS: { name: string; keys: [string, string][] }[] = [
  { name: 'Anywhere', keys: [[mod + 'K', 'Find a channel, person, page or command'], [mod + 'Shift+F', 'Search messages'], ['Alt+↑ ↓', 'Previous or next channel'], ['Alt+Shift+↑ ↓', 'Previous or next unread channel'], ['F1', 'Show me around: what this screen can do'], [mod + '/', 'This list'], ['Esc', 'Close the panel, menu or dialog']] },
  { name: 'Catch up', keys: [['J K', 'Next or previous'], ['Enter', 'Open in its channel'], ['R', 'Reply'], ['Space', 'Hold to peek at the channel or thread'], ['S', 'Save or unsave'], ['E', 'Done, and go to the next'], ['A', 'Acknowledge'], ['U', 'Undo'], ['Shift+E', 'Clear this one and everything below']] },
  { name: 'On a message', keys: [['↑ ↓', 'Move between messages'], ['R', 'Reply in thread'], ['E', 'React'], ['S', 'Save for later'], ['P', 'Pin'], ['D', 'Mark as a decision'], ['V', 'Move or split'], ['M', 'Mark unread from here']] },
  { name: 'Lists of channels', keys: [['↑ ↓', 'Move'], ['Enter', 'Open'], ['←', 'On a row with a count: the count, which opens Catch up'], ['Shift+F10', 'Options for the channel']] },
  { name: 'Writing', keys: [['↑', 'Edit your last message, when the box is empty'], [mod + 'B', 'Bold'], [mod + 'I', 'Italic'], ['Shift+Enter', 'New line'], ['@', 'Mention a person or group'], [':', 'Emoji'], ['/', 'Commands']] },
]
export function KeyList() { return <div className="sh-keys">{KEYS.map((g) => <section key={g.name}><h3>{g.name}</h3><dl>{g.keys.map(([k, d]) => <div key={k + d}><dt>{k.split(' ').map((x) => <kbd key={x}>{x}</kbd>)}</dt><dd>{d}</dd></div>)}</dl></section>)}</div> }
function Shortcuts({ onClose }: P) { return <Dialog open onClose={onClose} title="Keyboard shortcuts" width={760}><KeyList /></Dialog> }

function Forward({ onClose, id }: P & { id: ID }) {
  const m = useLoad(async (s) => get().messages[id] ?? (await api.get<Message>('/messages/' + id, undefined, s)), [id]); const author = useUser(m.data?.userId); const [q, setQ] = useState(''); const [to, setTo] = useState<ID | null>(null); const [note, setNote] = useState(''); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const list = useMemo(() => { const s = get(), rec = useNav.getState().recent; const l = Object.values(s.channels).filter((c) => c.canPost && !c.archivedAt); const near = (c: MyChannel) => { const i = rec.indexOf(c.id); return i < 0 ? 0 : 60 - i }; return q.trim() ? rank(q, l, (c) => [channelTitle(c, s), c.slug], near, 8) : l.sort((a, b) => near(b) - near(a)).slice(0, 8) }, [q])
  const from = m.data && get().channels[m.data.channelId]; const dest = to ? get().channels[to] : null; const leak = from && dest && (from.kind === 'private' || !from.teamId) && dest.kind === 'public'
  const send = async () => { if (!to) return; setBusy(true); setErr(''); try { await api.post(`/messages/${id}/forward`, { channelId: to, comment: note.trim() }); onClose(); toast(`Forwarded to ${channelTitle(get().channels[to])}.`, { action: { label: 'Open', run: () => goChannel(to) } }) } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  return <Dialog open onClose={onClose} title="Forward message" onSubmit={() => void send()} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!to}>Forward</Button></>}>
    <Load from={m} lines={2}>{(d) => <div className="sh-quote"><b>{displayName(author)}</b><Suspense><Markdown text={d.body} /></Suspense></div>}</Load>
    <Field label="To">{(a) => <Input {...a} type="search" autoFocus placeholder="Channel or person" value={q} onChange={(e) => { setQ(e.target.value); setTo(null) }} />}</Field>
    <div role="radiogroup" aria-label="Forward to">{list.map((c) => <button key={c.id} type="button" role="radio" aria-checked={to === c.id} className={cx('sh-pick', to === c.id && 'on')} onClick={() => setTo(c.id)}><span className="sh-pick-icon">{c.kind === 'private' ? <Lock size={16} /> : c.teamId ? <Hash size={17} /> : <Users size={16} />}</span><span className="grow truncate">{channelTitle(c)}</span>{to === c.id && '✓'}</button>)}{!list.length && <p className="side-none">No channel you can post in matches.</p>}</div>
    {leak && <p className="small sh-warn-text" role="status">This message is from a private conversation. Everyone in {channelTitle(dest!)} will be able to read it.</p>}
    <Field label="Comment">{(a) => <TextArea {...a} rows={2} value={note} onChange={(e) => setNote(e.target.value)} />}</Field><Err>{err}</Err>
  </Dialog>
}

interface Revision { id: ID; body: string; action: 'edit' | 'delete'; actorId: ID | null; createdAt: string }
function Revisions({ onClose, id }: P & { id: ID }) {
  const l = useLoad((s) => api.get<List<Revision>>(`/messages/${id}/revisions`, undefined, s), [id]); const now = useStore((s) => s.messages[id])
  return <Dialog open onClose={onClose} title="Edit history" width={600}><Load from={l} lines={4}>{(d) => <div className="sh-revs">{now && !now.deletedAt && <article><h3>Now</h3><Suspense><Markdown text={now.body} /></Suspense></article>}{d.items.map((r) => <article key={r.id}><h3>{r.action === 'delete' ? 'Deleted' : 'Replaced'} {dayTime(r.createdAt).replace(/^(Today|Yesterday)/, (x) => x.toLowerCase())}</h3><Suspense><Markdown text={r.body} /></Suspense></article>)}{!d.items.length && <p className="muted">This message has not been edited.</p>}</div>}</Load></Dialog>
}

function Summary({ onClose, channelId, rootId }: P & { channelId?: ID; rootId?: ID }) {
  const ai = useStore((s) => !!s.settings?.aiEnabled); const c = useStore((s) => (channelId ? s.channels[channelId] : undefined)); const since = useMemo(() => (c?.unread ? c.lastReadSeq : undefined), []) // eslint-disable-line react-hooks/exhaustive-deps
  const l = useLoad((_) => (ai ? api.post<{ text: string; messageIds: ID[] }>('/ai/summarize', rootId ? { rootId } : { channelId, ...(since !== undefined ? { sinceSeq: since } : {}) }) : Promise.reject(new Error('Summaries are turned off on this server.'))), [rootId, channelId])
  return <Dialog open onClose={onClose} title={rootId ? 'Thread summary' : `Summary of ${c ? channelTitle(c) : 'this channel'}`} width={620}>
    {!l.data && !l.error && <p className="row muted" role="status"><Spinner />Reading the messages.</p>}{l.error && <Empty title="No summary" action={ai && <Button onClick={l.reload}>Try again</Button>}>{l.error}</Empty>}
    {l.data && <><Suspense><Markdown text={l.data.text} /></Suspense>{l.data.messageIds.length > 0 && <div><h3 className="sh-subh">Based on</h3><ul className="sh-sources">{l.data.messageIds.slice(0, 12).map((id, i) => <li key={id}><button className="sh-linkish" onClick={() => { onClose(); openPanel(null); go('/m/' + id) }}>Message {i + 1}</button></li>)}</ul></div>}<p className="small muted">Written by a language model from messages you can read. Check the sources before you act on it.</p></>}
  </Dialog>
}
