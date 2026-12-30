import { ArrowRight, ChevronLeft, ChevronRight, Orbit } from 'lucide-react'
import { useState } from 'react'
import type { ID, Message } from '@/api/types'
import { plain } from '@/catchup/text'
import { clock, dayName } from '@/lib/time'
import { displayName, faceOf, useShared, useStore } from '@/state/store'
import { Avatar, Button, Dialog, IconButton } from '@/ui'
import './constellation.css'

interface Props { root: Message; replies: ID[]; jump: (id: ID) => void }
const PER_PAGE = 7 // 44px touch targets even in a 320px phone dialog

/** Show only the links that actually exist. Every reply belongs to the root. */
function point(index: number, count: number) {
  if (count === 1) return index === 0 ? [30, 36] : [70, 64]
  if (index === 0) return [50, 50]
  const angle = (index - 1) * 2 * Math.PI / count - (count === 2 ? .7 : Math.PI / 2)
  const radius = index % 2 ? 36 : 32
  return [50 + radius * Math.cos(angle), 50 + radius * Math.sin(angle)]
}

export function Constellation({ root, replies, jump }: Props) {
  const enabled = useStore((s) => s.me?.prefs.ultra)
  const [open, toggle] = useState(false)
  if (!enabled || !replies.length || root.deletedAt || root.props.dataRemoved) return null
  return <>
    <IconButton label="Thread constellation" side="bottom" aria-haspopup="dialog" onClick={() => toggle(true)}><Orbit size={18} /></IconButton>
    {open && <ThreadMap root={root} replies={replies} close={() => toggle(false)} jump={jump} />}
  </>
}

function ThreadMap({ root, replies, jump, close }: Props & { close: () => void }) {
  const [start, setStart] = useState(0), [selected, select] = useState(root.id)
  const offset = Math.min(start, Math.floor((replies.length - 1) / PER_PAGE) * PER_PAGE)
  const ids = replies.slice(offset, offset + PER_PAGE)
  const nodes = useShared((s) => [root, ...ids.map((id) => s.messages[id])].filter(Boolean))
  const users = useStore((s) => s.users)
  const current = nodes.find((m) => m.id === selected) ?? root
  const name = (m: Message) => m.props.overrideName || displayName(users[m.userId])
  const label = (m: Message) => m === root ? 'Original message' : 'Reply ' + (offset + ids.indexOf(m.id) + 1)
  const [cx, cy] = point(0, nodes.length - 1)
  const page = (next: number) => { setStart(next); select(replies[next]) }
  const body = current.deletedAt || current.props.dataRemoved ? 'This message was removed.' : current.burnSeconds ? 'This message disappears after reading.' : plain(current) || 'A message without text.'
  return <Dialog title="Thread constellation" open onClose={close} width={640}>
    <div className="stars-layout">
      <div role="group" aria-label="Original message and replies" className="stars-map">
        <svg aria-hidden viewBox="0 0 100 100">
          <path className="stars-sky" d="m15 12h.2m19-4h.2m8 66h.2m34-55h.2m-64 25h.2m17-17h.2m50 56h.2m-9-46h.2m-49 52h.2m6-22h.2m47-8h.2m-10 13h.2m-50 8h.2m44-59h.2" />
          {nodes.map((m, i) => {
            const [x, y] = point(i, nodes.length - 1)
            return i ? <line key={m.id} className={current === m ? 'on' : ''} x1={cx} y1={cy} x2={x} y2={y} /> : null
          })}
        </svg>
        {nodes.map((m, i) => {
          const [x, y] = point(i, nodes.length - 1)
          const title = (i ? '' : 'Start, ') + label(m) + ' by ' + name(m)
          return <button key={m.id} type="button" className="stars-node" aria-label={title} title={title} aria-pressed={current === m}
            style={{ left: x + '%', top: y + '%' }} onClick={() => select(m.id)}>
            <Avatar {...faceOf(m, users[m.userId])} size={i ? 33 : 40} />
            <span className="stars-number num" aria-hidden>{i ? offset + i : 'Start'}</span>
          </button>
        })}
      </div>
      <div className="stars-info">
        <div className="stars-pager">
          {replies.length > PER_PAGE && <IconButton label="Earlier replies" disabled={!offset} onClick={() => page(offset - PER_PAGE)}><ChevronLeft size={17} /></IconButton>}
          <span className="muted small num">{replies.length > PER_PAGE ? `Replies ${offset + 1}–${offset + ids.length} of ${replies.length}` : replies.length === 1 ? '1 reply' : replies.length + ' replies'}</span>
          {replies.length > PER_PAGE && <IconButton label="Later replies" disabled={offset + PER_PAGE >= replies.length} onClick={() => page(offset + PER_PAGE)}><ChevronRight size={17} /></IconButton>}
        </div>
        <div aria-live="polite" aria-atomic="true">
          <p className="stars-label">{label(current)}</p>
          <strong>{name(current)}</strong>
          <p className="small muted">{dayName(current.createdAt)} · {clock(current.createdAt)}</p>
          <p className="stars-excerpt">{body}</p>
        </div>
        <Button kind="primary" onClick={() => { close(); requestAnimationFrame(() => jump(current.id)) }}>Jump to message <ArrowRight size={16} aria-hidden /></Button>
      </div>
    </div>
  </Dialog>
}
