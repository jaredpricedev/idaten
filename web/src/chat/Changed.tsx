// What changed in messages I had already read: the line at the top of a channel, the list behind it, and when a change counts as seen.
import * as P from '@radix-ui/react-popover'
import { X } from 'lucide-react'
import { useEffect, useRef, useState, type KeyboardEvent, type RefObject } from 'react'
import type { ID, Message, MyChannel } from '@/api/types'
import { navigate } from 'wouter/use-browser-location'
import { plain } from '@/catchup/text'
import { full, stamp } from '@/lib/time'
import { changedLine, newestFirst, unseen, type Edit } from '@/state/changes'
import { displayName, faceOf, get, inView, loadEdits, sawAllEdits, sawEdit, useStore, watchEdits } from '@/state/store'
import { Avatar, IconButton, cx, edge } from '@/ui'

const READ_FOR = 1200 // how long a changed message has to be in front of me before it counts as seen
const none: ReadonlySet<string> = new Set()
const keyOf = (x: Edit) => x.id + x.at // the same message changed again is a new change

/** Asks for the changes only if there are any, and only once the messages are on screen. */
export function useEdits(c: MyChannel | undefined, ready: boolean) {
  const id = c?.role ? c.id : undefined, more = useStore((s) => !!id && (s.channels[id]?.edited ?? 0) > unseen(s.edits[id]))
  useEffect(() => (id ? watchEdits(id) : undefined), [id])
  useEffect(() => { if (id && ready && more) void loadEdits(id) }, [id, ready, more])
}

/** Counts a change as seen after it has been in view for a moment, in a window that is in use. */
export function useSeen(el: RefObject<HTMLElement | null>, m: Message | null) {
  const id = m?.id, ch = m?.channelId, at = m?.editedAt
  useEffect(() => {
    if (!id || !ch || !el.current) return
    let near = false, timer = 0
    const plan = () => { clearTimeout(timer); if (near && document.hasFocus() && !document.hidden && !get().edits[ch]?.[id]?.seen) timer = window.setTimeout(() => { const x = get().messages[id]; if (x && inView(id)) sawEdit(x); plan() }, READ_FOR) }
    const o = new IntersectionObserver((l) => { near = !!l.at(-1)?.isIntersecting; plan() }); o.observe(el.current)
    addEventListener('focus', plan); document.addEventListener('visibilitychange', plan)
    return () => { clearTimeout(timer); o.disconnect(); removeEventListener('focus', plan); document.removeEventListener('visibilitychange', plan) }
  }, [id, ch, at, el])
}

/** "2 messages changed since you read them". It lies over the messages, so nothing moves when it comes or goes, and it
 * stays until it is used, put away, or passed by after everything in it was in view. */
export function ChangedBar({ ch, box, go, listing, setListing }: { ch: ID; box: RefObject<HTMLElement | null>; go: (id: ID, keys: boolean) => void; listing: boolean; setListing: (on: boolean) => void }) {
  const edits = useStore((s) => s.edits[ch]), [done, setDone] = useState(none), [visited, setVisited] = useState(none)
  const list = newestFirst(edits).filter((x) => !done.has(keyOf(x))), now = useRef(list); now.current = list
  const opened = useRef(false), chosen = useRef<{ id: ID; keys: boolean } | null>(null)
  const finish = () => { opened.current = false; setDone((d) => new Set([...d, ...now.current.map(keyOf)])) }
  useEffect(() => { const b = box.current; if (!b) return; const f = () => { if (now.current.length && !opened.current && now.current.every((x) => x.seen)) finish() }; b.addEventListener('scroll', f, { passive: true }); return () => b.removeEventListener('scroll', f) }, [box])
  const empty = !list.length; useEffect(() => { if (empty && listing) setListing(false) }, [empty, listing, setListing])
  if (empty) return null
  const show = (on: boolean) => {
    setListing(on); if (on) { opened.current = true; chosen.current = null; void sawAllEdits(ch); return }
    if (!chosen.current) finish() // read in the list itself
  }
  const choose = (x: Edit, keys: boolean) => { const been = new Set([...visited, keyOf(x)]); chosen.current = { id: x.id, keys }; setVisited(been); setListing(false); if (list.every((y) => been.has(keyOf(y)))) finish(); go(x.id, keys) }
  return <P.Root open={listing} onOpenChange={show}><P.Anchor asChild><div className="tl-top changed">
    <span className="truncate" role="status">{changedLine(list.length)}</span>
    <P.Trigger asChild><button type="button" className="link-btn">Show</button></P.Trigger>
    <IconButton small label="Mark as seen" onClick={() => void sawAllEdits(ch, true)}><X size={15} /></IconButton></div></P.Anchor>
    <P.Portal><P.Content className="menu changed-list" align="center" sideOffset={8} collisionPadding={edge()} aria-label="Messages that changed" onKeyDown={arrows} onCloseAutoFocus={(e) => { if (chosen.current || !now.current.length) e.preventDefault() }}>
      <ul>{list.map((x) => <li key={x.id}><Change x={x} been={visited.has(keyOf(x))} choose={(keys) => choose(x, keys)} /></li>)}</ul>
    </P.Content></P.Portal></P.Root>
}
/** The same list on its own, for a channel in Catch up. Looking at it there leaves it on the list until it is marked as seen. */
export function Changes({ channelId: ch }: { channelId: ID }) {
  const c = useStore((s) => s.channels[ch]), edits = useStore((s) => s.edits[ch]); useEdits(c, true)
  const open = (x: Edit) => navigate('/m/' + x.id)
  return <div className="changed-page scroll" onKeyDown={arrows}><ul>{newestFirst(edits).map((x) => <li key={x.id}><Change x={x} been={false} choose={() => open(x)} /></li>)}</ul></div>
}
function arrows(e: KeyboardEvent<HTMLElement>) {
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
  const l = [...e.currentTarget.querySelectorAll<HTMLElement>('button')], i = l.indexOf(document.activeElement as HTMLElement); e.preventDefault(); l[Math.max(0, Math.min(l.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))]?.focus()
}
/** Who, when, where, and the words as they are now. */
function Change({ x, been, choose }: { x: Edit; been: boolean; choose: (keys: boolean) => void }) {
  const m = useStore((s) => s.messages[x.id]), user = useStore((s) => (m ? s.users[m.userId] : undefined)), root = useStore((s) => (m?.rootId ? s.messages[m.rootId] : undefined)), asker = useStore((s) => (root ? root.props.overrideName || displayName(s.users[root.userId]) : ''))
  if (!m) return null
  return <button type="button" className={cx('changed-row', been && 'been')} onClick={(e) => choose(e.detail === 0)}>
    <Avatar {...faceOf(m, user)} size={28} />
    <span className="changed-text"><span className="changed-who"><b className="truncate">{m.props.overrideName || displayName(user)}</b><time className="num" dateTime={x.at} title={full(x.at)}>{stamp(x.at)}</time></span>
      <span className="changed-where truncate">{!m.rootId ? 'In the channel' : root ? `In reply to ${asker}: ${plain(root)}` : 'In a thread'}</span>
      <span className="changed-body">{plain(m) || 'The text was removed'}</span></span>
  </button>
}
