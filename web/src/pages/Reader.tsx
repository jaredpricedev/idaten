import { useEffect, useRef, type KeyboardEvent, type MouseEvent } from 'react'
import { Markdown } from '@/lib/markdown'
import { PageCard } from './PageCard'
import { pageLinks, scan } from './md'

export function Reader({ source, pageId, canEdit, onTask }: { source: string; pageId: string; canEdit: boolean; onTask: (pos: number, done: boolean) => void }) {
  const host = useRef<HTMLDivElement>(null)
  // The renderer draws task boxes as pictures; make them controls when this person may edit.
  useEffect(() => {
    const el = host.current!
    const dress = () => el.querySelectorAll<HTMLElement>('.md-check').forEach((b) => {
      const done = b.classList.contains('on')
      const attrs: Record<string, string> = canEdit
        ? { role: 'checkbox', tabindex: '0', 'aria-checked': String(done), 'aria-label': b.closest('li')?.textContent?.trim().slice(0, 120) || 'Task' }
        : {}
      for (const [k, v] of Object.entries(attrs)) if (b.getAttribute(k) !== v) b.setAttribute(k, v)
    })
    dress()
    const seen = new MutationObserver(dress)
    seen.observe(el, { childList: true, subtree: true })
    return () => seen.disconnect()
  }, [canEdit])
  const toggle = (e: MouseEvent | KeyboardEvent) => {
    const b = e.target as HTMLElement
    if (!canEdit || !b.classList.contains('md-check')) return
    e.preventDefault()
    const i = [...host.current!.querySelectorAll('.md-check')].indexOf(b)
    const task = scan(source).tasks[i]
    if (!task) return
    onTask(task.pos, !task.done)
    requestAnimationFrame(() => setTimeout(() => host.current?.querySelectorAll<HTMLElement>('.md-check')[i]?.focus(), 150))
  }
  const links = pageLinks(source).filter((id) => id !== pageId)
  return <div className="pg-read">
    <div ref={host} onClick={toggle} onKeyDown={(e) => { if (e.key === ' ' || e.key === 'Enter') toggle(e) }}>{source.trim() ? <Markdown text={source} /> : <p className="muted">This page is empty.</p>}</div>
    {!!links.length && <section aria-label="Linked pages" className="pg-linked"><h2>Linked pages</h2>{links.map((id) => <PageCard key={id} pageId={id} />)}</section>}
  </div>
}
