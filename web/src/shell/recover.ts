// A page from before an upgrade asks for files the new servers do not have. Loading the page again fixes that,
// so it happens by itself when nothing on screen can be lost. During a rolling upgrade an old server may still answer
// the first try, so there are three, further and further apart.
import { reload } from '@/lib/host'
import { hasUnsent } from '@/state/store'

const KEY = 'idaten.reloads', WAIT = [0, 2000, 6000]
let going = false
/** True when the page is about to load again. */
export function recover() {
  if (going) return true
  if (hasUnsent() || document.querySelector('[role="dialog"], [contenteditable="true"]')) return false
  let past: number[] = []; try { past = (JSON.parse(sessionStorage.getItem(KEY) ?? '[]') as number[]).filter((t) => Date.now() - t < 60_000) } catch { /* start over */ }
  if (past.length >= WAIT.length) return false
  sessionStorage.setItem(KEY, JSON.stringify([...past, Date.now()])); going = true; setTimeout(() => reload(), WAIT[past.length]); return true
}
