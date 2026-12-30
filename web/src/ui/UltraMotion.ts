import { useEffect, useRef } from 'react'
import type { Reaction } from '@/api/types'
import './ultra-motion.css'

const animated = () => typeof document !== 'undefined' && document.documentElement.dataset.motion === 'ultra' && !document.hidden

/** A new reaction should ripple once, including first-time and remote reactions.
 * Mounting a historical row or receiving a duplicate socket event stays still. */
export function useReactionRipple(reactions: Reaction[]) {
  const group = useRef<HTMLDivElement>(null), previous = useRef(reactions)
  useEffect(() => {
    const before = previous.current
    previous.current = reactions
    if (before === reactions || !group.current || !animated()) return
    const buttons = group.current.querySelectorAll('button.react')
    reactions.forEach((reaction, i) => {
      const old = before.find((r) => r.emoji === reaction.emoji)
      const button = buttons[i]
      if (!button || button.hasAttribute('data-ripple') || (old && reaction.userIds.length <= old.userIds.length)) return
      button.setAttribute('data-ripple', '')
      // Keep the ripple alive across the optimistic update's server echo.
      // A timer clears it even if motion stops before animationend.
      window.setTimeout(() => button.removeAttribute('data-ripple'), 500)
    })
  }, [reactions])
  return group
}

/** Capture the toolbar before it disappears. Start only when Saved succeeds. */
export function bookmarkFrom(id: string, source?: HTMLElement) {
  if (!animated()) return
  const from = source ?? document.querySelector('.item[data-mid="' + CSS.escape(id) + '"] .msg-main')
  if (!from) return
  const rect = from.getBoundingClientRect()
  const x = source ? rect.left + rect.width / 2 : rect.left + 20, y = rect.top + Math.min(rect.height / 2, 20)
  return () => {
    const saved = document.querySelector('.side-views a[href="/saved"] .side-icon')
    if (!saved || !from.isConnected || !animated()) return
    const to = saved.getBoundingClientRect(), tx = to.left + to.width / 2, ty = to.top + to.height / 2
    if (!to.width || !to.height || tx < 0 || ty < 0 || tx > innerWidth || ty > innerHeight || !saved.contains(document.elementFromPoint(tx, ty))) return
    const mark = document.createElement('span')
    mark.setAttribute('aria-hidden', 'true')
    mark.className = 'ultra-flight'
    mark.style.left = x - 16 + 'px'
    mark.style.top = y - 16 + 'px'
    mark.style.setProperty('--dx', tx - x + 'px')
    mark.style.setProperty('--dy', ty - y + 'px')
    document.body.append(mark)
    window.setTimeout(() => mark.remove(), 650)
  }
}
