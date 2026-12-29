import { Bell, BellOff, Maximize2, Minimize2, X } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api } from '@/api/client'
import type { ID, Message, MyChannel } from '@/api/types'
import { openPanel } from '@/state/panel'
import { channelTitle, emptyTimeline, fetchChannel, followThread, get, loadThread, markThreadRead, onMoved, putMessages, useStore } from '@/state/store'
import { Button, Empty, IconButton, Skeleton, toast } from '@/ui'
import { CannotPost, Composer, type ComposerHandle } from './Composer'
import { DropZone } from './DropZone'
import { Marking } from './Header'
import { MessageHost } from './Host'
import { useLastMine, useReceipts } from './Receipts'
import { MessageItem } from './Row'
import { keyOf, useSlow } from './Timeline'
import { canEdit, fail } from './actions'
import { settle, useScroller } from './scroller'

export function ThreadPanel({ rootId, focusId }: { rootId: ID; focusId?: ID }) {
  const root = useStore((s) => s.messages[rootId]), t = useStore((s) => s.threads[rootId]) ?? emptyTimeline, info = useStore((s) => s.threadInfo[rootId]), known = useStore((s) => (root ? s.channels[root.channelId] : undefined))
  const [visiting, setVisiting] = useState<MyChannel>(), channel = known ?? (visiting?.id === root?.channelId ? visiting : undefined)
  const [editing, setEditing] = useState<ID | null>(null), [wide, setWide] = useState(false), [line, setLine] = useState<number | null>(null), [error, setError] = useState('')
  const frame = useRef<HTMLDivElement>(null), composer = useRef<ComposerHandle>(null), placed = useRef(false), end = useRef(false)
  const load = useCallback(() => { setError(''); if (!get().messages[rootId]) api.get<Message>('/messages/' + rootId).then((m) => putMessages([m]), (e) => setError(e.message)); void loadThread(rootId) }, [rootId])
  useEffect(() => { load() }, [load])
  useEffect(() => { if (root && !known) fetchChannel(root.channelId).then(setVisiting, () => {}) }, [root?.channelId, known]) // eslint-disable-line react-hooks/exhaustive-deps
  // The conversation moved: follow it if I can still read it, otherwise say so and close.
  useEffect(() => onMoved((roots) => { if (!roots.has(rootId)) return; api.get<Message>('/messages/' + rootId).then((m) => { putMessages([m]); if (m.rootId) openPanel({ kind: 'thread', rootId: m.rootId, focusId: m.id }); else void loadThread(rootId) }, () => { openPanel(null); toast('This conversation was moved to a channel you are not in.') }) }), [rootId])
  useReceipts(channel, rootId)
  useEffect(() => { if (info && line === null) setLine(info.lastReadSeq) }, [info, line])
  useEffect(() => { const p = frame.current?.closest('.panel'); p?.classList.toggle('chat-wide', wide); return () => p?.classList.remove('chat-wide') }, [wide])

  const ids = t.ids, firstNew = useMemo(() => { if (!line) return null; const { messages, me } = get(); return ids.find((i) => { const m = messages[i]; return m && m.seq > line && m.userId !== me!.id }) ?? null }, [ids, line])
  const read = useCallback(() => { if (!document.hasFocus() || !placed.current || !s.atEnd()) return; const { threads, messages } = get(); const m = (threads[rootId]?.ids ?? []).map((i) => messages[i]).findLast((x) => x?.seq && !x.pending); if (m) markThreadRead(rootId, m.seq) }, [rootId]) // eslint-disable-line react-hooks/exhaustive-deps
  const s = useScroller(() => true, read)
  useEffect(() => { addEventListener('focus', read); return () => removeEventListener('focus', read) }, [read])
  const row = (id: ID) => s.body.current?.querySelector<HTMLElement>(`[data-mid="${id}"]`)
  useLayoutEffect(() => {
    if (t.loaded && root && !placed.current && line !== null) { placed.current = true; const f = focusId && row(focusId); if (f) { s.toRow(f, 0.3); f.dataset.lit = ''; setTimeout(() => delete f.dataset.lit, 2600) } else if (firstNew) s.toRow(row(firstNew)!, 0.3); else s.toEnd() }
    else if (end.current) s.toEnd(); else s.hold()
    end.current = false; settle(s.body.current); read()
  }, [ids, t.loaded, root, line]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (focusId && placed.current) { const f = row(focusId); if (f) { s.toRow(f, 0.3); f.dataset.lit = ''; setTimeout(() => delete f.dataset.lit, 2600) } } }, [focusId]) // eslint-disable-line react-hooks/exhaustive-deps

  const lastRead = useLastMine(channel, ids), replies = useStore((s) => ids.reduce((n, i) => n + (s.messages[i]?.kind === 'system' ? 0 : 1), 0))
  const lastMine = () => { const m = [rootId, ...ids].map((i) => get().messages[i]).findLast((x) => x && canEdit(x)); if (m) { setEditing(m.id); requestAnimationFrame(() => { const el = row(m.id); if (el) s.toRow(el, 0.6) }) } }
  const settings = useStore((s) => s.settings), following = info?.following ?? false, title = channel ? channelTitle(channel) : '', slow = useSlow(!t.loaded || !root)
  const failed = error || (!t.loaded && t.error)
  return <div className="thread" ref={frame}>
    {channel && <Marking value={channel.classification} settings={settings} />}
    <div className="view-head"><div className="grow"><h2>Thread</h2>{title && <div className="muted small truncate">{title}</div>}</div>
      <IconButton label={following ? 'Following. Select to stop.' : 'Follow this thread'} side="bottom" aria-pressed={following} disabled={!info} onClick={() => followThread(rootId, !following).catch(fail)}>{following ? <Bell size={18} /> : <BellOff size={18} />}</IconButton>
      <IconButton className="thread-wide" label={wide ? 'Back to the side' : 'Use the full width'} side="bottom" onClick={() => setWide(!wide)}>{wide ? <Minimize2 size={17} /> : <Maximize2 size={17} />}</IconButton>
      <IconButton label="Close thread" side="bottom" onClick={() => openPanel(null)}><X size={19} /></IconButton></div>
    <DropZone name="this thread" onFiles={channel?.canPost ? (f) => composer.current?.files(f) : undefined}>
      <MessageHost place="thread" editing={editing} setEditing={setEditing} toComposer={() => composer.current?.focus()}><div className="tl"><div className="tl-box" ref={s.box} onScroll={() => { s.note(); read() }} tabIndex={-1}><div className="tl-body top" ref={s.body} data-ready="">
        {root && <MessageItem id={rootId} editing={editing === rootId} />}
        {root && t.loaded && <div className="thread-line" role="separator"><span className="num">{replies ? (replies === 1 ? '1 reply' : `${replies} replies`) : 'No replies yet'}</span></div>}
        {root && ids.map((id, i) => <MessageItem key={keyOf(id)} id={id} prev={ids[i - 1]} isNew={id === firstNew} editing={editing === id} reads={id === lastRead} />)}
      </div>{failed ? <Empty title="The thread did not load" action={<Button onClick={load}>Try again</Button>}>{failed}</Empty> : (!t.loaded || !root) && slow && <Skeleton lines={5} />}</div></div></MessageHost>
      {channel && root && !root.deletedAt && (channel.canPost ? <Composer ref={composer} channel={channel} rootId={rootId} onSent={() => { end.current = true }} onUp={lastMine} autoFocus={!focusId && matchMedia('(hover: hover)').matches} /> : <CannotPost channel={channel} rootId={rootId} />)}
    </DropZone>
  </div>
}
