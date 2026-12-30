import { Archive, Bell, BellOff, Bookmark, CheckCheck, EllipsisVertical, FileText, Files, Hash, Link2, ListChecks, Lock, LogOut, Phone, Pin, Search, Settings2, Sparkles, SquareKanban, Stamp, UserPlus, Users } from 'lucide-react'
import { useEffect, useState } from 'react'
import { navigate } from 'wouter/use-browser-location'
import { api } from '@/api/client'
import type { Bookmark as Mark, ID, MyChannel, PublicSettings } from '@/api/types'
import { Emoji } from '@/lib/emoji'
import { Markdown, appPath, copyText } from '@/lib/markdown'
import { openDialog, openPanel, usePanel } from '@/state/panel'
import { on } from '@/state/socket'
import { channelTitle, useStore } from '@/state/store'
import { leaveChannel, markChannelRead, setMine } from '@/shell/actions'
import { Avatar, Button, Dialog, Field, IconButton, Input, Menu, ask, toast, type MenuEntry } from '@/ui'
import { park } from '@/shell/personal'
import { History, NotebookPen, PauseCircle } from 'lucide-react'
import { Landscape } from '@/ui/Landscape'
import { fail, heldUnread, startCall, useMemberCount } from './actions'

export function Marking({ value, settings }: { value: string; settings: PublicSettings | null }) {
  const m = value ? settings?.classification.markings.find((x) => x.key === value) : undefined; if (!value) return null
  return <div className="marking" role="note" aria-label={`Marking: ${m?.label ?? value}`} style={m ? { background: m.background, color: m.color } : undefined}>{m?.label ?? value}</div>
}

export function Header({ channel: c, onBookmark }: { channel: MyChannel; onBookmark: () => void }) {
  const title = useStore((s) => channelTitle(c, s)), dm = c.kind === 'dm', direct = dm || c.kind === 'group', n = useMemberCount(c.id), settings = useStore((s) => s.settings), panel = usePanel((s) => (s.panel?.kind === 'channel' && s.panel.channelId === c.id ? (s.panel.tab ?? 'about') : null))
  const peer = useStore((s) => (dm ? s.users[c.memberIds.find((i) => i !== s.me!.id) ?? s.me!.id] : undefined))
  const show = (tab: 'about' | 'members' | 'pins' | 'decisions' | 'files' | 'notifications' | 'integrations' | 'jira') => openPanel(panel === tab ? null : { kind: 'channel', channelId: c.id, tab })
  const search = () => navigate('/search?q=' + encodeURIComponent(direct ? (peer ? `in:@${peer.username} ` : '') : `in:${c.slug} `)), pages = () => navigate(`/c/${c.id}/pages`)
  const member = !!c.role, live = !!c.liveCallId, inIt = useStore((s) => s.myCall === c.id), calls = settings?.callsEnabled && member && !c.archivedAt
  const archive = async () => { if (!(await ask({ title: `Archive ${c.name}?`, body: 'Nobody can post until it is unarchived. Messages stay searchable.', action: 'Archive channel', danger: true }))) return; try { await api.post(`/channels/${c.id}/archive`) } catch (e) { fail(e) } }
  const items: (MenuEntry | 'sep')[] = [
    { label: 'Channel details', icon: <Settings2 size={16} />, onSelect: () => show('about') }, { label: 'Members', icon: <Users size={16} />, onSelect: () => show('members') }, { label: 'Pinned messages', icon: <Pin size={16} />, onSelect: () => show('pins') }, { label: 'Decisions', icon: <Stamp size={16} />, onSelect: () => show('decisions') }, { label: 'Files', icon: <Files size={16} />, onSelect: () => show('files') },
    { label: 'Pages', icon: <FileText size={16} />, onSelect: pages }, { label: 'Search in this channel', icon: <Search size={16} />, onSelect: search }, 'sep',
    { label: 'Park conversation', icon: <PauseCircle size={16} />, hidden: !member, onSelect: () => void park(c.id) },
    { label: 'Incident replay', icon: <History size={16} />, hidden: !member || !c.teamId, onSelect: () => navigate('/work/replay?channel=' + c.id) },
    { label: 'Shift handover', icon: <NotebookPen size={16} />, hidden: !member || !c.teamId, onSelect: () => navigate('/work/handover?channel=' + c.id) }, 'sep',
    { label: 'Mark as read', icon: <CheckCheck size={16} />, hidden: !member, onSelect: () => { heldUnread.delete(c.id); void markChannelRead(c.id) } }, { label: 'Summarize unread messages', icon: <Sparkles size={16} />, hidden: !settings?.aiEnabled, onSelect: () => setTimeout(() => openDialog({ kind: 'summary', channelId: c.id })) },
    { label: c.muted ? 'Unmute' : 'Mute', icon: c.muted ? <Bell size={16} /> : <BellOff size={16} />, hidden: !member, onSelect: () => void setMine(c.id, { muted: !c.muted }) }, { label: 'Notifications', icon: <Bell size={16} />, hidden: !member, onSelect: () => show('notifications') },
    { label: 'Copy link', icon: <Link2 size={16} />, onSelect: () => void copyText(`${location.origin}/c/${c.id}`).then((ok) => ok && toast('Link copied.')) }, 'sep',
    { label: 'Add people', icon: <UserPlus size={16} />, hidden: direct || !member || !!c.archivedAt || !(c.canManage || c.kind === 'public'), onSelect: () => setTimeout(() => openDialog({ kind: 'invite', channelId: c.id })) }, { label: 'Add a bookmark', icon: <Bookmark size={16} />, hidden: !c.canPost, onSelect: () => setTimeout(onBookmark) },
    { label: 'Start a run', icon: <ListChecks size={16} />, hidden: direct || !member, onSelect: () => setTimeout(() => openDialog({ kind: 'run-start' })) }, { label: 'Integrations', icon: <Settings2 size={16} />, hidden: direct || !c.canManage, onSelect: () => show('integrations') }, { label: 'Jira updates', icon: <SquareKanban size={16} />, hidden: direct || !settings?.jiraEnabled, onSelect: () => show('jira') },
    ...(!direct && member ? ['sep' as const, { label: 'Leave channel', icon: <LogOut size={16} />, hidden: c.slug === 'general', onSelect: () => void leaveChannel(c.id).then((ok) => ok && navigate('/')) }, { label: 'Archive channel', icon: <Archive size={16} />, danger: true, hidden: !c.canManage || !!c.archivedAt || c.slug === 'general', onSelect: () => void archive() }] : []),
  ]
  return <header className="view-head ch-head">
    <div className="ch-title"><button type="button" className="ch-name" onClick={() => (peer ? openPanel({ kind: 'user', userId: peer.id }) : show('about'))} aria-label={`${title}, details`}>{peer ? <Avatar user={peer} size={26} presence={peer.presence} /> : c.kind === 'group' ? <Users size={18} aria-hidden /> : c.kind === 'private' ? <Lock size={17} aria-label="Private" /> : <Hash size={18} aria-hidden />}<h1 className="truncate">{title}</h1></button>
      {c.archivedAt ? <span className="pill">Archived</span> : null}{(c.sharedTeamIds ?? []).length > 0 && <button type="button" className="ch-shared" title="More than one team has this channel" onClick={() => show('about')}>Shared</button>}
      {peer?.statusText || peer?.statusEmoji ? <span className="ch-topic muted truncate">{peer.statusEmoji && <Emoji name={peer.statusEmoji} size={14} />} {peer.statusText}</span> : (c.header || c.purpose) && <div className="ch-topic"><Markdown compact text={(c.header || c.purpose).split('\n')[0]} /></div>}</div>
    {!direct && <Landscape place={c.id} />}
    {calls && !(live && inIt) && (live ? <Button small kind="primary" onClick={() => void startCall(c.id)}><Phone size={15} aria-hidden />Join call</Button> : <IconButton label="Start a call" side="bottom" onClick={() => void startCall(c.id)}><Phone size={18} /></IconButton>)}
    <span className="ch-more"><IconButton label="Pages" side="bottom" onClick={pages}><FileText size={18} /></IconButton><IconButton label="Pinned messages" side="bottom" aria-pressed={panel === 'pins'} onClick={() => show('pins')}><Pin size={18} /></IconButton><IconButton label="Search in this channel" side="bottom" onClick={search}><Search size={18} /></IconButton></span>
    {!dm && <button type="button" className="ch-members num" aria-pressed={panel === 'members'} onClick={() => show('members')} aria-label={n === undefined ? 'Members' : `${n} members`} title="Members"><Users size={17} aria-hidden />{n?.toLocaleString()}</button>}
    <Menu align="end" trigger={<button type="button" className="icon-btn" aria-label="Channel menu"><EllipsisVertical size={18} /></button>} items={items} />
  </header>
}

export function Bookmarks({ channel: c, adding, setAdding }: { channel: MyChannel; adding: boolean; setAdding: (v: boolean) => void }) {
  const [list, setList] = useState<Mark[]>([]), [edit, setEdit] = useState<Mark | null>(null)
  useEffect(() => { let live = true; const load = () => api.get<{ items: Mark[] }>(`/channels/${c.id}/bookmarks`).then((r) => live && setList(r.items)).catch(() => {}); void load(); const off = on('bookmarks.changed', (d: { channelId: ID }) => { if (d.channelId === c.id) void load() }); return () => { live = false; off() } }, [c.id])
  const drop = async (b: Mark) => { if (!(await ask({ title: `Remove “${b.title}”?`, body: 'It is removed from this channel for everyone.', action: 'Remove bookmark', danger: true }))) return; try { await api.del('/bookmarks/' + b.id); setList((l) => l.filter((x) => x.id !== b.id)) } catch (e) { fail(e) } }
  return <>
    {list.length > 0 && <nav className="marks" aria-label="Bookmarks">{[...list].sort((a, b) => a.position - b.position).map((b) => { const href = b.fileId ? '/api/v1/files/' + b.fileId : b.url, inside = appPath(href)
      return <span key={b.id} className="marks-one"><a href={href} {...(inside ? { onClick: (e) => { if (!e.ctrlKey && !e.metaKey) { e.preventDefault(); navigate(inside) } } } : { target: '_blank', rel: 'noopener noreferrer' })}>{b.emoji ? <Emoji name={b.emoji} size={14} /> : <Link2 size={14} aria-hidden />}<span className="truncate">{b.title}</span></a>
        {c.canPost && <Menu trigger={<button type="button" className="icon-btn marks-menu" aria-label={`Change ${b.title}`}><EllipsisVertical size={13} /></button>} items={[{ label: 'Edit', onSelect: () => setTimeout(() => setEdit(b)) }, { label: 'Copy link', onSelect: () => void copyText(new URL(href, location.href).href).then((ok) => ok && toast('Link copied.')) }, { label: 'Remove', danger: true, onSelect: () => setTimeout(() => void drop(b)) }]} />}</span> })}</nav>}
    {(adding || edit) && <BookmarkForm channelId={c.id} mark={edit} onClose={() => { setAdding(false); setEdit(null) }} />}
  </>
}
function BookmarkForm({ channelId, mark, onClose }: { channelId: ID; mark: Mark | null; onClose: () => void }) {
  const [title, setTitle] = useState(mark?.title ?? ''), [url, setUrl] = useState(mark?.url ?? ''), [busy, setBusy] = useState(false), [error, setError] = useState('')
  const save = async () => { setBusy(true); setError(''); const raw = url.trim(), link = raw.startsWith('/') ? location.origin + raw : /^(https?:\/\/|mailto:)/i.test(raw) ? raw : 'https://' + raw; const body = { title: title.trim() || link.replace(/^https?:\/\//, ''), ...(mark?.fileId ? {} : { url: link }) }; try { await (mark ? api.patch('/bookmarks/' + mark.id, body) : api.post(`/channels/${channelId}/bookmarks`, body)); onClose() } catch (e) { setError((e as Error).message); setBusy(false) } }
  return <Dialog open onClose={onClose} title={mark ? 'Edit bookmark' : 'Add a bookmark'} width={440} onSubmit={() => void save()} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" busy={busy} disabled={!mark?.fileId && !url.trim()}>{mark ? 'Save' : 'Add bookmark'}</Button></>}>
    {!mark?.fileId && <Field label="Link" error={error}>{(a) => <Input {...a} autoFocus value={url} placeholder="https://" onChange={(e) => setUrl(e.target.value)} />}</Field>}<Field label="Name" hint="Shown in the bar above the messages.">{(a) => <Input {...a} value={title} maxLength={64} onChange={(e) => setTitle(e.target.value)} />}</Field></Dialog>
}
