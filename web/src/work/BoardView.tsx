// A kanban board. Cards move by dragging (pointer, touch by the handle) or from the keyboard: Space picks a card up,
// the arrows move it, Space puts it down, Escape puts it back. On a Jira board a move is a Jira transition.
import { ChevronLeft, GripVertical, MoreHorizontal, Plus, Settings2 } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useSearch } from 'wouter'
import { api, Failure } from '@/api/client'
import type { Board, Card, ID } from '@/api/types'
import { openPanel } from '@/state/panel'
import { on } from '@/state/socket'
import { displayName, need, useStore } from '@/state/store'
import { Button, Flag, IconButton, Input, Menu, Select, ask, cx, toast } from '@/ui'
import { Loading, Person, errText, failed, overdue, shortDay, useLoad, useReloadOn } from './common'
import { BoardForm } from './Boards'
import { CardDialog } from './CardDialog'
import { boardWithCards } from './data'
import { TransitionDialog, type Ask } from './fields'
import { fetchDetail, putIssues } from './jira'
import { LinkJira, TypeIcon } from './JiraControls'

type Column = Board['columns'][number]
type Data = { board: Board; cards: Card[] }
interface Drag { id: ID; columnId: string; index: number; by: 'pointer' | 'keys'; x?: number; y?: number; w?: number }

const inColumn = (cards: Card[], col: string, without?: ID) => cards.filter((c) => c.columnId === col && c.id !== without).sort((a, b) => a.position - b.position || a.id.localeCompare(b.id))
/** A position between the neighbours at this index. */
const positionAt = (list: Card[], index: number) => { const a = list[index - 1]?.position, b = list[index]?.position; return a === undefined ? (b === undefined ? 1 : b - 1) : b === undefined ? a + 1 : (a + b) / 2 }

export function BoardView({ boardId }: { boardId: ID }) {
  const q = useLoad(boardId, () => boardWithCards(boardId))
  useReloadOn(['board.changed'], q.reload, (d) => d.boardId === boardId)
  useEffect(() => {
    const a = on('card.changed', (d: { card: Card }) => { if (d.card.boardId !== boardId) return; need([d.card.assigneeId]); q.set((o) => { const old = o.cards.find((c) => c.id === d.card.id); if (old && old.version > d.card.version) return o; const card = { ...d.card, jira: d.card.jira ?? old?.jira ?? null }; return { ...o, cards: old ? o.cards.map((c) => (c.id === card.id ? card : c)) : [...o.cards, card] } }) })
    const b = on('card.deleted', (d: { id: ID }) => q.set((o) => ({ ...o, cards: o.cards.filter((c) => c.id !== d.id) })))
    const c = on('jira.updated', () => void q.reload())
    return () => { a(); b(); c() }
  }, [boardId, q.set, q.reload])
  useEffect(() => { if (!q.data) return; need(q.data.cards.map((c) => c.assigneeId)); putIssues(q.data.cards.flatMap((c) => (c.jira ? [c.jira] : []))) }, [q.data])
  if (q.error?.code === 'jira_not_linked') return <div className="wk-pad"><p>This board shows Jira issues. Link your Jira account to see them.</p><LinkJira /><Button small onClick={q.reload}>Show the board</Button></div>
  return <Loading q={q}>{(d) => <Kanban key={boardId} data={d} set={q.set} reload={q.reload} />}</Loading>
}

function Kanban({ data: { board, cards }, set, reload }: { data: Data; set: (f: (o: Data) => Data) => void; reload: () => Promise<void> }) {
  const [, go] = useLocation(); const open = new URLSearchParams(useSearch()).get('card')
  const show = (id: ID | null) => go(`/work/boards/${board.id}${id ? '?card=' + id : ''}`, { replace: true })
  const [text, setText] = useState(''); const [who, setWho] = useState(''); const [label, setLabel] = useState('')
  const [drag, setDrag] = useState<Drag | null>(null); const [say, setSay] = useState(''); const [asking, setAsking] = useState<Ask>(); const [settings, setSettings] = useState(false)
  const [moving, setMoving] = useState<Set<ID>>(new Set())
  const me = useStore((s) => s.me!.id)
  const users = useStore((s) => s.users)
  const people = [...new Set(cards.map((c) => c.assigneeId).filter(Boolean) as ID[])].map((id) => ({ id, name: displayName(users[id]) }))
  const labels = [...new Set(cards.flatMap((c) => c.labels))].sort()
  const filtering = !!(text || who || label)
  const match = (c: Card) => (!text || `${c.title} ${c.jiraKey ?? ''} ${c.jira?.summary ?? ''}`.toLowerCase().includes(text.toLowerCase())) && (!who || (who === 'none' ? !c.assigneeId && !c.jira?.assignee : c.assigneeId === who)) && (!label || c.labels.includes(label))
  const cardEl = (id: ID) => document.querySelector<HTMLElement>(`[data-card="${id}"] .wk-bcard-main`)
  const nameOf = (col: string) => board.columns.find((c) => c.id === col)?.name ?? col

  /** Show the move at once; put the card back with the reason if the server (or Jira) refuses. */
  async function move(card: Card, columnId: string, index: number) {
    if (board.kind === 'jira' && card.columnId === columnId) return // the order within a column is Jira's
    const list = inColumn(cards, columnId, card.id); const position = positionAt(list, index)
    if (card.columnId === columnId && inColumn(cards, columnId).findIndex((c) => c.id === card.id) === index) return
    const from = { columnId: card.columnId, position: card.position }
    const place = (p: typeof from) => set((o) => ({ ...o, cards: o.cards.map((c) => (c.id === card.id ? { ...c, ...p } : c)) }))
    place({ columnId, position }); setMoving((m) => new Set(m).add(card.id))
    const send = () => api.post<Card | undefined>(`/cards/${card.id}/move`, { columnId, position })
    const done = (r: Card | undefined) => { if (r?.id) set((o) => ({ ...o, cards: o.cards.map((c) => (c.id === r.id ? { ...r, jira: r.jira ?? c.jira } : c)) })); else void reload() }
    try { done(await send()) }
    catch (e) {
      const col = board.columns.find((c) => c.id === columnId)
      const needs = card.jiraKey && (e as Failure).status !== 0 ? await fetchDetail(card.jiraKey).then((d) => d.transitions.find((t) => col?.statuses?.some((s) => s.toLowerCase() === t.to.toLowerCase()) && t.requiredFields.length), () => undefined) : undefined
      if (needs) {
        setAsking({ issueKey: card.jiraKey!, transition: needs, after: () => void send().then(done, (x) => { failed(x); void reload() }), cancel: () => { place(from); setSay(`${card.title} stays in ${nameOf(from.columnId)}.`) } })
      } else {
        place(from); setSay(`${card.title} went back to ${nameOf(from.columnId)}.`)
        toast(`${card.jiraKey ?? card.title} stays in ${nameOf(from.columnId)}. ${errText(e)}`, { error: true })
      }
    } finally { setMoving((m) => { const n = new Set(m); n.delete(card.id); return n }) }
  }

  // ───── keyboard
  const keyDrag = (e: React.KeyboardEvent, card: Card) => {
    if (e.target !== e.currentTarget) return
    const cols = board.columns; const d = drag?.id === card.id && drag.by === 'keys' ? drag : null
    if (!d) {
      if (e.key === ' ') { e.preventDefault(); if (filtering) return toast('Clear the filters to move cards.'); const index = inColumn(cards, card.columnId).findIndex((c) => c.id === card.id); setDrag({ id: card.id, columnId: card.columnId, index, by: 'keys' }); setSay(`Picked up ${card.title}. Arrows move it, Space puts it down, Escape cancels.`) }
      else if (e.key.startsWith('Arrow')) {
        e.preventDefault()
        const ci = cols.findIndex((c) => c.id === card.columnId); const col = inColumn(cards, card.columnId); const i = col.findIndex((c) => c.id === card.id)
        if (e.key === 'ArrowUp' || e.key === 'ArrowDown') { const next = col[i + (e.key === 'ArrowUp' ? -1 : 1)]; if (next) cardEl(next.id)?.focus() }
        else for (let n = ci + (e.key === 'ArrowLeft' ? -1 : 1); cols[n]; n += e.key === 'ArrowLeft' ? -1 : 1) { const l = inColumn(cards, cols[n].id).filter(match); if (l.length) { cardEl(l[Math.min(i, l.length - 1)].id)?.focus(); break } }
      }
      return
    }
    let { columnId, index } = d
    const ci = cols.findIndex((c) => c.id === columnId); const size = (col: string) => inColumn(cards, col, card.id).length
    if (e.key === 'ArrowUp') index = Math.max(0, index - 1)
    else if (e.key === 'ArrowDown') index = Math.min(size(columnId), index + 1)
    else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') { const n = cols[ci + (e.key === 'ArrowLeft' ? -1 : 1)]; if (n) { columnId = n.id; index = Math.min(index, size(n.id)) } }
    else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); setDrag(null); setSay('Move cancelled.'); return }
    else if (e.key === ' ' || e.key === 'Enter') { e.preventDefault(); setDrag(null); setSay(`${card.title} put down in ${nameOf(columnId)}.`); void move(card, columnId, index); setTimeout(() => cardEl(card.id)?.focus()); return }
    else if (e.key === 'Tab') { setDrag(null); setSay('Move cancelled.'); return }
    else return
    e.preventDefault(); setDrag({ ...d, columnId, index }); setSay(`${nameOf(columnId)}, position ${index + 1} of ${size(columnId) + 1}.`)
  }

  // ───── pointer
  const dragged = useRef(false)
  const pointerDown = (e: React.PointerEvent, card: Card) => {
    const handle = (e.target as HTMLElement).closest('.wk-grip')
    if (e.button !== 0 || filtering || (e.pointerType === 'touch' && !handle) || (!handle && (e.target as HTMLElement).closest('[data-nodrag]'))) return
    const el = (e.currentTarget as HTMLElement); const box = el.getBoundingClientRect(); const x0 = e.clientX, y0 = e.clientY
    let now: Drag | null = null; dragged.current = false
    const at = (ev: PointerEvent) => {
      const col = document.elementFromPoint(ev.clientX, ev.clientY)?.closest<HTMLElement>('[data-col]')
      let columnId = now?.columnId ?? card.columnId, index = now?.index ?? 0
      if (col) { columnId = col.dataset.col!; const others = [...col.querySelectorAll<HTMLElement>('[data-card]')].filter((n) => n.dataset.card !== card.id && !n.classList.contains('ghost')); const i = others.findIndex((n) => { const r = n.getBoundingClientRect(); return ev.clientY < r.top + r.height / 2 }); index = i < 0 ? others.length : i }
      return { columnId, index }
    }
    const moveP = (ev: PointerEvent) => {
      if (!now && Math.hypot(ev.clientX - x0, ev.clientY - y0) < 6) return
      ev.preventDefault(); dragged.current = true
      now = { id: card.id, by: 'pointer', ...at(ev), x: ev.clientX - (x0 - box.left), y: ev.clientY - (y0 - box.top), w: box.width }
      setDrag(now)
      // scroll the columns when the pointer nears an edge
      const s = document.querySelector('.wk-columns'); if (s) { const r = s.getBoundingClientRect(); if (ev.clientX > r.right - 40) s.scrollLeft += 16; else if (ev.clientX < r.left + 40) s.scrollLeft -= 16 }
    }
    const end = (ev: PointerEvent) => {
      removeEventListener('pointermove', moveP); removeEventListener('pointerup', end); removeEventListener('pointercancel', end); removeEventListener('keydown', esc, true)
      if (now && ev.type === 'pointerup') void move(card, now.columnId, now.index)
      setDrag(null)
    }
    const esc = (ev: KeyboardEvent) => { if (ev.key === 'Escape') { now = null; removeEventListener('pointermove', moveP); end(new PointerEvent('pointercancel')) } }
    addEventListener('pointermove', moveP, { passive: false }); addEventListener('pointerup', end); addEventListener('pointercancel', end); addEventListener('keydown', esc, true)
  }

  const current = open ? cards.find((c) => c.id === open) : undefined
  const lifted = drag ? cards.find((c) => c.id === drag.id) : undefined
  return <div className="wk-board">
    <div className="wk-boardbar">
      <Link href="/work/boards" className="wk-back"><ChevronLeft size={16} aria-hidden />Boards</Link>
      <h2 className="truncate">{board.name}</h2>
      <div className="wk-boardfilters" role="group" aria-label="Filter cards">
        <Input aria-label="Filter by text" placeholder="Filter" value={text} onChange={(e) => setText(e.target.value)} />
        <Select aria-label="Filter by assignee" value={who} onChange={(e) => setWho(e.target.value)}><option value="">Anyone</option><option value={me}>Mine</option><option value="none">Unassigned</option>{people.filter((p) => p.id !== me).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}</Select>
        {labels.length > 0 && <Select aria-label="Filter by label" value={label} onChange={(e) => setLabel(e.target.value)}><option value="">All labels</option>{labels.map((l) => <option key={l}>{l}</option>)}</Select>}
        {filtering && <Button small kind="quiet" onClick={() => { setText(''); setWho(''); setLabel('') }}>Clear</Button>}
      </div>
      {board.canEdit && <IconButton label="Board settings" onClick={() => setSettings(true)}><Settings2 size={18} /></IconButton>}
    </div>
    <p className="sr" id="wk-board-help">Enter opens a card. Space picks it up to move it.</p>
    <p className="sr" role="status" aria-live="assertive">{say}</p>
    <div className={cx('wk-columns', drag && 'dragging')}>
      {board.columns.map((col) => {
        const all = inColumn(cards, col.id); const list = all.filter(match)
        const shown: (Card | 'gap')[] = drag ? list.filter((c) => c.id !== drag.id) : [...list]
        if (drag && drag.columnId === col.id) shown.splice(drag.index, 0, 'gap')
        const over = !!col.limit && all.length > col.limit
        return <section key={col.id} className="wk-column" data-col={col.id} aria-label={col.name}>
          <header><h3>{col.name}</h3><span className={cx('num', over ? 'wk-over' : 'muted')}>{col.limit ? `${all.length} of ${col.limit}` : all.length}{over && ' over limit'}</span></header>
          <ol>
            {shown.map((c) => c === 'gap'
              ? (drag!.by === 'keys' && lifted ? <li key="gap" className="wk-bcard lifted" data-card={lifted.id}><CardFace card={lifted} holding onKeyDown={(e) => keyDrag(e, lifted)} autoFocus /></li> : <li key="gap" className="wk-gapmark ghost" aria-hidden />)
              : <li key={c.id} data-card={c.id} className={cx('wk-bcard', overdue(c.dueOn) && !c.doneAt && c.assigneeId === me && 'needs', moving.has(c.id) && 'busy')} onPointerDown={(e) => pointerDown(e, c)}>
                <CardFace card={c} onKeyDown={(e) => keyDrag(e, c)} onOpen={() => { if (!dragged.current) show(c.id); dragged.current = false }}
                  menu={<Menu trigger={<button type="button" className="icon-btn sm" data-nodrag aria-label={'Actions for ' + c.title}><MoreHorizontal size={14} /></button>} align="end" items={[
                    { label: 'Open card', onSelect: () => show(c.id) }, { label: 'Open issue', hidden: !c.jiraKey, onSelect: () => openPanel({ kind: 'jira', key: c.jiraKey! }) },
                    { heading: 'Move to' }, ...board.columns.map((t) => ({ label: t.name, checked: t.id === c.columnId, disabled: t.id === c.columnId, onSelect: () => void move(c, t.id, inColumn(cards, t.id, c.id).length) })),
                    { label: 'Delete card', danger: true, hidden: board.kind === 'jira', onSelect: () => void removeCard(c) }]} />} />
              </li>)}
          </ol>
          <AddCard board={board} column={col} added={(c) => set((o) => (o.cards.some((x) => x.id === c.id) ? o : { ...o, cards: [...o.cards, c] }))} />
        </section>
      })}
    </div>
    {drag?.by === 'pointer' && lifted && <div className="wk-bcard floating" style={{ left: drag.x, top: drag.y, width: drag.w }} aria-hidden><CardFace card={lifted} /></div>}
    {current && <CardDialog board={board} card={current} onClose={() => show(null)} set={(c) => set((o) => ({ ...o, cards: o.cards.map((x) => (x.id === c.id ? { ...c, jira: c.jira ?? x.jira } : x)) }))} move={(c, col) => void move(c, col, inColumn(cards, col, c.id).length)} remove={(c) => void removeCard(c).then((ok) => ok && show(null))} reload={reload} />}
    {asking && <TransitionDialog ask={asking} onClose={() => setAsking(undefined)} />}
    {settings && <BoardForm teamId={board.teamId} board={board} onClose={() => setSettings(false)} onSaved={() => void reload()} />}
  </div>

  async function removeCard(c: Card) {
    if (!await ask({ title: 'Delete this card?', body: <>“{c.title}” will be removed from the board.</>, action: 'Delete card', danger: true })) return false
    try { await api.del('/cards/' + c.id); set((o) => ({ ...o, cards: o.cards.filter((x) => x.id !== c.id) })); return true } catch (e) { failed(e); return false }
  }
}

function CardFace({ card: c, onOpen, onKeyDown, menu, holding, autoFocus }: { card: Card; onOpen?: () => void; onKeyDown?: (e: React.KeyboardEvent) => void; menu?: React.ReactNode; holding?: boolean; autoFocus?: boolean }) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => { if (autoFocus) ref.current?.focus() })
  const late = overdue(c.dueOn) && !c.doneAt
  const mine = useStore((s) => c.assigneeId === s.me?.id)
  return <>
    <span className="wk-grip" aria-hidden><GripVertical size={14} /></span>
    <div ref={ref} className="wk-bcard-main" role="button" tabIndex={0} aria-describedby="wk-board-help" aria-pressed={holding || undefined} onClick={onOpen} onKeyDown={(e) => { if (e.key === 'Enter' && !holding) { e.preventDefault(); onOpen?.() } else onKeyDown?.(e) }}>
      <span className="wk-bcard-title">{c.title || c.jira?.summary}</span>
      <span className="wk-bcard-meta">
        {c.jira && <TypeIcon icon={c.jira.typeIcon} type={c.jira.type} />}{c.jiraKey && <span className="wk-key">{c.jiraKey}</span>}
        {c.jira && <span className={'wk-status ' + c.jira.statusCategory}><span className="wk-dot" aria-hidden />{c.jira.status}</span>}
        {c.dueOn && <span className={cx('wk-due', late && 'late')}>{late && mine && <Flag label="Overdue" />}{late ? 'Overdue ' : 'Due '}{shortDay(c.dueOn)}</span>}
        {c.labels.map((l) => <span key={l} className="wk-label">{l}</span>)}
        {c.assigneeId ? <Who id={c.assigneeId} /> : c.jira?.assigneeDisplay && <span className="muted wk-end">{c.jira.assigneeDisplay}</span>}
      </span>
    </div>
    {menu}
  </>
}
const Who = ({ id }: { id: ID }) => <span className="wk-end"><Person id={id} teamId="" compact /></span>

function AddCard({ board, column, added }: { board: Board; column: Column; added: (c: Card) => void }) {
  const [open, setOpen] = useState(false); const [title, setTitle] = useState(''); const [busy, setBusy] = useState(false)
  const jira = board.kind === 'jira'
  if (jira) return null
  if (!open) return <Button kind="quiet" small className="wk-addcard" onClick={() => setOpen(true)}><Plus size={14} aria-hidden />Add card</Button>
  const go = async () => {
    if (!title.trim() || busy) return
    setBusy(true)
    try { added(await api.post<Card>(`/boards/${board.id}/cards`, { columnId: column.id, title: title.trim() })); setTitle('') } catch (e) { failed(e) } finally { setBusy(false) }
  }
  return <form onSubmit={(e) => { e.preventDefault(); void go() }}><Input autoFocus aria-label={'New card in ' + column.name} placeholder="Title, then Enter" value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={(e) => { if (e.key === 'Escape') { setOpen(false); setTitle('') } }} onBlur={() => { if (!title.trim()) setOpen(false) }} /></form>
}
