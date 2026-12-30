// Keeps a message list still while things change around it. The browser's own anchoring is off: this runs before each
// paint, after layout, so rows added above, pictures and expanding blocks never move what is being read.
import { useLayoutEffect, useMemo, useRef, type RefObject } from 'react'

export interface Scroller {
  box: RefObject<HTMLDivElement | null>; body: RefObject<HTMLDivElement | null>
  /** Read the position after a scroll. */
  note(): void
  /** Put the position back after a change. */
  hold(): void
  toEnd(): void
  /** Bring a row to a place in the window, 0 = top, 1 = bottom. */
  toRow(el: HTMLElement, place: number): void
  /** Resume a parked row at its former vertical offset. */
  resume(el: HTMLElement, offset: number): void
  atEnd(): boolean
  firstVisible(): HTMLElement | null
}
const SLACK = 40
export function useScroller(follow: () => boolean, moved?: () => void): Scroller {
  const box = useRef<HTMLDivElement>(null), body = useRef<HTMLDivElement>(null)
  const f = useRef(follow), m = useRef(moved); f.current = follow; m.current = moved
  const s = useMemo<Scroller>(() => {
    let end = false, at = 0, marks: { el: Element; top: number }[] = []
    const rows = () => body.current!.children
    const first = () => { const r = rows(), top = box.current!.getBoundingClientRect().top; let lo = 0, hi = r.length; while (lo < hi) { const mid = (lo + hi) >> 1; if (r[mid].getBoundingClientRect().bottom > top + 1) hi = mid; else lo = mid + 1 } return lo }
    const note = () => {
      const b = box.current; if (!b || !body.current) return
      end = f.current() && b.scrollHeight - b.scrollTop - b.clientHeight < SLACK
      at = b.scrollTop; const top = b.getBoundingClientRect().top, r = rows(); marks = []
      for (let i = first(); i < r.length && marks.length < 12; i++) marks.push({ el: r[i], top: r[i].getBoundingClientRect().top - top })
    }
    const hold = () => {
      const b = box.current; if (!b || !body.current) return
      if (end) { if (b.scrollHeight - b.scrollTop - b.clientHeight > 0.5) b.scrollTop = b.scrollHeight }
      else {
        // The row being used stays put. Otherwise the second row does: the top one can change height out of sight, as when it joins the group above it.
        const live = marks.filter((x) => x.el.isConnected && x.el.parentElement === body.current), used = document.activeElement?.closest('[data-mid]')
        const k = live.find((x) => x.el === used && x.top < b.clientHeight) ?? live.find((x, i) => i > 0 && x.top < b.clientHeight * 0.8) ?? live[0]
        if (k) { const d = k.el.getBoundingClientRect().top - b.getBoundingClientRect().top - k.top + (b.scrollTop - at); if (Math.abs(d) > 0.5) { const was = b.scrollTop; b.scrollTop += d; at += b.scrollTop - was } }
      }
      m.current?.()
    }
    return { box, body, note, hold, atEnd: () => end, firstVisible: () => (body.current && box.current ? (rows()[first()] as HTMLElement) ?? null : null),
      toEnd() { const b = box.current; if (!b) return; b.scrollTop = b.scrollHeight; note(); m.current?.() },
      resume(el, offset) {
        const b = box.current
        if (!b) return
        const r = el.getBoundingClientRect(), w = b.getBoundingClientRect()
        // Keep some of the anchor visible if the viewport, density or row height changed.
        const y = Math.min(Math.max(0, w.height - 16), Math.max(16 - r.height, offset))
        b.scrollTop += r.top - w.top - y
        note(); m.current?.()
      },
      toRow(el, place) { const b = box.current; if (!b) return; const go = () => { const r = el.getBoundingClientRect(), w = b.getBoundingClientRect(); b.scrollTop += r.top - w.top - Math.max(0, (w.height - r.height) * place) }; go(); go(); note(); m.current?.() } }
  }, [])
  useLayoutEffect(() => { const o = new ResizeObserver(() => s.hold()); o.observe(s.box.current!); o.observe(s.body.current!); return () => o.disconnect() }, [s])
  return s
}
/** Rows are laid out once in full, and only then skipped while off screen. Each keeps the height it had: without it the
 * browser takes a guess for a frame, the list is suddenly shorter, and the place in it is lost. */
export function settle(body: HTMLElement | null) {
  requestAnimationFrame(() => requestAnimationFrame(() => {
    const rows = [...(body?.querySelectorAll<HTMLElement>(':scope > :not([data-settled])') ?? [])], tall = rows.map((r) => r.offsetHeight)
    rows.forEach((r, i) => { if (tall[i]) r.style.containIntrinsicBlockSize = `auto ${tall[i]}px`; r.dataset.settled = '' })
  }))
}

/** Only a single new arrival at the live end. Opening a timeline, paging
 * through history or replacing a local id with its receipt stays still. */
export function useIncoming(body: RefObject<HTMLElement | null>, ids: string[] | null) {
  const previous = useRef<string[] | null>(null)
  useLayoutEffect(() => {
    const old = previous.current
    previous.current = ids
    if (!ids || !old || ids.length !== old.length + 1 || ids.at(-2) !== old.at(-1)) return
    const tail = body.current?.lastElementChild
    const row = tail?.classList.contains('host') ? tail.lastElementChild : tail
    if (row instanceof HTMLElement && row.dataset.mid === ids.at(-1)) {
      row.dataset.arrived = ''
      setTimeout(() => delete row.dataset.arrived, 200)
    }
  }, [body, ids])
}
