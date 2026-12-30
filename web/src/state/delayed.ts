import { create } from 'zustand'

export interface Pending {
  key: string
  userId: string
  channel: string
  deadline: number
  cancel: () => void
  send: () => void
}

export const useDelayed = create<{ queue: Pending[] }>(() => ({ queue: [] }))
export const hasDelayed = () => useDelayed.getState().queue.length > 0

/** Keep a single countdown per draft, even when the user switches views.
 * The timer does not start a request. Only the winner of send/cancel may do so. */
export function delaySend(key: string, userId: string, channel: string, seconds: number | undefined, deliver: () => void) {
  if (useDelayed.getState().queue.some((x) => x.key === key)) return
  if (!seconds || ![5, 10, 15, 30].includes(seconds)) { deliver(); return }
  const finish = (send: boolean) => {
    if (!useDelayed.getState().queue.includes(entry)) return
    clearTimeout(timer)
    useDelayed.setState((s) => ({ queue: s.queue.filter((x) => x !== entry) }))
    if (send) deliver()
  }
  const entry: Pending = { key, userId, channel, deadline: Date.now() + seconds * 1000, cancel: () => finish(false), send: () => finish(true) }
  const timer = setTimeout(entry.send, seconds * 1000)
  useDelayed.setState((s) => ({ queue: [...s.queue, entry] }))
}
