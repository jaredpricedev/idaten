import { useMemo, useState, type DragEvent, type KeyboardEvent } from 'react'
import { ChevronDown, ChevronRight, Ellipsis, FileText, Plus } from 'lucide-react'
import type { ID, Page } from '@/api/types'
import { Menu, cx } from '@/ui'

export const TEMPLATES = [['blank', 'Blank page'], ['meeting', 'Meeting notes'], ['runbook', 'Runbook'], ['incident-review', 'Incident review'], ['decision', 'Decision record']] as const

export interface TreeActions {
  open: (p: Page) => void
  create: (parentId: ID | null, template: string) => void
  move: (p: Page, parentId: ID | null, position: number) => void
  rename: (p: Page, title: string) => void
  emoji: (p: Page) => void
  archive: (p: Page) => void
}

export const childrenOf = (pages: Page[]) => {
  const ids = new Set(pages.map((p) => p.id))
  const m = new Map<ID | null, Page[]>()
  for (const p of pages) {
    const k = p.parentId && ids.has(p.parentId) ? p.parentId : null
    m.set(k, [...(m.get(k) ?? []), p])
  }
  for (const l of m.values()) l.sort((a, b) => a.position - b.position || a.title.localeCompare(b.title))
  return m
}
/** A position that puts a page at index i among siblings (which must not include it). */
const between = (l: Page[], i: number) => (!l.length ? 1 : i <= 0 ? l[0].position - 1 : i >= l.length ? l[l.length - 1].position + 1 : (l[i - 1].position + l[i].position) / 2)

export function PageTree({ pages, current, canEdit, actions }: { pages: Page[]; current?: ID; canEdit: boolean; actions: TreeActions }) {
  const kids = useMemo(() => childrenOf(pages), [pages])
  const [closed, setClosed] = useState<Set<ID>>(new Set())
  const [renaming, setRenaming] = useState<ID | null>(null)
  const [drop, setDrop] = useState<{ id: ID; where: 'before' | 'inside' | 'after' } | null>(null)
  const [focus, setFocus] = useState<ID | null>(null)

  const visible: { p: Page; depth: number; index: number; size: number }[] = []
  const walk = (parent: ID | null, depth: number) => (kids.get(parent) ?? []).forEach((p, index, l) => {
    visible.push({ p, depth, index, size: l.length })
    if (!closed.has(p.id)) walk(p.id, depth + 1)
  })
  walk(null, 0)
  const tabStop = visible.find((v) => v.p.id === (focus ?? current))?.p.id ?? visible[0]?.p.id

  const siblings = (p: Page) => kids.get(p.parentId && pages.some((x) => x.id === p.parentId) ? p.parentId : null) ?? []
  const shift = (p: Page, by: -1 | 1) => {
    const l = siblings(p), i = l.indexOf(p)
    if (i + by < 0 || i + by >= l.length) return
    actions.move(p, p.parentId, between(l.filter((x) => x !== p), i + by))
  }
  const indent = (p: Page) => {
    const l = siblings(p), prev = l[l.indexOf(p) - 1]
    if (!prev) return
    setClosed((c) => { const n = new Set(c); n.delete(prev.id); return n })
    const under = kids.get(prev.id) ?? []
    actions.move(p, prev.id, between(under, under.length))
  }
  const outdent = (p: Page) => {
    const parent = pages.find((x) => x.id === p.parentId)
    if (!parent) return
    const l = siblings(parent)
    actions.move(p, parent.parentId, between(l, l.indexOf(parent) + 1))
  }
  const focusRow = (id?: ID) => { if (id) { setFocus(id); document.getElementById('pg-row-' + id)?.focus() } }
  const toggle = (id: ID, shut: boolean) => setClosed((c) => { const n = new Set(c); if (shut) n.add(id); else n.delete(id); return n })

  const key = (e: KeyboardEvent, p: Page) => {
    if (e.target !== e.currentTarget) return
    const i = visible.findIndex((v) => v.p.id === p.id)
    const has = !!kids.get(p.id)?.length
    const act = e.altKey && canEdit
      ? { ArrowUp: () => shift(p, -1), ArrowDown: () => shift(p, 1), ArrowRight: () => indent(p), ArrowLeft: () => outdent(p) }[e.key]
      : {
        ArrowDown: () => focusRow(visible[i + 1]?.p.id), ArrowUp: () => focusRow(visible[i - 1]?.p.id),
        ArrowRight: () => (closed.has(p.id) ? toggle(p.id, false) : has ? focusRow(visible[i + 1]?.p.id) : undefined),
        ArrowLeft: () => (has && !closed.has(p.id) ? toggle(p.id, true) : focusRow(p.parentId ?? undefined)),
        Enter: () => actions.open(p), F2: () => canEdit && setRenaming(p.id), Home: () => focusRow(visible[0]?.p.id), End: () => focusRow(visible.at(-1)?.p.id),
      }[e.key]
    if (act) { e.preventDefault(); act(); if (e.altKey) requestAnimationFrame(() => focusRow(p.id)) }
  }

  const dragOver = (e: DragEvent, p: Page) => {
    if (!canEdit || !e.dataTransfer.types.includes('text/muster-page')) return
    e.preventDefault()
    const r = e.currentTarget.getBoundingClientRect(), y = (e.clientY - r.top) / r.height
    setDrop({ id: p.id, where: y < 0.3 ? 'before' : y > 0.7 ? 'after' : 'inside' })
  }
  const dropped = (e: DragEvent, target: Page) => {
    e.preventDefault()
    const p = pages.find((x) => x.id === e.dataTransfer.getData('text/muster-page'))
    const where = drop?.where ?? 'inside'
    setDrop(null)
    if (!p || p === target) return
    for (let up: Page | undefined = target; up; up = pages.find((x) => x.id === up!.parentId)) if (up === p) return // not under itself
    if (where === 'inside') { const l = (kids.get(target.id) ?? []).filter((x) => x !== p); actions.move(p, target.id, between(l, l.length)); toggle(target.id, false) }
    else { const l = siblings(target).filter((x) => x !== p); actions.move(p, target.parentId, between(l, l.indexOf(target) + (where === 'after' ? 1 : 0))) }
  }

  return <ul className="pg-tree" role="tree" aria-label="Pages">
    {visible.map(({ p, depth, index, size }) => {
      const has = !!kids.get(p.id)?.length
      return <li key={p.id} id={'pg-row-' + p.id} role="treeitem" aria-level={depth + 1} aria-posinset={index + 1} aria-setsize={size} aria-selected={p.id === current} aria-expanded={has ? !closed.has(p.id) : undefined}
        tabIndex={p.id === tabStop ? 0 : -1} className={cx('pg-row', p.id === current && 'on', drop?.id === p.id && 'drop-' + drop.where)} style={{ paddingLeft: 6 + depth * 16 }}
        draggable={canEdit && renaming !== p.id} onDragStart={(e) => { e.dataTransfer.setData('text/muster-page', p.id); e.dataTransfer.effectAllowed = 'move' }}
        onDragOver={(e) => dragOver(e, p)} onDragLeave={() => setDrop(null)} onDrop={(e) => dropped(e, p)} onKeyDown={(e) => key(e, p)} onFocus={() => setFocus(p.id)} onClick={() => actions.open(p)}>
        {has ? <button type="button" className="pg-twist" tabIndex={-1} aria-label={closed.has(p.id) ? 'Show subpages' : 'Hide subpages'} onClick={(e) => { e.stopPropagation(); toggle(p.id, !closed.has(p.id)) }}>{closed.has(p.id) ? <ChevronRight size={14} /> : <ChevronDown size={14} />}</button> : <span className="pg-twist" />}
        <span className="pg-emoji" aria-hidden>{p.emoji || <FileText size={15} />}</span>
        {renaming === p.id
          ? <input className="input pg-rename" autoFocus defaultValue={p.title} aria-label="Page title" maxLength={200} onClick={(e) => e.stopPropagation()} onFocus={(e) => e.target.select()}
              onBlur={(e) => { setRenaming(null); if (e.target.value.trim() && e.target.value.trim() !== p.title) actions.rename(p, e.target.value.trim()) }}
              onKeyDown={(e) => { if (e.key === 'Enter') e.currentTarget.blur(); if (e.key === 'Escape') { e.currentTarget.value = p.title; e.currentTarget.blur() } }} />
          : <span className="grow truncate">{p.title}</span>}
        {canEdit && <span className="pg-acts" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
          <Menu align="end" trigger={<button type="button" className="icon-btn sm" aria-label={`Actions for ${p.title}`}><Ellipsis size={15} /></button>} items={[
            { label: 'Add a subpage', icon: <Plus size={15} />, onSelect: () => { toggle(p.id, false); actions.create(p.id, 'blank') } },
            { label: 'Rename', shortcut: 'F2', onSelect: () => setTimeout(() => setRenaming(p.id), 0) },
            { label: 'Change emoji', onSelect: () => actions.emoji(p) },
            'sep',
            { label: 'Move up', shortcut: 'Alt ↑', disabled: index === 0, onSelect: () => shift(p, -1) },
            { label: 'Move down', shortcut: 'Alt ↓', disabled: index === size - 1, onSelect: () => shift(p, 1) },
            { label: 'Nest under the page above', shortcut: 'Alt →', disabled: index === 0, onSelect: () => indent(p) },
            { label: 'Move out one level', shortcut: 'Alt ←', disabled: !p.parentId, onSelect: () => outdent(p) },
            'sep',
            { label: 'Archive page', danger: true, onSelect: () => actions.archive(p) },
          ]} />
        </span>}
      </li>
    })}
  </ul>
}
