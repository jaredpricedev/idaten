import { useEffect, useLayoutEffect, useReducer, useRef } from 'react'
import { Undo2 } from 'lucide-react'
import { useDelayed, type Pending } from '@/state/delayed'
import { useStore } from '@/state/store'
import './delayed.css'

/** Stays reachable if a thread or conversation closes during its undo window. */
export function DelayedSends() {
  const queue = useDelayed((s) => s.queue)
  const user = useStore((s) => s.me?.id)
  useEffect(() => {
    for (const x of queue) if (x.userId !== user) x.cancel()
  }, [queue, user])
  if (!queue.length) return null
  return <div className="send-holds" role="region" aria-label="Messages waiting to send">
    {queue.filter((x) => x.userId === user).map((x) => <Countdown key={x.key} pending={x} />)}
  </div>
}

function Countdown({ pending }: { pending: Pending }) {
  const bar = useRef<HTMLDivElement>(null)
  const [, tick] = useReducer((n) => n + 1, 0)
  useLayoutEffect(() => {
    const timer = setInterval(tick, 250)
    const el = bar.current
    return () => {
      clearInterval(timer)
      // Never pull focus away from a conversation or dialog opened in the meantime.
      if (el?.contains(document.activeElement)) requestAnimationFrame(() => {
        if (document.activeElement === document.body) document.querySelector<HTMLTextAreaElement>(`textarea[data-draft="${CSS.escape(pending.key)}"]`)?.focus()
      })
    }
  }, [pending])
  return <div className="send-hold" ref={bar} onKeyDown={(e) => {
    if (e.key === 'Escape') { e.stopPropagation(); pending.cancel() }
  }}>
    <span className="truncate" role="status">Sending to {pending.channel}</span>
    <time className="num" role="timer">{Math.max(0, Math.ceil((pending.deadline - Date.now()) / 1000))}s</time>
    <button type="button" onClick={pending.send}>Send now</button>
    <button type="button" autoFocus onClick={pending.cancel} aria-label="Undo send"><Undo2 size={15} aria-hidden />Undo</button>
  </div>
}
