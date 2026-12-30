import { Suspense, lazy, useEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { useSearch } from 'wouter'
import { create } from 'zustand'
import { Bookmark, BookmarkCheck, ArrowLeft, Check, CheckCheck, CircleCheckBig, Hash, ListChecks, Lock, MessagesSquare, Milestone, SquareKanban, Undo2, Users } from 'lucide-react'
import type { CatchUpItem, Channel, ID } from '@/api/types'
import { Avatar, Button, cx, IconButton } from '@/ui'
import { Landscape } from '@/ui/Landscape'
import { channelTitle, displayName, faceOf, get, refreshCatchUp, useShared, useStore } from '@/state/store'
import { MOST_EDITS } from '@/state/changes'
import { ago, clock, dayName, daysAgo, full, stamp } from '@/lib/time'
import { openDialog } from '@/state/panel'
import { showAround } from '@/guide/state'
import { fail, Failed, typing, useLoad, useMedia, Wait } from '@/shell/hooks'
import { go, sawCatchUp, useNav } from '@/shell/nav'
import { FirstRun, useFirstRun } from '@/shell/FirstRun'
import { Changes } from '@/chat/Changed'
import { toggleSaved } from '@/chat/actions'
import { FollowUp } from '@/chat/FollowUp'
import { Context, type Around } from './Context'
import { acknowledge, arrive, channelOf, clearFrom, currentRows, done, hasMessage, move, onlyChanged, rowsOf, select, undo, useQueue, useReviewed, type Row } from './queue'
import { plain } from './text'

const UpgradeEmbed = lazy(() => import('@/work').then((m) => ({ default: m.UpgradeEmbed as (p: { id: ID }) => ReactNode })))
const RunPanel = lazy(() => import('@/work').then((m) => ({ default: m.RunPanel as (p: { runId: ID }) => ReactNode })))
const WIDE = '(min-width: 1000px)'

export function CatchUpView() {
  const data = useStore((s) => s.catchUp), channels = useShared((s) => (s.catchUp?.channels ?? []).map((c) => s.channels[c.channelId])); const at = useQueue((s) => s.at), gone = useQueue((s) => s.gone)
  const load = useLoad(() => refreshCatchUp(), []); const wide = useMedia(WIDE); const [open, setOpen] = useOpen(wide); void channels
  const rows = rowsOf(data, gone, get().channels); const items = rows.filter((r) => r.kind === 'item'), chans = rows.filter((r) => r.kind === 'channel'); const cur = rows.find((r) => r.key === at) ?? rows[0]
  useEffect(() => { if (cur && cur.key !== at) select(cur.key); if (data && !rows.length && open) setOpen(false) }, [cur?.key, at, rows.length]) // eslint-disable-line react-hooks/exhaustive-deps
  const list = useRef<HTMLDivElement>(null); const first = useFirstRun(), hasUndo = useQueueHasUndo()
  const wasOpen = useRef(open), returnFocus = useRef(false)
  const focusCurrent = () => {
    const row = list.current?.querySelector<HTMLElement>('[aria-current="true"] .cu-main')
    const target = row ?? list.current?.querySelector<HTMLElement>('.cu-clear h2')
    target?.focus({ preventScroll: true })
  }
  useEffect(() => {
    const returning = wasOpen.current && !open
    wasOpen.current = open
    if (open && !wide) return
    if (returning || returnFocus.current) focusCurrent()
    returnFocus.current = false
    list.current?.querySelector('[aria-current="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [cur?.key, open, wide])
  // Opening it, or doing anything in it, ends the sidebar's pointer to it. Landing here at sign-in does not.
  const shownList = !!data && !(first && !items.length)
  useEffect(() => { if (shownList && !history.state?.landed) sawCatchUp() }, [shownList])
  const missing = useArrival({ ready: load.data !== undefined, rows, list, wide, setOpen })
  useEffect(() => {
    const f = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || typing(e) || (e.target as HTMLElement).closest('.ctx-list [data-row], .panel') || ((e.target as HTMLElement).closest('.side') && e.key.length > 1)) return
      const l = currentRows(), r = l.find((x) => x.key === useQueue.getState().at) ?? l[0]
      const target = e.target as HTMLElement
      const onButton = target.closest('button, a') && !(wide && target.closest('.cu-main'))
      const k = e.key.length === 1 ? e.key.toLowerCase() : e.key; const act: Record<string, () => void> = { j: () => move(1), k: () => move(-1), ArrowDown: () => move(1), ArrowUp: () => move(-1), u: () => void undo(), Home: () => l[0] && select(l[0].key), End: () => l.length && select(l.at(-1)!.key) }
      if (r) Object.assign(act, { e: () => (e.shiftKey ? void clearFrom(r.key) : void done(r)), a: () => void acknowledge(r), r: () => { if (!wide) setOpen(true); setTimeout(() => document.querySelector<HTMLElement>('.ctx-reply textarea')?.focus(), wide ? 0 : 60) }, ...(onButton ? {} : { Enter: () => openRow(r) }) })
      if (act[k]) {
        e.preventDefault()
        if (e.repeat && ['a', 'e', 'u'].includes(k)) return
        sawCatchUp()
        const before = useQueue.getState().at
        act[k]()
        // Keep keyboard focus on the entry the next Enter will open.
        returnFocus.current = before !== useQueue.getState().at && (wide || !open)
      }
    }
    addEventListener('keydown', f); return () => removeEventListener('keydown', f)
  }, [wide, open, setOpen])
  const back = () => wide ? focusCurrent() : setOpen(false)
  const n = items.length, changed = chans.filter(onlyChanged).length, heading = !changed ? 'Unread channels' : changed < chans.length ? 'Unread or changed channels' : 'Changed since you read them'
  if (first && data && !n) return <><header className="view-head"><h1 className="grow">Get started</h1></header><FirstRun /></>
  return <div className="cu" onPointerDown={sawCatchUp} data-open={(open && !wide) || undefined} data-clear={(!!data && !rows.length) || undefined}>
    <div className="cu-left">
      <header className="view-head"><h1 className="grow">Catch up</h1>{hasUndo && <Button small kind="quiet" onClick={() => void undo()}><Undo2 size={15} aria-hidden />Undo</Button>}{n > 1 && <Button small kind="quiet" title="Shift+E clears from the selected entry down" onClick={() => void clearFrom(rows[0].key)}>Clear all</Button>}</header>
      <div ref={list} className="cu-list scroll" tabIndex={-1}>
        <p className="cu-note" role="status">{missing && data ? `Nothing ${missing.from} waits for you any more.` : null}</p>
        {!data ? load.error ? <Failed error={load.error} retry={load.reload} /> : <Wait lines={8} /> : <>
          {n > 0 ? <ul aria-label={`${n} waiting on you`}>{items.map((r) => <Entry key={r.key} r={r} on={cur?.key === r.key} pick={() => { select(r.key); if (!wide) setOpen(true) }} />)}</ul> : <Clear rest={chans.length} />}
          {chans.length > 0 && <section aria-label={heading}><div className="cu-sub"><h2>{heading}</h2><Button small kind="quiet" onClick={() => void clearFrom(chans[0].key)}>Mark all read</Button></div>
            <ul>{chans.map((r) => <Entry key={r.key} r={r} on={cur?.key === r.key} pick={() => { select(r.key); if (!wide) setOpen(true) }} />)}</ul></section>}
        </>}
      </div>
      {wide && cur && <Shortcuts r={cur} />}
    </div>
    {(wide || open) && (!data || rows.length > 0) && <div className="cu-right">{cur && data ? <Detail key={cur.key} r={cur} back={wide ? undefined : () => setOpen(false)} onEscape={back} /> : null}</div>}
  </div>
}
function Shortcuts({ r }: { r: Row }) {
  const item = r.kind === 'item' ? r.item : null
  const ch = channelOf(r)
  const canReply = useStore((s) => !!ch && s.channels[ch]?.canPost)
  const doneLabel = r.kind === 'item' ? 'Done' : onlyChanged(r) ? 'Mark seen' : 'Mark read'
  return <div className="cu-keys">
    <span><kbd>J</kbd><kbd>K</kbd> Move</span>
    {item && hasMessage(item) && !!(item.message.rootId || item.message.replyCount) ? <span className="cu-key-open"><kbd>Space</kbd> Peek</span> : <span className="cu-key-open"><kbd>Enter</kbd> Open</span>}
    {canReply && !onlyChanged(r) && <span><kbd>R</kbd> Reply</span>}
    {item?.type === 'ack' ? <span><kbd>A</kbd> Acknowledge</span> : item?.type !== 'upgrade' && <span><kbd>E</kbd> {doneLabel}</span>}
  </div>
}
const useQueueHasUndo = () => useQueue((s) => s.undo.length > 0)

/** `/catch-up?channel=<id>`: choose what waits there once the list is in, or say that nothing does. The address keeps
 * the channel while its entry is chosen, so a reload lands on it again, and drops it when the person moves on. */
function useArrival({ ready, rows, list, wide, setOpen }: { ready: boolean; rows: Row[]; list: RefObject<HTMLDivElement | null>; wide: boolean; setOpen: (v: boolean) => void }) {
  const want = new URLSearchParams(useSearch()).get('channel'); const asked = useNav((s) => s.asked); const at = useQueue((s) => s.at)
  const [missing, setMissing] = useState<{ want: string; from: string } | null>(null)
  const done = useRef(''), settled = useRef<string | null>(null), kept = useRef(useQueue.getState().at)
  useEffect(() => {
    const stamp = want ? `${asked}:${want}` : ''; if (!ready || done.current === stamp) return
    const first = done.current === ''; done.current = stamp; settled.current = null; setMissing(null); if (!want) return
    const fresh = !history.state?.seen; if (fresh) history.replaceState({ ...history.state, seen: true }, '')
    const apply = (again: boolean) => {
      // Coming back to the view keeps the entry they were on; stepping between two such addresses follows the address.
      const now = currentRows().find((x) => x.key === useQueue.getState().at), was = first ? kept.current : now && channelOf(now) === want ? now.key : null
      const r = arrive(currentRows(), want, was, fresh)
      // The list on screen may be a moment behind the count that was pressed.
      if ('nothing' in r && again) return void refreshCatchUp().then(() => apply(false), () => {})
      if (done.current !== stamp) return
      if ('choose' in r) select(r.choose); else if ('keep' in r && kept.current && first) select(kept.current)
      if ('nothing' in r) { const c = get().channels[want]; setMissing({ want, from: !c ? 'in that channel' : c.kind === 'dm' || c.kind === 'group' ? `from ${channelTitle(c)}` : `in ${channelTitle(c)}` }) }
      settled.current = useQueue.getState().at
      if (!('choose' in r) || !fresh) return
      if (!wide) setOpen(true); else setTimeout(() => list.current?.querySelector<HTMLElement>('[aria-current="true"] .cu-main')?.focus(), 30)
    }
    apply(!first)
  }, [ready, want, asked]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!want || settled.current === null || at === settled.current) return
    const r = rows.find((x) => x.key === at); if (!missing && r && channelOf(r) === want) return
    settled.current = null; done.current = ''; setMissing(null); history.replaceState(history.state, '', '/catch-up')
  }, [at]) // eslint-disable-line react-hooks/exhaustive-deps
  return missing
}

/** On a narrow screen the detail is its own step, so Back returns to the list. */
function useOpen(wide: boolean): [boolean, (v: boolean) => void] {
  const open = useStoreOpen((s) => s.open)
  useEffect(() => { const f = () => useStoreOpen.setState({ open: !!history.state?.cu }); addEventListener('popstate', f); useStoreOpen.setState({ open: !!history.state?.cu }); return () => removeEventListener('popstate', f) }, [])
  return [open, (v) => { if (wide || v === useStoreOpen.getState().open) return; if (v) { if (!history.state?.cu) history.pushState({ cu: true, seen: true }, '') } else if (history.state?.cu) return history.back(); useStoreOpen.setState({ open: v }) }]
}
const useStoreOpen = create<{ open: boolean }>(() => ({ open: false }))

export function openRow(r: Row) {
  if (r.kind === 'channel') return go('/c/' + r.channelId); const i = r.item
  if (hasMessage(i)) go('/m/' + i.message.id); else if (i.type === 'task') go('/work/runs/' + i.runId); else if (i.type === 'upgrade') go('/work/upgrades/' + i.upgradeId); else if (i.type === 'card') go(`/work/boards/${i.boardId}?card=${i.cardId}`)
}
export function ChannelIcon({ kind, size = 15 }: { kind: Channel['kind']; size?: number }) { return kind === 'private' ? <Lock size={size} aria-hidden /> : kind === 'public' ? <Hash size={size} aria-hidden /> : kind === 'group' ? <Users size={size} aria-hidden /> : null }
export const placeName = (c: { id: ID; name: string; kind: Channel['kind'] }) => { const x = get().channels[c.id]; return x ? channelTitle(x) : c.name }

const REASON: Record<string, string> = { direct: 'mentioned you', channel: 'told everyone in the channel', here: 'told everyone here', group: 'mentioned your group', thread: 'replied in a thread you follow', dm: 'wrote to you', keyword: 'used one of your keywords' }
const due = (t: string | null, day = false) => { if (!t) return 'No due time'; const d = new Date(day ? t + 'T23:59:59' : t), n = daysAgo(d), late = +d < Date.now(); return day ? (late ? `Was due ${dayName(d)}` : n === 0 ? 'Due today' : `Due ${dayName(d).replace(/^T/, 't')}`) : late ? `Overdue by ${ago(d).replace(' ago', '')}` : `Due ${n === 0 ? 'at ' + clock(d) : stamp(d)}` }
/** Who, what they want, where, and the words themselves. */
function describe(r: Row): { who: string; does: string; where?: ReactNode; text: string; at: string; userId?: ID } {
  if (r.kind === 'channel') { const c = get().channels[r.channelId], m = r.latest; return { who: c ? channelTitle(c) : 'Channel', does: '', text: m ? m.kind === 'system' ? plain(m) : `${m.props?.overrideName || displayName(get().users[m.userId])}: ${plain(m)}` : '', at: m?.createdAt ?? '' } }
  const i: CatchUpItem = r.item
  if (i.type === 'task') return { who: i.title, does: '', where: i.runName, text: due(i.dueAt), at: '' }
  if (i.type === 'upgrade') return { who: i.app, does: 'is waiting for your step', where: i.label, text: i.offer === 'confirm' ? `The run is finished. Mark ${i.label.replace(/ upgraded$/, ' on ' + i.stepId.split(':').slice(2).join(':'))} done?${i.openTasks ? ` Open tasks: ${i.openTasks}.` : ''}` : i.offer === 'running' ? 'Its run is under way.' : i.offer === 'start' ? 'A playbook is ready to start.' : '', at: i.at }
  if (i.type === 'card') return { who: i.title, does: '', where: i.boardName, text: due(i.dueOn, true), at: '' }
  const m = i.message, who = m.props?.overrideName || displayName(get().users[m.userId])
  const mine = m.userId === get().me?.id
  // An alert is here because it was handed to me, or because it fired while I was on call.
  const alert = i.type === 'mention' && i.reason === 'direct' ? m.props?.alert : undefined
  return { who: i.type === 'reminder' ? 'Your reminder' : who, does: alert ? (alert.owner === get().me?.id ? 'alert handed to you' : 'alert while you are on call') : i.type === 'ack' ? 'asks you to acknowledge' : i.type === 'reminder' ? (mine ? 'about your own message' : `about a message from ${who}`) : i.count > 1 ? (i.reason === 'thread' ? `and others, ${i.count} new replies` : i.reason === 'dm' ? `wrote ${i.count} messages` : `mentioned you, ${i.count} messages`) : REASON[i.reason], where: i.channel.kind === 'dm' ? undefined : <><ChannelIcon kind={i.channel.kind} size={13} />{placeName(i.channel)}{m.rootId && ', in a thread'}</>, text: plain(m), at: i.at, userId: m.userId }
}

function Entry({ r, on, pick }: { r: Row; on: boolean; pick: () => void }) {
  const u = useStore((s) => { const id = r.kind === 'item' && hasMessage(r.item) ? r.item.message.userId : r.kind === 'channel' ? r.latest?.userId : null; return id ? s.users[id] : undefined }); void u; const d = describe(r); const item = r.kind === 'item' ? r.item : null; const urgent = item && hasMessage(item) && item.message.priority
  const c = useStore((s) => (r.kind === 'channel' ? s.channels[r.channelId] : undefined))
  return <li className={cx('cu-row', r.kind === 'item' && 'owed', on && 'on')} aria-current={on || undefined}
    onFocus={(e) => { if (!on && e.target.matches(':focus-visible')) select(r.key) }}>
    <button className="cu-main" onClick={pick} onDoubleClick={() => openRow(r)}>
      <span className="cu-face">{item && hasMessage(item) ? <Avatar {...faceOf(item.message, u)} size={32} presence={item.channel.kind === 'dm' ? u?.presence : undefined} /> : c ? <ChannelIcon kind={c.kind} size={18} /> : item?.type === 'upgrade' ? <Milestone size={18} aria-hidden /> : item?.type === 'card' ? <SquareKanban size={18} aria-hidden /> : <ListChecks size={18} aria-hidden />}{c?.kind === 'dm' && <Avatar user={get().users[c.memberIds.find((i) => i !== get().me?.id) ?? '']} size={26} />}</span>
      <span className="cu-text"><span className="cu-line"><span className="cu-who truncate"><b>{d.who}</b>{d.does && <span className="muted"> {d.does}</span>}</span>{c && c.edited > 0 && <span className="cu-changed num">{c.edited >= MOST_EDITS ? c.edited + '+' : c.edited} changed</span>}{c && c.unread > 0 && !onlyChanged(r) && <span className="cu-n num">{c.unread > 99 ? '99+' : c.unread}<span className="sr"> unread</span></span>}{d.at && <time className="cu-at num" dateTime={d.at} title={full(d.at)}>{stamp(d.at)}</time>}</span>
        {(d.where || urgent) && <span className="cu-where">{urgent && <span className={'cu-urgent ' + urgent}>{urgent === 'urgent' ? 'Urgent' : 'Important'}</span>}{d.where}</span>}
        <span className="cu-snip">{d.text}</span></span>
    </button>
    <span className="cu-act">{item?.type === 'ack' ? <IconButton small label="Acknowledge" shortcut="A" onClick={() => void acknowledge(r)}><CheckCheck size={16} /></IconButton> : <IconButton small label={onlyChanged(r) ? 'Mark as seen' : r.kind === 'channel' ? 'Mark read' : 'Done'} shortcut="E" onClick={() => void done(r)}><Check size={16} /></IconButton>}</span>
  </li>
}

function Reviewed() {
  const history = useReviewed()
  const channels = useStore((s) => s.channels), user = useStore((s) => s.me?.id)
  const rows = history.rows.filter((r) => channels[r.channelId]?.role)
  if (history.user !== user || !rows.length) return null
  return <details className="cu-reviewed">
    <summary>Reviewed this session ({rows.length})</summary>
    {rows.map((row) => <button className="sh-pick" key={row.id} onClick={() => go('/m/' + row.id)}>
      <Check size={15} aria-hidden />{channelTitle(channels[row.channelId])}
      <span className="small muted">Open message</span>
    </button>)}
  </details>
}

function Clear({ rest }: { rest: number }) {
  const fresh = useStore((s) => !s.me?.isGuest && Object.values(s.channels).filter((c) => c.teamId).length < 2)
  return <div className="cu-clear">
    {!rest && <Landscape scene="harbour" />}
    {!rest && <CircleCheckBig className="cu-medal" size={32} aria-hidden />}
    <h2 tabIndex={-1}>Nothing is waiting on you</h2>
    <p className="muted">{rest ? 'There is more to read below when you have time.' : 'You have read everything.'}</p>
    {!rest && <div className="row">
      {fresh ? <><Button onClick={() => openDialog({ kind: 'channel-browse' })}>Browse channels</Button><Button onClick={showAround}>Show me around</Button></>
        : <><Button onClick={() => openDialog({ kind: 'switcher' })}>Find a conversation</Button><Button kind="quiet" onClick={() => go('/saved')}>View saved</Button></>}
    </div>}
    {!rest && <Reviewed />}
  </div>
}

function Detail({ r, back, onEscape }: { r: Row; back?: () => void; onEscape: () => void }) {
  const d = describe(r); const i = r.kind === 'item' ? r.item : null; const m = i && hasMessage(i) ? i.message : r.kind === 'channel' ? r.latest : null; const ch = r.kind === 'channel' ? r.channelId : i && hasMessage(i) ? i.channel.id : null
  const c = useStore((s) => (ch ? s.channels[ch] : undefined)); const inThread = !!m?.rootId; const kind = c?.kind
  // Put the instructions beside an acknowledgement request without marking the thread read.
  const [switched, switchView] = useState(false), [peeking, peek] = useState(false)
  const live = useStore((s) => m && s.messages[m.id]) ?? m
  const root = useStore((s) => m?.rootId && s.messages[m.rootId])
  const canPeek = !!(inThread || (live?.replyCount && c?.teamId))
  const showThread = canPeek && ((inThread || i?.type === 'ack') !== (switched !== peeking))
  const canSave = !!live && !live.burnSeconds && !live.burned && !live.deletedAt && live.kind === 'user'
  const save = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    function hold(e: KeyboardEvent) {
      if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || typing(e) || e.isComposing) return
      const el = e.target as HTMLElement
      if (el.closest('.side, .panel, .ctx-list [data-row], a, button:not(.cu-main)')) return
      if (e.key === ' ' && canPeek) { e.preventDefault(); if (!e.repeat) peek(true) }
      if (e.key.toLowerCase() === 's' && canSave) { e.preventDefault(); if (!e.repeat) save.current?.click() }
    }
    const stop = () => peek(false)
    const release = (e: KeyboardEvent) => { if (e.key === ' ') stop() }
    addEventListener('keydown', hold); addEventListener('keyup', release); addEventListener('blur', stop)
    return () => { removeEventListener('keydown', hold); removeEventListener('keyup', release); removeEventListener('blur', stop) }
  }, [canPeek, canSave])
  const around: Around | null = m && ch ? { channelId: ch, rootId: showThread ? m.rootId ?? m.id : null, seq: !showThread && root ? root.seq : m.seq, messageId: !showThread && inThread ? m.rootId : m.id, replyTo: m.rootId ?? (r.kind === 'channel' || kind === 'dm' || kind === 'group' ? null : m.id) } : null
  const title = c ? (showThread ? `Thread in ${channelTitle(c)}` : channelTitle(c)) : d.who
  return <>
    <header className="view-head">{back && <IconButton label="Back to the list" onClick={back}><ArrowLeft size={18} /></IconButton>}<h2 className="grow truncate">{kind && !showThread && <ChannelIcon kind={kind} size={16} />}{title}</h2>
      {c?.teamId && <Landscape place={c.id} />}
      {canPeek && <IconButton label={showThread ? 'Show channel context' : 'Show thread'} side="bottom" shortcut="Space" onClick={() => { switchView(!switched); peek(false) }}>
        {showThread ? <Hash size={17} /> : <MessagesSquare size={17} />}
      </IconButton>}
      <Button small kind="quiet" onClick={() => openRow(r)} title="Enter">Open</Button>
      {i?.type !== 'ack' && i?.type !== 'upgrade' && <Button small kind="primary" title="E" onClick={() => void done(r)}><Check size={15} aria-hidden />{onlyChanged(r) ? 'Mark as seen' : r.kind === 'channel' ? 'Mark read' : 'Done'}</Button>}</header>
    {c?.teamId && <Landscape place={c.id} banner />}
    {canSave && live && <div className="cu-tools">
      <FollowUp message={live} />
      <button ref={save} className="btn quiet sm" type="button" aria-pressed={!!live.saved} title="Save for later (S)" onClick={(e) => void toggleSaved(live, e.currentTarget)}>
        {live.saved ? <BookmarkCheck size={16} /> : <Bookmark size={16} />}{live.saved ? 'Saved' : 'Save'}
      </button>
    </div>}
    {around ? <Context around={around} onEscape={onEscape} onSent={i?.type === 'ack' ? undefined : () => void done(r, 'Replied and cleared.').catch(fail)} />
      : i?.type === 'task' ? <div className="cu-embed"><Suspense fallback={<Wait />}><RunPanel runId={i.runId} /></Suspense></div>
      : i?.type === 'upgrade' ? <div className="cu-embed"><Suspense fallback={<Wait />}><UpgradeEmbed id={i.upgradeId} /></Suspense></div>
      : r.kind === 'channel' && onlyChanged(r) ? <Changes channelId={r.channelId} />
      : <div className="page"><p className={cx('muted', d.text.startsWith('Was') && 'sh-warn-text')}>{d.text}</p><p>{d.where}</p></div>}
  </>
}
