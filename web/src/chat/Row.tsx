// One message, in the channel or in a thread.
import { Bookmark, CornerDownRight, Ellipsis, MessageSquareReply, Pin, Siren, SmilePlus, TriangleAlert } from 'lucide-react'
import { createContext, memo, useContext, useRef, useState, type FocusEvent, type KeyboardEvent, type PointerEvent } from 'react'
import type { ID, Message } from '@/api/types'
import { Emoji, recentEmoji } from '@/lib/emoji'
import { Markdown, plainText } from '@/lib/markdown'
import { clock, daysAgo, dayName, full } from '@/lib/time'
import { openDialog, openPanel } from '@/state/panel'
import { discardFailed, displayName, faceOf, retrySend, useStore, type LocalMessage } from '@/state/store'
import { Avatar, Button, IconButton, cx } from '@/ui'
import { AlertBar } from './AlertBar'
import { Files } from './Files'
import { Ack, Answered, Attachments, Burning, CallNote, Cards, MarkTag, MovedTag, Previews, Reactions, Replies, Sealed, useOwed } from './Parts'
import { ReadBy } from './Receipts'
import { EditBox } from './EditBox'
import { useSeen } from './Changed'
import { isWaiting, openReplies, openThread, toggleReaction, toggleSaved } from './actions'

export interface Host { place: 'channel' | 'thread'; touchMenu: boolean; pick(id: ID, el: HTMLElement): void; edit(id: ID | null): void; menu(id: ID, el: HTMLElement): void }
export const HostCtx = createContext<Host>(null!)

const GAP = 5 * 60000
const quiet = (m?: Message) => m?.kind === 'system'
/** Does this message continue the one above it, and does it start a new day? */
export function follows(a: Message | undefined, b: Message): { same: boolean; day: boolean } {
  const day = !a || new Date(a.createdAt).toDateString() !== new Date(b.createdAt).toDateString()
  return { day, same: !day && !!a && a.userId === b.userId && a.kind === b.kind && !quiet(b) && !a.deletedAt && !b.priority && !b.ackRequested && (a.props.overrideName ?? '') === (b.props.overrideName ?? '') && !!a.props.broadcast === !!b.props.broadcast && !b.props.broadcast && +new Date(b.createdAt) - +new Date(a.createdAt) < GAP }
}
const codes = new WeakMap<Message, { above?: Message; code: number }>() // asked for every row on every store change
const codeOf = (a: Message | undefined, b: Message | undefined) => { if (!b) return 0; const c = codes.get(b); if (c && c.above === a) return c.code; const f = follows(a, b), code = (f.same ? 1 : 0) + (f.day ? 2 : 0); codes.set(b, { above: a, code }); return code }
const LINES = 30
/** Rough height from the text alone, so a long message is folded before it is drawn and nothing jumps. */
export const isLong = (t: string) => t.length > LINES * 40 && t.split('\n').reduce((n, l) => n + 1 + Math.floor(l.length / 110), 0) > LINES

function Time({ m, short }: { m: LocalMessage; short?: boolean }) {
  if (m.pending) return <span className="msg-time sending">Sending</span>
  return <a className="msg-time num" href={'/m/' + m.id} title={full(m.createdAt)} onClick={(e) => e.preventDefault()} tabIndex={-1}>{short ? clock(m.createdAt).replace(/\s?[AP]M$/i, '') : clock(m.createdAt)}</a>
}
const dayAndMonth = new Intl.DateTimeFormat([], { month: 'long', day: 'numeric' })
export function DayLine({ at }: { at: string }) { const n = daysAgo(at); return <div className="day" role="separator" aria-label={dayName(at)}><span>{dayName(at)}{n < 2 && n >= 0 && <span className="day-date"> {dayAndMonth.format(new Date(at))}</span>}</span></div> }

export const MessageItem = memo(function MessageItem({ id, prev, isNew, editing, reads, highlight }: { id: ID; prev?: ID; isNew?: boolean; editing?: boolean; reads?: boolean; highlight?: boolean }) {
  const m = useStore((s) => s.messages[id]), host = useContext(HostCtx)
  const code = useStore((s) => codeOf(prev ? s.messages[prev] : undefined, s.messages[id]))
  const [hot, setHot] = useState(false)
  if (!m) return <div className="item" data-mid={id} hidden />
  const day = host.place === 'channel' && !!(code & 2), same = !!(code & 1) && !isNew
  const over = (e: PointerEvent) => { if (e.pointerType === 'mouse' && !e.buttons && document.getSelection()?.isCollapsed !== false) setHot(true) }
  const blur = (e: FocusEvent) => { if (!e.currentTarget.contains(e.relatedTarget as Node)) setHot(false) }
  return <div className="item" data-mid={id} data-focus={highlight ? '' : undefined} data-hot={hot ? '' : undefined} onPointerEnter={over} onPointerMove={hot ? undefined : over} onPointerLeave={(e) => { if (!e.currentTarget.querySelector(':focus-visible')) setHot(false) }} onFocus={() => { if (!hot && document.activeElement?.matches(':focus-visible')) setHot(true) }} onBlur={blur}>
    {day && <DayLine at={m.createdAt} />}
    {isNew && <div className="newline" role="separator" aria-label="New messages"><span>New</span></div>}
    {quiet(m) ? <SystemRow m={m} /> : <Row m={m} same={same} reads={!!reads} editing={!!editing} hot={hot} />}
  </div>
})

function SystemRow({ m }: { m: Message }) { return <div className="msg sys" role="article" tabIndex={-1} data-row aria-label={plainText(m.body)}><span className="msg-gutter" /><div className="sys-body"><Markdown text={m.body} /><Time m={m} /></div></div> }

function Row({ m, same, reads, editing, hot }: { m: LocalMessage; same: boolean; reads: boolean; editing: boolean; hot: boolean }) {
  const host = useContext(HostCtx), user = useStore((s) => s.users[m.userId]), owed = useOwed(m)
  const name = m.props.overrideName || displayName(user), gone = !!m.deletedAt || !!m.props.dataRemoved
  const actionable = !editing && !isWaiting(m) && !gone
  const person = () => openPanel({ kind: 'user', userId: m.userId })
  return <article className={cx('msg', same && 'same', m.pending && 'pending', m.failed && 'failed', m.pinnedAt && 'pinned', owed && 'owed')} tabIndex={-1} data-row aria-label={`${name}, ${clock(m.createdAt)}`}>
    <div className="msg-gutter">{same ? <Time m={m} short /> : <button type="button" className="msg-face" onClick={person} tabIndex={-1} aria-hidden><Avatar {...faceOf(m, user)} size={36} /></button>}</div>
    <div className="msg-main">
      {(!same || !!m.pinnedAt || m.saved || !!m.props.mark || !!m.props.moved) && <div className="msg-head">
        {!same && <><button type="button" className="msg-name" onClick={person}>{name}</button>{(user?.kind === 'bot' || m.props.overrideName) && <span className="msg-tag">Bot</span>}{user?.isGuest && <span className="msg-tag">Guest</span>}{user?.statusEmoji && <span title={user.statusText}><Emoji name={user.statusEmoji} size={14} /></span>}<Time m={m} /></>}
        {m.priority && <span className={cx('msg-prio', m.priority)}>{m.priority === 'urgent' ? <Siren size={14} aria-hidden /> : <TriangleAlert size={14} aria-hidden />}{m.priority === 'urgent' ? 'Urgent' : 'Important'}</span>}
        <MarkTag m={m} /><MovedTag m={m} />{m.pinnedAt && <span className="msg-mark"><Pin size={13} aria-hidden />Pinned</span>}{m.saved && <span className="msg-mark"><Bookmark size={13} aria-hidden fill="currentColor" />Saved</span>}
      </div>}
      {m.props.broadcast && m.rootId && host.place === 'channel' && <Context m={m} />}
      {gone ? <p className="tomb">{m.props.dataRemoved ? 'This message was removed by an administrator.' : 'This message was deleted.'}</p>
        : m.burned ? <Sealed m={m} />
        : <>
          {editing ? <EditBox m={m} done={() => host.edit(null)} /> : m.kind === 'call' ? <CallNote m={m} /> : m.body && <Body m={m} />}
          {m.burnSeconds && m.expiresAt && !m.pending && <Burning m={m} />}
          <Files files={m.files} />
          {!!m.props.attachments?.length && <Attachments list={m.props.attachments} />}
          {m.props.alert && <AlertBar m={m} />}
          {!!m.props.previews?.length && <Previews list={m.props.previews} />}
          <Cards m={m} />
          {m.props.mentionsSuppressed && <p className="msg-note">Nobody was notified as a group: this channel has {m.props.mentionsSuppressed.members} people and the limit is {m.props.mentionsSuppressed.limit}.</p>}
          {m.ackRequested && !isWaiting(m) && <Ack m={m} />}
          <Reactions m={m} pick={(el) => host.pick(m.id, el)} />
        </>}
      {!m.rootId && (host.place === 'channel' ? <div className="msg-under"><Replies m={m} open={(keys) => openReplies(m, keys)} /><Answered m={m} /></div> : <Answered m={m} />)}
      {reads && !m.pending && !m.failed && <ReadBy m={m} thread={host.place === 'thread'} />}
      {m.failed && <div className="msg-failed" role="alert"><span>Not sent. {m.failed}</span><Button small onClick={() => retrySend(m.id)}>Try again</Button><Button small kind="quiet" onClick={() => discardFailed(m.id)}>Discard</Button></div>}
    </div>
    {actionable && host.touchMenu && <button type="button" className="icon-btn msg-menu" aria-label="Message actions" aria-haspopup="menu" onClick={(e) => host.menu(m.id, e.currentTarget)}><Ellipsis size={19} aria-hidden /></button>}
    {actionable && !host.touchMenu && hot && <Toolbar m={m} />}
  </article>
}

function Body({ m }: { m: Message }) {
  const long = isLong(m.body); const [open, setOpen] = useState(false)
  return <div className="msg-body"><div className={cx(long && !open && 'folded')} data-src={m.id}><Markdown text={m.body} /></div>
    {long && <button type="button" className="link-btn" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? 'Show less' : 'Show the whole message'}</button>}
    {m.editedAt && <><span className="edited-gap"> </span><EditedMark m={m} /></>}</div>
}
/** The longer words always have their room, so a line of text never breaks differently when they come or go. */
function EditedMark({ m }: { m: Message }) {
  const mine = useStore((s) => m.userId === s.me!.id), history = useStore((s) => !!s.channels[m.channelId]?.canManage) || mine, since = useStore((s) => !!s.edits[m.channelId]?.[m.id]) && !mine
  const el = useRef<HTMLSpanElement>(null); useSeen(el, since ? m : null); const at = `Edited ${full(m.editedAt!)}`
  const words = <span ref={el} className="edited-words"><span data-on={since ? undefined : ''}>edited</span>{!mine && <span className="edited-since" data-on={since ? '' : undefined}>Edited since you read it</span>}</span>
  return history ? <button type="button" className="edited" title={at} onClick={() => openDialog({ kind: 'revisions', messageId: m.id })}>{words}</button> : <span className="edited" title={at}>{words}</span>
}
function Context({ m }: { m: Message }) {
  const root = useStore((s) => s.messages[m.rootId!]), who = useStore((s) => (root ? displayName(s.users[root.userId]) : ''))
  return <button type="button" className="msg-context" onClick={() => openThread(m, m.id)}><CornerDownRight size={14} aria-hidden /><span className="truncate">{root && !root.deletedAt && !root.burnSeconds ? <>Replied to {who}: {plainText(root.body).split('\n')[0] || 'a file'}</> : 'Replied in a thread'}</span></button>
}
function Toolbar({ m }: { m: Message }) {
  const host = useContext(HostCtx); const [recent] = useState(() => recentEmoji(3)); const thread = host.place === 'thread'
  // One tab stop. Skip recent reactions when a narrow pane hides them.
  const [active, setActive] = useState('react')
  const slot = (key: string) => ({ tabIndex: key === active ? 0 : -1, onFocus: () => setActive(key) })
  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.altKey || e.ctrlKey || e.metaKey || !['ArrowLeft', 'ArrowRight', 'Home', 'End', 'Escape'].includes(e.key)) return
    e.preventDefault(); e.stopPropagation()
    if (e.key === 'Escape') { e.currentTarget.closest<HTMLElement>('[data-row]')?.focus({ preventScroll: true }); return }
    const buttons = Array.from(e.currentTarget.querySelectorAll('button')).filter((b) => b.offsetWidth)
    const at = buttons.indexOf(e.target as HTMLButtonElement)
    const next = e.key === 'Home' ? 0 : e.key === 'End' ? buttons.length - 1 : at + (e.key === 'ArrowRight' ? 1 : -1)
    buttons[(next + buttons.length) % buttons.length]?.focus()
  }
  return <div className="bar-hot" role="toolbar" aria-label="Message actions" onKeyDown={keys}>
    {!thread && recent.map((e) => <button key={e} {...slot('emoji-' + e)} type="button" className="icon-btn sm bar-em" aria-label={`React with ${e.replaceAll('_', ' ')}`} title={`:${e}:`} onClick={() => toggleReaction(m.id, e)}><Emoji name={e} size={16} /></button>)}
    <IconButton {...slot('react')} small label="React" shortcut="E" onClick={(e) => host.pick(m.id, e.currentTarget)}><SmilePlus size={17} /></IconButton>
    {!thread && <IconButton {...slot('reply')} small label="Reply in thread" shortcut="R" onClick={() => openThread(m)}><MessageSquareReply size={17} /></IconButton>}
    <IconButton {...slot('save')} small label={m.saved ? 'Remove from saved' : 'Save for later'} shortcut="S" aria-pressed={m.saved} onClick={(e) => void toggleSaved(m, e.currentTarget)}><Bookmark size={17} fill={m.saved ? 'currentColor' : 'none'} /></IconButton>
    <IconButton {...slot('more')} small label="More" aria-haspopup="menu" onClick={(e) => host.menu(m.id, e.currentTarget)}><Ellipsis size={17} /></IconButton>
  </div>
}
