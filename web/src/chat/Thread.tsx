import { ArrowDown, Bell, BellOff, Maximize2, Minimize2, X } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api } from '@/api/client'
import type { ID, Message, MyChannel } from '@/api/types'
import { plain } from '@/catchup/text'
import { newReplies } from '@/state/changes'
import { openPanel } from '@/state/panel'
import { on } from '@/state/socket'
import { channelTitle, displayName, emptyTimeline, fetchChannel, followThread, get, loadThread, markThreadRead, onMoved, putMessages, useStore } from '@/state/store'
import { Button, Empty, IconButton, Skeleton, toast } from '@/ui'
import { CannotPost, Composer, type ComposerHandle } from './Composer'
import { Constellation } from './Constellation'
import { DropZone } from './DropZone'
import { Marking } from './Header'
import { useEdits } from './Changed'
import { focusRow, MessageHost } from './Host'
import { useLastMine, useReceipts } from './Receipts'
import { MessageItem } from './Row'
import { keyOf, useSlow } from './Timeline'
import { arrival, canEdit, fail, onShowNew } from './actions'
import { settle, useIncoming, useScroller } from './scroller'

const PINNED = 58 // how much of the list the question covers once it is out of view
/** New starts after what I have read. In a thread I do not follow, only the channel knows what that is. */
const startLine = (read: number, first?: ID) => { const m = first ? get().messages[first] : undefined; return m && m.seq > read ? m.seq - 1 : read }
/** The question stays in view above a long thread, in two lines at most. */
function Question({ m, back }: { m: Message; back: () => void }) {
  const who = useStore((s) => m.props.overrideName || displayName(s.users[m.userId]))
  return <button type="button" className="thread-q" title="Go to the question" onClick={back}><span><strong>{who}</strong> {m.burnSeconds ? 'A message that burns after reading' : plain(m) || 'A message without text'}</span></button>
}

export function ThreadPanel({ rootId, focusId, offset }: { rootId: ID; focusId?: ID; offset?: number }) {
  const root = useStore((s) => s.messages[rootId]), t = useStore((s) => s.threads[rootId]) ?? emptyTimeline, info = useStore((s) => s.threadInfo[rootId]), known = useStore((s) => (root ? s.channels[root.channelId] : undefined))
  const [visiting, setVisiting] = useState<MyChannel>(), channel = known ?? (visiting?.id === root?.channelId ? visiting : undefined)
  const [editing, setEditing] = useState<ID | null>(null), [wide, setWide] = useState(false), [error, setError] = useState('')
  const [first] = useState(() => get().newReplies[rootId]?.first), [keys] = useState(() => arrival.keys && arrival.rootId === rootId) // what the channel said is new, before anything here is read
  const [line, setLine] = useState(() => (t.loaded && info ? startLine(info.lastReadSeq, first) : null)) // the "New" line sits after this seq
  const [below, setBelow] = useState<'' | 'some' | 'far'>(''), [past, setPast] = useState(false) // past: the question itself is out of view
  const frame = useRef<HTMLDivElement>(null), composer = useRef<ComposerHandle>(null), placed = useRef(false), end = useRef(false), last = useRef<ID[]>([])
  const load = useCallback(() => { setError(''); if (!get().messages[rootId]) api.get<Message>('/messages/' + rootId).then((m) => putMessages([m]), (e) => setError(e.message)); void loadThread(rootId) }, [rootId])
  useEffect(() => { load() }, [load])
  useEffect(() => { if (root && !known) fetchChannel(root.channelId).then(setVisiting, () => {}) }, [root?.channelId, known]) // eslint-disable-line react-hooks/exhaustive-deps
  // The conversation moved: follow it if I can still read it, otherwise say so and close.
  useEffect(() => onMoved((roots) => { if (!roots.has(rootId)) return; api.get<Message>('/messages/' + rootId).then((m) => { putMessages([m]); if (m.rootId) openPanel({ kind: 'thread', rootId: m.rootId, focusId: m.id }); else void loadThread(rootId) }, () => { openPanel(null); toast('This conversation was moved to a channel you are not in.') }) }), [rootId])
  useReceipts(channel, rootId)
  useEdits(channel, t.loaded)
  useLayoutEffect(() => { if (t.loaded && info && line === null) setLine(startLine(info.lastReadSeq, first)) }, [t.loaded, info, line, first])
  useEffect(() => { const p = frame.current?.closest('.panel'); p?.classList.toggle('chat-wide', wide); return () => p?.classList.remove('chat-wide') }, [wide])

  if (t.loaded) last.current = t.ids // while the thread is read again, its replies stay up
  const ids = last.current, firstNew = useMemo(() => { if (!line) return null; const { messages, me } = get(); return ids.find((i) => { const m = messages[i]; return m && m.seq > line && m.userId !== me!.id }) ?? null }, [ids, line])
  const read = useCallback(() => { if (!document.hasFocus() || !placed.current || !s.atEnd()) return; const { threads, messages } = get(); const m = (threads[rootId]?.ids ?? []).map((i) => messages[i]).findLast((x) => x?.seq && !x.pending); if (m) markThreadRead(rootId, m.seq) }, [rootId]) // eslint-disable-line react-hooks/exhaustive-deps
  const moved = useCallback(() => {
    const b = s.box.current, q = b && row(rootId); if (!b) return
    const rest = b.scrollHeight - b.scrollTop - b.clientHeight; setBelow(rest > 400 ? 'far' : rest > 40 ? 'some' : ''); setPast(!!q && placed.current && q.getBoundingClientRect().bottom < b.getBoundingClientRect().top + PINNED); read()
  }, [rootId, read]) // eslint-disable-line react-hooks/exhaustive-deps
  const s = useScroller(() => true, moved)
  useEffect(() => { addEventListener('focus', read); return () => removeEventListener('focus', read) }, [read])
  useIncoming(s.body, t.loaded ? ids : null)
  const row = (id: ID) => s.body.current?.querySelector<HTMLElement>(`[data-mid="${id}"]`)
  /** Brings a reply up, clear of the question that lies over the top of the list. */
  const show = (el: HTMLElement) => { if (offset !== undefined && Number.isFinite(offset) && el.dataset.mid === focusId) return s.resume(el, offset)
    s.toRow(el, 0.3); const b = s.box.current!, short = PINNED + 8 - (el.getBoundingClientRect().top - b.getBoundingClientRect().top); if (short > 0 && b.scrollTop > 0) { b.scrollTop -= short; s.note(); moved() } }
  useLayoutEffect(() => {
    if (t.loaded && root && !placed.current && line !== null) { placed.current = true; const f = focusId && row(focusId); if (f) { show(f); f.dataset.lit = ''; setTimeout(() => delete f.dataset.lit, 2600) } else if (firstNew) show(row(firstNew)!); else s.toEnd(); if (keys) focusRow(f || (firstNew && row(firstNew)) || null) }
    else if (end.current) s.toEnd(); else s.hold()
    end.current = false; settle(s.body.current); moved()
  }, [ids, t.loaded, root, line]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (focusId && placed.current) { const f = row(focusId); if (f) { show(f); f.dataset.lit = ''; setTimeout(() => delete f.dataset.lit, 2600) } } }, [focusId]) // eslint-disable-line react-hooks/exhaustive-deps

  // Pressing "new replies" again, with the thread already open, goes back to the first of them.
  useEffect(() => onShowNew((r) => { const n = r === rootId ? get().messages[get().newReplies[r]?.first ?? ''] : undefined; if (!n) return; setLine(n.seq - 1); requestAnimationFrame(() => { const el = row(n.id); if (el) show(el); if (arrival.keys) focusRow(el) }) }), [rootId]) // eslint-disable-line react-hooks/exhaustive-deps
  // Replies that arrive while this person is elsewhere get a fresh line, as in the channel.
  useEffect(() => on('message.new', ({ message: m }: { message: Message }) => {
    if (m.rootId !== rootId || m.userId === get().me!.id || !placed.current || (document.hasFocus() && s.atEnd())) return
    const seen = get().threadInfo[rootId]?.lastReadSeq ?? 0; setLine((l) => (l !== null && l < seen ? seen : l))
  }), [rootId, s])

  const lastRead = useLastMine(channel, ids), replies = useStore((s) => ids.reduce((n, i) => n + (s.messages[i]?.kind === 'system' ? 0 : 1), 0))
  const lastMine = () => { const m = [rootId, ...ids].map((i) => get().messages[i]).findLast((x) => x && canEdit(x)); if (m) { setEditing(m.id); requestAnimationFrame(() => { const el = row(m.id); if (el) s.toRow(el, 0.6) }) } }
  const settings = useStore((s) => s.settings), following = info?.following ?? false, title = channel ? channelTitle(channel) : '', fresh = useStore((s) => s.newReplies[rootId]?.count ?? 0), slow = useSlow(!t.loaded || !root)
  const failed = error || (!t.loaded && t.error)
  return <div className="thread" ref={frame}>
    {channel && <Marking value={channel.classification} settings={settings} />}
    <div className="view-head"><div className="grow"><h2>Thread</h2>{title && <div className="muted small truncate">{title}</div>}</div>
      {root && <Constellation root={root} replies={ids} jump={(id) => { const el = row(id); if (el) { show(el); focusRow(el); el.dataset.lit = ''; setTimeout(() => delete el.dataset.lit, 2600) } }} />}
      <IconButton label={following ? 'Following. Select to stop.' : 'Follow this thread'} side="bottom" aria-pressed={following} disabled={!info} onClick={() => followThread(rootId, !following).catch(fail)}>{following ? <Bell size={18} /> : <BellOff size={18} />}</IconButton>
      <IconButton className="thread-wide" label={wide ? 'Back to the side' : 'Use the full width'} side="bottom" onClick={() => setWide(!wide)}>{wide ? <Minimize2 size={17} /> : <Maximize2 size={17} />}</IconButton>
      <IconButton label="Close thread" side="bottom" onClick={() => openPanel(null)}><X size={19} /></IconButton></div>
    <DropZone name="this thread" onFiles={channel?.canPost ? (f) => composer.current?.files(f) : undefined}>
      <MessageHost place="thread" editing={editing} setEditing={setEditing} toComposer={() => composer.current?.focus()}><div className="tl" data-past={past ? '' : undefined}>
        {past && root && <Question m={root} back={() => { const q = row(rootId); if (q) s.toRow(q, 0) }} />}
        <div className="tl-box" ref={s.box} onScroll={() => { s.note(); moved() }} tabIndex={-1}><div className="tl-body top" ref={s.body} data-ready="">
        {root && <MessageItem id={rootId} editing={editing === rootId} />}
        {root && (t.loaded || ids.length > 0) && <div className="thread-line" role="separator"><span className="num">{replies ? (replies === 1 ? '1 reply' : `${replies} replies`) : 'No replies yet'}</span></div>}
        {root && ids.map((id, i) => <MessageItem key={keyOf(id)} id={id} prev={ids[i - 1]} isNew={id === firstNew} editing={editing === id} reads={id === lastRead} />)}
      </div>{failed ? <Empty title="The thread did not load" action={<Button onClick={load}>Try again</Button>}>{failed}</Empty> : (!t.loaded || !root) && slow && !ids.length && <Skeleton lines={5} />}</div>
        {placed.current && (below === 'far' || (below === 'some' && fresh > 0)) && <button type="button" className="tl-jump" onClick={() => s.toEnd()}><ArrowDown size={15} aria-hidden />{fresh ? newReplies(fresh) : 'Jump to latest'}</button>}</div></MessageHost>
      {channel && root && !root.deletedAt && (channel.canPost ? <Composer ref={composer} channel={channel} rootId={rootId} onSent={() => { end.current = true }} onUp={lastMine} autoFocus={!focusId && !keys && matchMedia('(hover: hover)').matches} /> : <CannotPost channel={channel} rootId={rootId} />)}
    </DropZone>
  </div>
}
