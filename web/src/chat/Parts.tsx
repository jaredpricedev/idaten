// The pieces under a message's text.
import { Check, CircleCheck, CornerUpRight, Eye, Flame, Phone, SmilePlus, Stamp, ListChecks, Milestone } from 'lucide-react'
import { Component, Suspense, lazy, useEffect, useState, type ComponentType, type ReactNode } from 'react'
import { api, Failure } from '@/api/client'
import type { Attachment, ChannelMember, Message, MessageProps } from '@/api/types'
import { Emoji } from '@/lib/emoji'
import { useReactionRipple } from '@/ui/UltraMotion'
import { Markdown, appPath, plainText } from '@/lib/markdown'
import { clock, full, stamp } from '@/lib/time'
import { allReplies, newReplies } from '@/state/changes'
import { openDialog, openPanel } from '@/state/panel'
import { go } from '@/shell/nav'
import { displayName, get, need, putMessages, useMe, useShared, useStore } from '@/state/store'
import { Avatar, Button, Popover, Spinner, Tip, cx } from '@/ui'
import { acknowledge, openThread, startCall, toggleReaction, useMemberCount } from './actions'

/** Another area's part. If it fails to load or breaks, the message stays readable. */
class Quiet extends Component<{ children: ReactNode }, { bad: boolean }> { state = { bad: false }; static getDerivedStateFromError() { return { bad: true } } componentDidCatch(e: Error) { console.error(e) } render() { return this.state.bad ? null : this.props.children } }
const other = (load: () => Promise<Record<string, unknown>>, name: string) => lazy(async () => { const m = await load(); return { default: (m[name] ?? (() => null)) as ComponentType<Record<string, unknown>> } })
const JiraCards = other(() => import('@/work') as Promise<Record<string, unknown>>, 'JiraCards')
const PageCard = other(() => import('@/pages') as Promise<Record<string, unknown>>, 'PageCard')
const Slot = ({ children }: { children: ReactNode }) => <Quiet><Suspense fallback={null}>{children}</Suspense></Quiet>

export function Cards({ m }: { m: Message }) {
  const p = m.props as MessageProps & { suggestPlaybookId?: string }
  return <>
    {!!p.jiraKeys?.length && <Slot><JiraCards keys={p.jiraKeys} /></Slot>}
    {p.pageId && <Slot><PageCard pageId={p.pageId} /></Slot>}
    {p.upgradeId && !m.rootId && <Button small onClick={() => go('/work/upgrades/' + p.upgradeId)}><Milestone size={15} aria-hidden />Open upgrade</Button>}
    {p.upgradeId && p.upgradeStep && <Button small onClick={() => openDialog({ kind: 'run-start', upgradeId: p.upgradeId, step: p.upgradeStep })}><ListChecks size={15} aria-hidden />Start the playbook</Button>}
    {p.runId && <Button small onClick={() => openPanel({ kind: 'run', runId: p.runId! })}><ListChecks size={15} aria-hidden />Open run</Button>}
    {p.suggestPlaybookId && <Button small onClick={() => openDialog({ kind: 'run-start', playbookId: p.suggestPlaybookId, messageId: m.rootId ?? m.id })}><ListChecks size={15} aria-hidden />Start this run</Button>}
  </>
}
/** What settled something carries a word for it, and who said so. */
export function MarkTag({ m }: { m: Message }) {
  const k = m.props.mark, who = useStore((s) => (k ? displayName(s.users[k.by]) : '')); if (!k) return null
  const by = `Marked by ${who}, ${full(k.at)}`
  if (k.kind === 'answer') return <span className="msg-mark good" title={by}><CircleCheck size={14} aria-hidden />Answer</span>
  return k.ended ? <span className="msg-mark" title={`No longer stands since ${full(k.ended)}. ${by}`}><Stamp size={14} aria-hidden />Earlier decision</span> : <span className="msg-mark firm" title={by}><Stamp size={14} aria-hidden />Decision</span>
}
export function MovedTag({ m }: { m: Message }) {
  const v = m.props.moved, from = useStore((s) => (v?.channelId ? s.channels[v.channelId]?.name : undefined)), who = useStore((s) => (v ? displayName(s.users[v.by]) : '')); if (!v) return null
  const by = `Moved by ${who}, ${full(v.at)}`
  if (v.rootId) return <button type="button" className="msg-mark link" title={by} onClick={() => go('/m/' + v.rootId)}><CornerUpRight size={14} aria-hidden />Split from another conversation</button>
  return <span className="msg-mark" title={by}><CornerUpRight size={14} aria-hidden />Moved here{from ? ` from ${from}` : ''}</span>
}
/** On a question: that it has an answer, and its first line. The page brings that line when the reply is not loaded here. */
export function Answered({ m }: { m: Message }) {
  const id = m.props.answered, a = useStore((s) => (id ? s.messages[id] : undefined)), said = useStore((s) => (id && !a && s.answers[m.id]?.id === id ? s.answers[m.id] : undefined))
  const by = a?.userId ?? said?.userId, who = useStore((s) => a?.props.overrideName || (by ? displayName(s.users[by]) : '')); useEffect(() => need([said?.userId]), [said?.userId]); if (!id) return null
  const text = a ? (a.deletedAt ? '' : plainText(a.body).trim().split('\n')[0] || (a.files.length ? 'a file' : '')) : said ? said.text || 'a file' : ''
  return <button type="button" className="answered" onClick={() => openThread(m, id)}><CircleCheck size={15} aria-hidden /><strong>Answered</strong>{text && <span className="truncate">{who}: {text}</span>}</button>
}
export function CallNote({ m }: { m: Message }) {
  const mine = useStore((s) => s.myCall === m.channelId), live = useStore((s) => !!m.props.callId && s.channels[m.channelId]?.liveCallId === m.props.callId); const { endedAt, durationSeconds: d } = m.props as { endedAt?: string; durationSeconds?: number }
  return <div className="msg-call"><Phone size={18} aria-hidden /><div className="grow"><strong>{live ? 'Call in progress' : 'Call ended'}</strong>{endedAt && d !== undefined && <div className="muted small num">Lasted {d < 60 ? `${d} s` : d < 3600 ? `${Math.round(d / 60)} min` : `${Math.floor(d / 3600)} h ${Math.round((d % 3600) / 60)} min`}</div>}</div>{live && (mine ? <span className="muted small">You are in it</span> : <Button small kind="primary" onClick={() => void startCall(m.channelId)}>Join</Button>)}</div>
}

const NAMED: Record<string, string> = { good: 'var(--ok)', warning: 'var(--warn)', danger: 'var(--danger)' }
const edge = (c?: string) => (c && (NAMED[c] ?? (/^#?([0-9a-f]{3}|[0-9a-f]{6})$/i.test(c) ? (c[0] === '#' ? c : '#' + c) : ''))) || 'var(--line-strong)'
const Go = ({ href, children }: { href?: string; children: ReactNode }) => (href && /^(https?:\/\/|\/)/.test(href) ? (appPath(href) ? <Markdown className="att-in" text={`[${String(children).replace(/[[\]\\]/g, '\\$&')}](${href.replace(/[()\s]/g, encodeURIComponent)})`} /> : <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>) : <>{children}</>)
export function Attachments({ list }: { list: Attachment[] }) {
  return <div className="atts">{list.map((a, i) => <div key={i} className="att-wrap">{a.pretext && <Markdown text={a.pretext} />}
    <div className="att" style={{ borderLeftColor: edge(a.color) }}>
      {a.author_name && <div className="att-author"><Go href={a.author_link}>{a.author_name}</Go></div>}
      {a.title && <div className="att-title"><Go href={a.title_link}>{a.title}</Go></div>}
      {a.text ? <Markdown text={a.text} /> : !a.title && !a.fields?.length && a.fallback ? <p>{a.fallback}</p> : null}
      {!!a.fields?.length && <dl className="att-fields">{a.fields.map((f, n) => <div key={n} className={cx(!f.short && 'wide')}><dt>{f.title}</dt><dd><Markdown text={String(f.value ?? '')} /></dd></div>)}</dl>}
      {a.image_url && (appPath(a.image_url) || a.image_url.startsWith('/api/v1/') ? <img className="att-img" src={a.image_url} alt={a.title || a.fallback || 'Attached picture'} loading="lazy" /> : <a href={/^https?:/.test(a.image_url) ? a.image_url : undefined} target="_blank" rel="noopener noreferrer">Open picture</a>)}
      {a.footer && <div className="att-foot">{!a.title && a.title_link ? <Go href={a.title_link}>{a.footer}</Go> : a.footer}</div>}
    </div></div>)}</div>
}
export function Previews({ list }: { list: NonNullable<MessageProps['previews']> }) {
  return <div className="atts">{list.filter((p) => /^https?:/.test(p.url) && (p.title || p.description)).map((p) => <a key={p.url} className="att preview" href={p.url} target="_blank" rel="noopener noreferrer"><span className="att-author">{p.site || new URL(p.url).hostname}</span><span className="att-title">{p.title}</span>{p.description && <span className="muted preview-text">{p.description}</span>}</a>)}</div>
}

const nameList = (l: string[]) => (l.length < 2 ? l[0] : l.slice(0, -1).join(', ') + ' and ' + l.at(-1))
export function Reactions({ m, pick }: { m: Message; pick: (el: HTMLElement) => void }) {
  const me = useMe().id
  const group = useReactionRipple(m.reactions)
  if (!m.reactions.length) return null
  return <div ref={group} className="reacts" role="group" aria-label="Reactions">{m.reactions.map((r) => { const mine = r.userIds.includes(me)
    return <Tip key={r.emoji} text={<Who ids={r.userIds} emoji={r.emoji} />}><button type="button" className="react" aria-pressed={mine} aria-label={`${r.emoji.replaceAll('_', ' ')}, ${r.userIds.length}${mine ? ', including you' : ''}`} onClick={() => toggleReaction(m.id, r.emoji)}><Emoji name={r.emoji} size={16} /><span className="num" aria-hidden>{r.userIds.length}</span></button></Tip> })}
    <button type="button" className="react add" aria-label="Add a reaction" onClick={(e) => pick(e.currentTarget)}><SmilePlus size={16} aria-hidden /></button></div>
}
function Who({ ids, emoji }: { ids: string[]; emoji: string }) {
  useEffect(() => need(ids.slice(0, 12)), [ids]); const me = get().me!.id
  const names = useShared((s) => [...ids].sort((a, b) => Number(b === me) - Number(a === me)).slice(0, 12).map((i) => (i === me ? 'You' : displayName(s.users[i]))))
  return <span className="who"><Emoji name={emoji} size={26} /><span>{nameList(ids.length > 12 ? [...names, `${ids.length - 12} more`] : names)} reacted with :{emoji}:</span></span>
}

/** How many replies there are, and how many of them I have not read. */
export function Replies({ m, open }: { m: Message; open: (keys: boolean) => void }) {
  const fresh = useStore((s) => s.newReplies[m.id]?.count ?? 0), all = Math.max(m.replyCount, fresh)
  const people = useShared((s) => m.repliers.slice(0, 4).map((i) => s.users[i]))
  if (!m.replyCount) return null
  return <button type="button" className="replies" data-new={fresh ? '' : undefined} onClick={(e) => open(e.detail === 0)}><span className="replies-who">{people.map((u, i) => <Avatar key={u?.id ?? i} user={u} size={22} />)}</span>
    <strong className="num">{fresh ? newReplies(fresh) : allReplies(all)}</strong>{fresh > 0 && fresh < all && <span className="muted num">{all} in all</span>}{m.lastReplyAt && <span className="replies-last muted num">Last {stamp(m.lastReplyAt)}</span>}</button>
}

/** Do I owe this acknowledgement? The catch-up list knows; the text covers the moment before it reloads. */
export const useOwed = (m: Message) => useStore((s) => m.ackRequested && !m.deletedAt && m.userId !== s.me!.id && !m.acks.some((a) => a.userId === s.me!.id) && (!!s.catchUp?.items.some((i) => i.type === 'ack' && i.message.id === m.id) || ['dm', 'group'].includes(s.channels[m.channelId]?.kind ?? '') || new RegExp(`@(${s.me!.username.replace(/[.\\]/g, '\\$&')}|channel|all|here)(?![\\w-])`, 'i').test(m.body)))
export function Ack({ m }: { m: Message }) {
  const me = useMe().id; const mine = m.acks.find((a) => a.userId === me), author = m.userId === me
  const [sending, setSending] = useState(false)
  return <div className="ack">{!author && !mine && <Button small kind="primary" busy={sending} onClick={() => { setSending(true); void acknowledge(m).finally(() => setSending(false)) }}>{!sending && <Check size={15} aria-hidden />}Acknowledge</Button>}
    {mine && <span className="ack-done num" title={full(mine.at)}><Check size={15} aria-hidden />You acknowledged at {clock(mine.at)}</span>}
    {(author || m.acks.length > 0) && <Popover className="roster" trigger={<button type="button" className="link-btn">{m.acks.length ? `${m.acks.length} acknowledged` : 'Nobody has acknowledged yet'}</button>}><Roster m={m} /></Popover>}
    {m.persistent && !mine && <span className="muted small">Repeats until acknowledged</span>}</div>
}
function Roster({ m }: { m: Message }) {
  const [all, setAll] = useState<ChannelMember[]>(), total = useMemberCount(m.channelId); const users = useStore((s) => s.users)
  useEffect(() => { need(m.acks.map((a) => a.userId)); let live = true; api.get<{ items: ChannelMember[] }>(`/channels/${m.channelId}/members`, { limit: 200 }).then((r) => live && setAll(r.items)).catch(() => live && setAll([])); return () => { live = false } }, [m.channelId, m.acks])
  const done = new Set([m.userId, ...m.acks.map((a) => a.userId)]); const waiting = all?.filter((x) => !done.has(x.user.id) && x.user.kind === 'person')
  return <div className="roster-in"><div className="menu-label">Acknowledged</div>{m.acks.map((a) => <div key={a.userId} className="roster-row"><Avatar user={users[a.userId]} size={22} /><span className="grow truncate">{displayName(users[a.userId])}</span><span className="muted num">{stamp(a.at)}</span></div>)}{!m.acks.length && <p className="muted small">Nobody yet.</p>}
    <div className="menu-label">Others in this channel</div>{!waiting ? <Spinner size={16} /> : waiting.slice(0, 60).map((x) => <div key={x.user.id} className="roster-row"><Avatar user={x.user} size={22} /><span className="grow truncate">{displayName(x.user)}</span></div>)}{waiting && !waiting.length && <p className="muted small">Everyone has acknowledged.</p>}{(total ?? 0) > 200 && <p className="muted small">The first 200 members are shown.</p>}</div>
}

const span = (s: number) => (s < 60 ? `${s} second${s === 1 ? '' : 's'}` : s < 3600 ? `${Math.round(s / 60)} minute${s < 90 ? '' : 's'}` : `${Math.round(s / 3600)} hour${s < 5400 ? '' : 's'}`)
/** Closed until the reader opens it; then it is theirs for a limited time. */
export function Sealed({ m }: { m: Message }) {
  const [busy, setBusy] = useState(false), [error, setError] = useState('')
  if (m.expiresAt && +new Date(m.expiresAt) <= Date.now()) return <p className="tomb"><Flame size={15} aria-hidden />This message has burned.</p>
  const open = async () => { setBusy(true); setError(''); try { putMessages([await api.post<Message>(`/messages/${m.id}/reveal`)]) } catch (e) { if ((e as Failure).status === 410) putMessages([{ ...m, expiresAt: new Date(0).toISOString() }]); else setError((e as Error).message) } setBusy(false) }
  return <div className="sealed"><Flame size={18} aria-hidden /><span className="grow">Opens once, for {span(m.burnSeconds!)}.</span><Button small busy={busy} onClick={() => void open()}><Eye size={15} aria-hidden />Open</Button>{error && <span role="alert" className="error">{error}</span>}</div>
}
export function Burning({ m }: { m: Message }) {
  const mine = m.userId === get().me!.id; const end = +new Date(m.expiresAt!); const left = Math.max(0, Math.ceil((end - Date.now()) / 1000)); const [, tick] = useState(0)
  useEffect(() => { if (mine) return; const t = setInterval(() => { if (Date.now() >= end) putMessages([{ ...m, body: '', files: [], props: {}, burned: true }]); else tick((n) => n + 1) }, 500); return () => clearInterval(t) }, [m, end, mine])
  if (mine) return <p className="burn-note"><Flame size={14} aria-hidden />Each reader has {span(m.burnSeconds!)} after opening it.</p>
  return <p className="burn-note num" role="timer"><Flame size={14} aria-hidden />Burns in {left < 60 ? `${left} s` : `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`}<span className="burn-bar"><span style={{ width: `${Math.min(100, (left / m.burnSeconds!) * 100)}%` }} /></span></p>
}
