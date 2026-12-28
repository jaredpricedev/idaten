// Shared by the views that are plain lists: J and K move, Enter opens.
import { useEffect, type ReactNode, type RefObject } from 'react'
import { typing } from '@/shell/hooks'
export function useListKeys(ref: RefObject<HTMLElement | null>, more: Record<string, (row: HTMLElement) => void> = {}) {
  useEffect(() => {
    const f = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || typing(e) || (e.target as HTMLElement).closest('.panel') || ((e.target as HTMLElement).closest('.side') && e.key.length > 1)) return
      const l = [...(ref.current?.querySelectorAll<HTMLElement>('[data-list-row]') ?? [])]; if (!l.length) return; const row = (e.target as HTMLElement).closest<HTMLElement>('[data-list-row]'), i = row ? l.indexOf(row) : -1
      const d = e.key === 'j' || e.key === 'ArrowDown' ? 1 : e.key === 'k' || e.key === 'ArrowUp' ? -1 : 0
      if (d) { e.preventDefault(); const n = l[Math.max(0, Math.min(l.length - 1, i + d))]; n.querySelector<HTMLElement>('[data-open-row]')?.focus({ preventScroll: true }); n.scrollIntoView({ block: 'nearest' }) } else if (row && more[e.key]) { e.preventDefault(); more[e.key](row) }
    }
    addEventListener('keydown', f); return () => removeEventListener('keydown', f)
  })
}
export function Page({ title, actions, children }: { title: string; actions?: ReactNode; children: ReactNode }) { return <><header className="view-head"><h1 className="grow">{title}</h1>{actions}</header><div className="view-body scroll">{children}</div></> }
