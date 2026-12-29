// Show me around: dims the screen, outlines what can be done on it and says what each thing is for. It stays on while
// moving between screens. The words are in spots.ts; this file finds the controls, draws around them and keeps up.
import * as D from '@radix-ui/react-dialog'
import { ChevronLeft, X } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { useLocation } from 'wouter'
import { go, goChannel, openDrawer, useNav } from '@/shell/nav'
import { PHONE, useMedia } from '@/shell/hooks'
import { get, useStore } from '@/state/store'
import { Button, IconButton, Menu, cx, focusBack } from '@/ui'
import { BAR, PANELS, PLACES, SIDEBAR, nextStop, placeFor, type Need, type Place, type Spot } from './spots'
import { endGuide, useGuide } from './state'
import { placeTags, type Box } from './tags'
import './guide.css'

interface Found { key: string; spot: Spot; el: HTMLElement; box: Box | null /* null: scrolled out of sight */; n: number }
interface Group { name: string; found: Found[] }

/** The first of these controls that takes up room, or the last. */
function find(s: Spot): HTMLElement | null {
  const beside = s.at.startsWith('.panel') // a thread has messages and a message box of its own
  const l = [...document.querySelectorAll<HTMLElement>(s.at)].filter((e) => e.offsetWidth > 0 && !e.closest('.gd') && (beside || !e.closest('.panel')))
  if (!l.length) return null
  const seen = l.filter(visible)
  return (s.last ? seen.at(-1) ?? l.at(-1) : seen[0] ?? l[0])!
}
const clips = new WeakMap<Element, Element[]>()
function clippers(el: Element): Element[] {
  const known = clips.get(el); if (known) return known
  const l: Element[] = []; for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) if (getComputedStyle(p).overflow !== 'visible') l.push(p)
  clips.set(el, l); return l
}
/** The part of a control that can be seen. A row of tabs is as wide as the page, so it is measured by what is in it. */
function boxOf(el: Element, hug?: true | 'self'): Box | null {
  const l0 = hug === true && el.children.length ? [...el.children].map((c) => c.getBoundingClientRect()).filter((r) => r.width) : [el.getBoundingClientRect()], pad = hug ? 5 : 1; if (!l0.length) return null
  let l = Math.min(...l0.map((r) => r.left)) - pad, t = Math.min(...l0.map((r) => r.top)) - pad, right = Math.max(...l0.map((r) => r.right)) + pad, b = Math.max(...l0.map((r) => r.bottom)) + pad
  for (const c of hug === true ? [el, ...clippers(el)] : clippers(el)) { if (c === el && getComputedStyle(el).overflow === 'visible') continue; const v = c.getBoundingClientRect(); l = Math.max(l, v.left); t = Math.max(t, v.top); right = Math.min(right, v.right); b = Math.min(b, v.bottom) }
  return right - l < 10 || b - t < 10 ? null : { x: l, y: t, w: right - l, h: b - t }
}
const visible = (el: Element) => !!boxOf(el)
/** On a narrow screen the details panel and the drawer lie over the rest. What they hide is cut off, or left out. */
function uncovered(el: Element, box: Box | null): Box | null | 'hidden' {
  if (!box) return null; const x = box.x; let w = box.w
  for (const c of document.querySelectorAll('.app > .panel, .app > .side')) {
    if (c.contains(el)) continue; const s = getComputedStyle(c); if (s.visibility === 'hidden' || (s.position !== 'fixed' && s.zIndex === 'auto')) continue
    const r = c.getBoundingClientRect(); if (r.right > x && r.left < x + w && r.bottom > box.y && r.top < box.y + box.h) { if (r.left <= x) return 'hidden'; w = r.left - x }
  }
  return w < Math.min(box.w, 48) && w < box.w * 0.75 ? 'hidden' : { ...box, x, w }
}

const allowed = (n?: Need) => { const s = get(); return !n || (n === 'jira' ? !!s.settings?.jiraEnabled : n === 'burn' ? !!s.settings?.allowBurnOnRead : !s.me?.isGuest) }
const channel = () => { const s = get(), ok = (i?: string) => !!i && !!s.channels[i] && !s.channels[i].archivedAt; return useNav.getState().recent.find(ok) ?? Object.values(s.channels).find((c) => c.role && !c.archivedAt)?.id }
/** Where "Next" goes. A place without an address is only explained to somebody who is there already. */
interface Stop { id: string; name: string; go: () => void }
function stopsFor(phone: boolean, admin: boolean): Stop[] {
  return [...(phone ? [{ id: 'channels', name: 'Your channels', go: openDrawer }] : []), ...PLACES.filter((p) => allowed(p.need) && (p.id !== 'admin' || admin)).flatMap((p): Stop[] => {
    if (p.path) return [{ id: p.id, name: p.name, go: () => go(p.path!) }]
    const c = channel(); return !c ? [] : p.id === 'channel' ? [{ id: p.id, name: p.name, go: () => goChannel(c) }] : p.id === 'pages' ? [{ id: p.id, name: p.name, go: () => go(`/c/${c}/pages`) }] : []
  })]
}

const pressable = (el: Element | null): el is HTMLElement => !!el && el.matches('button:not(:disabled), a[href], input, textarea, summary')
const target = (f: Found): HTMLElement | null => { if (f.spot.look) return null; const el = f.spot.act ? document.querySelector<HTMLElement>(f.spot.act) : f.el; return el?.matches('.msg') || pressable(el) ? el : null }
/** Does what a hand on the control would do. A menu opens for the keyboard, so its first entry has the focus. */
function press(el: HTMLElement) {
  if (el.matches('.msg')) { el.focus(); const r = el.getBoundingClientRect(); el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 60, clientY: r.top + 24 })) }
  else if (el.matches('input, textarea')) el.focus()
  else if (el.getAttribute('aria-haspopup') === 'menu') { el.focus(); el.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })) }
  else { el.focus(); el.click() }
  // It may have led to another page, and taken the control with it.
  setTimeout(() => { if (document.activeElement === document.body) document.getElementById('main')?.focus({ preventScroll: true }) }, 60)
}

/** Finds the controls again whenever something on the screen moves, at most once a frame and only while this is on. */
function useFound(place: Place | null, phone: boolean, drawer: boolean, side: boolean) {
  const [groups, setGroups] = useState<Group[]>([]); const last = useRef('')
  const look = useCallback(() => {
    let n = 0; const l: Group[] = []
    const add = (name: string, spots: readonly Spot[]) => {
      const found = spots.flatMap((spot): Found[] => { const el = find(spot); if (!el) return []; const box = uncovered(el, boxOf(el, spot.hug)); return box === 'hidden' ? [] : [{ key: name + spot.at, spot, el, box, n: ++n }] })
      if (found.length) l.push({ name, found })
    }
    if (place && !(phone && drawer)) add('', place.spots)
    for (const p of PANELS) if (document.querySelector(p.root)) add(p.name, p.spots)
    if (phone ? drawer : side) add('Sidebar', SIDEBAR); if (phone && side) add('The bar at the bottom', BAR)
    const now = l.map((g) => g.name + g.found.map((f) => f.key + (f.box ? Object.values(f.box).map(Math.round) : '')).join()).join('|')
    if (now !== last.current) { last.current = now; setGroups(l) }
  }, [place, phone, drawer, side])
  useLayoutEffect(() => {
    let frame = 0; const soon = () => { if (!frame) frame = requestAnimationFrame(() => { frame = 0; look() }) }
    look(); const root = document.querySelector('.app')!
    const m = new MutationObserver(soon); m.observe(root, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'style', 'data-open', 'hidden'] })
    const r = new ResizeObserver(soon); r.observe(root); addEventListener('scroll', soon, true); root.addEventListener('transitionend', soon); void document.fonts.ready.then(soon)
    return () => { cancelAnimationFrame(frame); m.disconnect(); r.disconnect(); removeEventListener('scroll', soon, true); root.removeEventListener('transitionend', soon) }
  }, [look])
  return groups
}

export function Guide() {
  const [path] = useLocation(); const phone = useMedia(PHONE), drawer = useNav((s) => s.drawer) && phone; const seen = useGuide((s) => s.seen)
  const admin = useStore((s) => !!s.me?.permissions.some((p) => p === '*' || /\.(read|manage)$/.test(p)))
  const place = useMemo(() => placeFor(path), [path]); const [side, setSide] = useState(true) /* the sidebar is the same everywhere, so it is explained once */; const groups = useFound(place, phone, drawer, side); const all = groups.flatMap((g) => g.found)
  const [picked, setPicked] = useState<string | null>(null), [hot, setHot] = useState<string | null>(null)
  const list = useRef<HTMLDivElement>(null), title = useRef<HTMLHeadingElement>(null); const after = useRef<(() => void) | null>(null)
  const here = drawer ? 'channels' : place?.id; const stops = useMemo(() => stopsFor(phone, admin), [phone, admin, here]) // eslint-disable-line react-hooks/exhaustive-deps
  const next = nextStop(stops, here, seen), trail = useRef<string[]>([])
  useLayoutEffect(() => { const d = document.documentElement; d.dataset.guide = ''; return () => { delete d.dataset.guide } }, [])
  useEffect(() => { const li = picked && list.current?.querySelector<HTMLElement>('.gd-item.on'); if (li) li.scrollIntoView({ block: li.offsetHeight > list.current!.clientHeight ? 'start' : 'nearest' }) }, [picked])
  useEffect(() => { setPicked(null); setHot(null); list.current?.scrollTo(0, 0); if (here) useGuide.setState((s) => (s.seen.has(here) ? s : { seen: new Set(s.seen).add(here) })) }, [here])

  const pick = (f: Found | null, from: 'list' | 'screen') => {
    setPicked(f && f.key !== picked ? f.key : null); if (!f) return
    if (!f.box) f.el.scrollIntoView({ block: 'center', inline: 'nearest' })
    if (from === 'screen') requestAnimationFrame(() => { const b = list.current?.querySelector<HTMLElement>(`[data-n="${f.n}"]`); b?.focus({ preventScroll: true }) })
  }
  const move = (to: Stop) => { if (here) trail.current.push(here); setSide(false); to.go() }
  const back = () => { const id = trail.current.pop(); setSide(false); stops.find((s) => s.id === id)?.go() }
  const done = () => { useGuide.setState({ seen: new Set() }); endGuide() }
  const tryIt = (el: HTMLElement) => { after.current = () => press(el); endGuide() }
  const keys = (e: KeyboardEvent) => {
    const l = [...list.current!.querySelectorAll<HTMLElement>('[data-n]')]; const i = l.indexOf(document.activeElement as HTMLElement); if (i < 0) return
    const to = e.key === 'ArrowDown' ? i + 1 : e.key === 'ArrowUp' ? i - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? l.length - 1 : -1
    if (to < 0 || !l[to]) return; e.preventDefault(); l[to].focus()
  }

  const missing = drawer ? [] : (place?.spots ?? []).filter((s) => s.when && !all.some((f) => f.spot === s))
  const shown = useMemo(() => {
    const l = groups.flatMap((g) => g.found).filter((f): f is Found & { box: Box } => !!f.box), at = document.querySelector('.app')!.getBoundingClientRect(); const tags = placeTags(l.map((f) => f.box), at.right, at.bottom, at.top)
    return l.map((f, i) => ({ ...f, tag: tags[i] })).sort((a, b) => b.box.w * b.box.h - a.box.w * a.box.h)
  }, [groups])
  const name = drawer ? 'Your channels' : place?.name ?? 'This screen'
  return <D.Root open onOpenChange={(o) => !o && endGuide()}><D.Portal><D.Content className="gd" aria-describedby={undefined} onOpenAutoFocus={(e) => { e.preventDefault(); title.current?.focus() }}
    onCloseAutoFocus={(e) => { const f = after.current; if (!f) return focusBack(e); e.preventDefault(); requestAnimationFrame(f) }} onInteractOutside={(e) => e.preventDefault()}>
    <div className="gd-screen" aria-hidden onClick={() => setPicked(null)}>
      <svg className="gd-dim"><defs><mask id="gd-holes"><rect width="100%" height="100%" fill="#fff" />{shown.map(({ key, box: b }) => <rect key={key} x={b.x} y={b.y} width={b.w} height={b.h} rx={8} fill="#000" />)}</mask></defs><rect width="100%" height="100%" mask="url(#gd-holes)" /></svg>
      {shown.map((f) => <div key={f.key} className="gd-spot" data-on={f.key === picked ? '' : undefined} data-hot={f.key === hot ? '' : undefined} 
        style={{ translate: `${f.box.x}px ${f.box.y}px`, width: f.box.w, height: f.box.h }} onClick={(e) => { e.stopPropagation(); pick(f, 'screen') }} onPointerEnter={() => setHot(f.key)} onPointerLeave={() => setHot(null)} />)}
      {shown.map((f) => <div key={f.key} className="gd-tag" data-on={f.key === picked ? '' : undefined} data-hot={f.key === hot ? '' : undefined} data-end={f.tag.end ? '' : undefined} style={{ left: f.tag.x, top: f.tag.y }}><div><b className="gd-n num">{f.n}</b><span>{f.spot.name}</span></div></div>)}
    </div>
    <section className="gd-side">
      <header><D.Title asChild><h2 ref={title} tabIndex={-1}>Show me around</h2></D.Title><IconButton label="Close" onClick={endGuide}><X size={18} /></IconButton></header>
      <div ref={list} className="gd-list scroll" onKeyDown={keys}>
        <div className="gd-about" role="status"><h3>{name}</h3><p>{drawer ? 'Every channel and conversation you are in, by section.' : place?.say ?? 'Go to another screen to see what it can do.'}</p></div>
        {groups.map((g) => <div key={g.name} role="group" aria-label={g.name || name}>{g.name && !(drawer && g.name === 'Sidebar') && <h3>{g.name}</h3>}<ol>{g.found.map((f) => <Item key={f.key} f={f} on={f.key === picked} hot={f.key === hot} pick={() => pick(f, 'list')} over={(v) => setHot(v ? f.key : null)} tryIt={tryIt} />)}</ol></div>)}
        {!phone && !side && <p className="gd-more"><button type="button" className="link-btn" onClick={() => { setSide(true); requestAnimationFrame(() => title.current?.focus()) }}>Show the sidebar as well</button></p>}
        {missing.length > 0 && <div role="group" aria-label="Not here at the moment"><h3>Not here at the moment</h3><ul>{missing.map((s) => <li key={s.at} className="gd-gone"><b>{s.name}</b><p>{s.when}</p></li>)}</ul></div>}
      </div>
      <footer>
        <Menu side="top" trigger={<Button small kind="quiet">All screens</Button>} items={stops.map((s) => ({ label: s.name, checked: s.id === here, onSelect: () => s.id !== here && move(s) }))} />
        <span className="grow" />
        {trail.current.length > 0 && <IconButton label="Back to the screen before" onClick={back}><ChevronLeft size={18} /></IconButton>}
        {next ? <Button small kind="primary" onClick={() => move(next)}>Next: {next.name}</Button> : <Button small kind="primary" onClick={done}>Done</Button>}
      </footer>
    </section>
  </D.Content></D.Portal></D.Root>
}

function Item({ f, on, hot, pick, over, tryIt }: { f: Found; on: boolean; hot: boolean; pick: () => void; over: (v: boolean) => void; tryIt: (el: HTMLElement) => void }) {
  const s = f.spot, touch = useMedia('(hover: none)'), more = s.more?.filter((m) => allowed(m.need) && !(touch && m.only)); const el = on ? target(f) : null
  return <li className={cx('gd-item', on && 'on', hot && 'hot')} onPointerEnter={() => over(true)} onPointerLeave={() => over(false)}>
    <button type="button" className="gd-pick" data-n={f.n} aria-expanded={on} onClick={pick}><span className="gd-n num" aria-hidden>{f.n}</span><span className="grow">{s.name}</span></button>
    {on && <div className="gd-say"><p>{(touch && s.touch) || s.say}</p>
      {!!more?.length && <dl>{more.map((m) => <div key={m.name}><dt>{m.name}{m.say && <span>{m.say}</span>}</dt>{m.keys && !(touch && /^[A-Z]$/.test(m.keys)) && <dd>{m.keys.split(' ').map((k) => <kbd key={k}>{k}</kbd>)}</dd>}</div>)}</dl>}
      {el && <Button small onClick={() => tryIt(el)}>Try it</Button>}</div>}
  </li>
}
