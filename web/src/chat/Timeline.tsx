import { ArrowDown, ArrowUp, X } from 'lucide-react'
import { memo, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type Ref } from 'react'
import { api } from '@/api/client'
import type { ID, Message, MyChannel } from '@/api/types'
import { plainText } from '@/lib/markdown'
import { stamp } from '@/lib/time'
import { openThread, fail, heldUnread } from './actions'
import { focusRow } from './Host'
import { on } from '@/state/socket'
import { displayName, emptyTimeline, get, loadMore, loadTimeline, markRead, putMessages, set, useStore } from '@/state/store'
import { Button, Empty, IconButton, Skeleton, Spinner } from '@/ui'
import { ChangedBar, useEdits } from './Changed'
import { Intro } from './Intro'
import { useLastMine } from './Receipts'
import { MessageItem } from './Row'
import { settle, useIncoming, useScroller } from './scroller'

type Target = { to: 'end' | 'new' } | { to: 'message'; id: ID; offset?: number }
export interface TimelineHandle { sent(): void; ids(): ID[]; show(id: ID): void }
const NEAR = 1400
const JOIN = new Set(['join', 'leave', 'added', 'removed'])
export const keyOf = (id: ID) => { const m = get().messages[id]; return m?.clientId ? m.userId + m.clientId : id } // the same row before and after it is sent
const idle = (ch: ID) => new Promise<void>((ok) => { if (!get().timelines[ch]?.loading) return ok(); const stop = useStore.subscribe((s) => { if (!s.timelines[ch]?.loading) { stop(); ok() } }) })
async function load(ch: ID, around?: number) { await idle(ch); await loadTimeline(ch, around); await idle(ch) }

/** Rows render in groups, so adding a page or one message does not touch the thousands already there. */
const Group = memo(function Group({ ids, prev, firstNew, editing, reads }: { ids: ID[]; prev?: ID; firstNew: ID | null; editing: ID | null; reads: ID | null }) { return ids.map((id, i) => <MessageItem key={keyOf(id)} id={id} prev={ids[i - 1] ?? prev} isNew={id === firstNew} editing={editing === id} reads={reads === id} />) })
const SIZE = 50
/** Splits ids into groups, reusing every earlier group that is still whole. */
export function regroup(ids: ID[], old: ID[][]): ID[][] {
  const heads = new Map(old.map((g) => [g[0], g])), out: ID[][] = []; let open: ID[] = []; const shut = () => { if (open.length) out.push(open); open = [] }
  for (let i = 0; i < ids.length; ) { const g = heads.get(ids[i]); const end = i + (g?.length ?? 0); if (g && (g.length >= SIZE || end === ids.length || heads.has(ids[end])) && g.every((x, n) => ids[i + n] === x)) { shut(); out.push(g); i += g.length } else { open.push(ids[i++]); if (open.length === SIZE) shut() } }
  shut(); return out
}
export function useSlow(on: boolean) { const [slow, set] = useState(false); useEffect(() => { if (!on) { set(false); return } const t = setTimeout(() => set(true), 150); return () => clearTimeout(t) }, [on]); return slow }

export function Timeline({ ref, channel, focus, focused, editing }: { ref?: Ref<TimelineHandle>; channel: MyChannel; focus: string | null; focused: () => void; editing: ID | null }) {
  const ch = channel.id, t = useStore((s) => s.timelines[ch]) ?? emptyTimeline, newSeq = useStore((s) => s.newFrom[ch] ?? -1), joins = useStore((s) => s.me!.prefs.showJoinMessages !== false)
  const [ready, setReady] = useState(false), [away, setAway] = useState(false), [newAbove, setNewAbove] = useState(false); const target = useRef<Target | null>(null), last = useRef<ID[]>([]), cancelled = useRef(false)
  if (t.loaded) last.current = t.ids // while a reload runs, the old rows stay up
  const ids = useMemo(() => (joins ? last.current : last.current.filter((i) => { const m = get().messages[i]; return !(m?.kind === 'system' && JOIN.has(m.props.system?.type ?? '')) })), [last.current, joins]) // eslint-disable-line react-hooks/exhaustive-deps
  const firstNew = useMemo(() => { if (newSeq < 0) return null; const { messages, me } = get(); const i = ids.findIndex((x) => { const m = messages[x]; return m && m.seq > newSeq && m.userId !== me!.id }); return i > 0 || (i === 0 && !t.hasOlder) ? ids[i] : null }, [ids, newSeq, t.hasOlder])
  const lastMine = useLastMine(channel, ids)
  const cut = useRef<ID[][]>([]), groups = useMemo(() => (cut.current = regroup(ids, cut.current)), [ids])
  const state = useRef({ t, ids, firstNew, ready }); state.current = { t, ids, firstNew, ready }

  const read = useCallback(() => {
    const { t, ready } = state.current; if (!ready || t.hasNewer || !document.hasFocus() || document.hidden || heldUnread.has(ch) || !s.atEnd()) return
    const { messages, channels } = get(); for (let i = t.ids.length; i--;) { const m = messages[t.ids[i]]; if (m?.seq && !m.pending) { if (channels[ch]) markRead(ch, m.seq); return } }
  }, [ch]) // eslint-disable-line react-hooks/exhaustive-deps
  const moved = useCallback(() => {
    const b = s.box.current, { t, ready, firstNew } = state.current; if (!b || !ready || !t.loaded) return
    const below = b.scrollHeight - b.scrollTop - b.clientHeight
    if (!t.loading && !t.error) { if (t.hasOlder && b.scrollTop < NEAR) void loadMore(ch, 'older'); else if (t.hasNewer && below < NEAR) void loadMore(ch, 'newer') }
    setAway(t.hasNewer || below > 400); const line = firstNew && s.body.current?.querySelector(`[data-mid="${firstNew}"]`); setNewAbove(!firstNew || (!!line && line.getBoundingClientRect().bottom < b.getBoundingClientRect().top)); read()
  }, [ch, read]) // eslint-disable-line react-hooks/exhaustive-deps
  const s = useScroller(() => !state.current.t.hasNewer, moved)

  useIncoming(s.body, ready && t.loaded && !t.hasNewer ? ids : null)
  const rowOf = (id: ID) => s.body.current?.querySelector<HTMLElement>(`[data-mid="${id}"]`)
  const apply = () => {
    const g = target.current; if (!g || !state.current.ready || !state.current.t.loaded) return false
    if (g.to === 'message') { const el = rowOf(g.id); if (!el) return false; target.current = null; if (g.offset !== undefined) s.resume(el, g.offset); else s.toRow(el, 0.35); delete el.dataset.lit; void el.offsetWidth; el.dataset.lit = ''; setTimeout(() => delete el.dataset.lit, 2600); return true }
    target.current = null; const line = g.to === 'new' && state.current.firstNew ? rowOf(state.current.firstNew) : null; if (line) s.toRow(line, 0.12); else s.toEnd(); return true
  }
  const goEnd = useCallback(() => { target.current = { to: 'end' }; if (state.current.t.hasNewer) void load(ch).then(() => apply()); else apply() }, [ch]) // eslint-disable-line react-hooks/exhaustive-deps
  const goNew = async () => { const { firstNew } = state.current; target.current = { to: 'new' }; if (!firstNew) await load(ch, Math.max(1, newSeq)); requestAnimationFrame(() => apply()) }
  const goTo = async (want: string, keys = false, offset?: number) => {
    let inThread = false
    try {
      let seq = /^\d+$/.test(want) ? Number(want) : 0, id = seq ? '' : want
      if (id) { const m = get().messages[id] ?? (await api.get<Message>('/messages/' + id)); if (!get().messages[id]) putMessages([m]); if (m.rootId) { inThread = true; openThread(m, m.id, keys); if (!m.props.broadcast) { id = m.rootId; if (!get().messages[id]) putMessages([await api.get<Message>('/messages/' + id)]) } } seq = get().messages[id].seq }
      await idle(ch); const find = () => { const { timelines, messages } = get(); return timelines[ch]?.ids.find((i) => (id ? i === id : messages[i]?.seq === seq)) }
      if (!get().timelines[ch]?.loaded || !find()) await load(ch, seq)
      const near = () => { const { timelines, messages } = get(); return timelines[ch]?.ids.find((i) => messages[i]?.seq >= seq) }, hit = find() ?? (id ? undefined : near()); if (cancelled.current) return; if (hit) target.current = { to: 'message', id: hit, offset }; else target.current ??= { to: 'end' }
    } catch (e) { fail((e as { status?: number }).status === 404 ? new Error('That message was deleted, or you do not have access to it.') : e); if (!get().timelines[ch]?.loaded) await load(ch); target.current ??= { to: state.current.firstNew ? 'new' : 'end' } }
    setReady(true); const to = target.current?.to === 'message' ? target.current.id : null; requestAnimationFrame(() => { apply(); if (keys && to && !inThread) focusRow(rowOf(to)) }); focused()
  }

  // First position: the asked-for message, else the first unread one, else the newest.
  useEffect(() => {
    cancelled.current = false; if (focus) return
    void (async () => {
      const seen = get().newFrom[ch] ?? -1; await load(ch); const tl = get().timelines[ch], oldest = get().messages[tl?.ids[0] ?? '']
      if (seen >= 0 && tl?.hasOlder && oldest && oldest.seq > seen) await load(ch, Math.max(1, seen))
      if (cancelled.current || target.current) return; target.current = { to: seen >= 0 ? 'new' : 'end' }; setReady(true)
    })()
    return () => { cancelled.current = true }
  }, [ch]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!focus) return
    const offset = new URLSearchParams(location.search).get('offset')
    void goTo(focus, false, offset && Number.isFinite(+offset) ? +offset : undefined)
  }, [focus]) // eslint-disable-line react-hooks/exhaustive-deps

  useLayoutEffect(() => { if (!apply()) s.hold(); else moved(); settle(s.body.current); read() }, [ids, ready, firstNew, t.hasNewer]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { moved() }, [t.loading, moved])
  useEffect(() => { const f = () => read(); addEventListener('focus', f); document.addEventListener('visibilitychange', f); return () => { removeEventListener('focus', f); document.removeEventListener('visibilitychange', f) } }, [read])

  // Messages that arrive while this person is elsewhere get a fresh line; ones that arrive in view are spoken.
  const [said, setSaid] = useState('')
  useEffect(() => on('message.new', ({ message: m }: { message: Message }) => {
    if (m.channelId !== ch || (m.rootId && !m.props.broadcast) || m.userId === get().me!.id) return
    const here = document.hasFocus() && s.atEnd(); const c = get().channels[ch]; const line = get().newFrom[ch] ?? -1
    if (!here && c && line < c.lastReadSeq) set((x) => ({ newFrom: { ...x.newFrom, [ch]: c.lastReadSeq } }))
    if (document.hasFocus()) setSaid(`${displayName(get().users[m.userId])}: ${m.burnSeconds ? 'a message that burns after reading' : plainText(m.body).slice(0, 200)}`)
  }), [ch, s])
  useImperativeHandle(ref, () => ({ sent() { heldUnread.delete(ch); goEnd() }, ids: () => state.current.ids, show(id) { const el = rowOf(id); if (el) s.toRow(el, 0.5) } }), [goEnd]) // eslint-disable-line react-hooks/exhaustive-deps

  useEdits(channel, ready); const [listing, setListing] = useState(false)
  const slow = useSlow(!ready && !t.error), older = useSlow(t.loading && ready)
  if (!t.loaded && t.error && !ids.length) return <div className="tl"><Empty title="The messages did not load" action={<Button onClick={() => void load(ch).then(() => { target.current = { to: 'end' }; setReady(true) })}>Try again</Button>}>{t.error}</Empty></div>
  const unread = channel.unread
  return <div className="tl">
    <div className="tl-box" ref={s.box} onScroll={() => { s.note(); moved() }} tabIndex={-1}>
      {t.hasOlder && <div className="tl-edge">{t.error ? <span role="alert">Older messages did not load. <Button small onClick={() => void retry(ch, 'older')}>Try again</Button></span> : older && <Spinner />}</div>}
      <div className="tl-body" ref={s.body} data-ready={ready ? '' : undefined}>
        {ready && !t.hasOlder && <Intro channel={channel} empty={!ids.length} />}
        {groups.map((g, i) => <Group key={keyOf(g[0])} ids={g} prev={groups[i - 1]?.at(-1)} firstNew={firstNew && g.includes(firstNew) ? firstNew : null} editing={editing && g.includes(editing) ? editing : null} reads={lastMine && g.includes(lastMine) ? lastMine : null} />)}
      </div>
      {t.hasNewer && <div className="tl-edge">{older && <Spinner />}</div>}
    </div>
    {!ready && slow && <div className="tl-wait"><Skeleton lines={9} /></div>}
    {/* One line at a time: first what is new, then what changed. */}
    {ready && newSeq >= 0 && unread > 0 && newAbove && !listing ? <div className="tl-top"><button type="button" onClick={() => void goNew()}><ArrowUp size={15} aria-hidden />{unread >= 100 ? 'More than 100' : unread} new since {since(ch, newSeq)}</button><IconButton small label="Mark read" onClick={() => { heldUnread.delete(ch); const m = t.ids.map((i) => get().messages[i]).findLast((x) => x?.seq); markRead(ch, Math.max(channel.lastSeq, m?.seq ?? 0)) }}><X size={15} /></IconButton></div>
      : ready && <ChangedBar ch={ch} box={s.box} go={(id, keys) => void goTo(id, keys)} listing={listing} setListing={setListing} />}
    {ready && away && <button type="button" className="tl-jump" onClick={goEnd}><ArrowDown size={15} aria-hidden />{unread > 0 ? `${unread >= 100 ? '100+' : unread} new message${unread === 1 ? '' : 's'}` : 'Jump to latest'}</button>}
    <div className="sr" aria-live="polite">{said}</div>
  </div>
}
const retry = (ch: ID, dir: 'older' | 'newer') => { set((s) => ({ timelines: { ...s.timelines, [ch]: { ...s.timelines[ch], error: undefined } } })); return loadMore(ch, dir) }
function since(ch: ID, seq: number) { const { messages, timelines } = get(); const m = (timelines[ch]?.ids ?? []).map((i) => messages[i]).find((x) => x && x.seq > seq); return m ? stamp(m.createdAt) : 'you last looked' }
