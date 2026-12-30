// One walkthrough: the next control is outlined and stays usable, and a list beside the page says what to do with it.
// The person can do each step by hand or have it done. Nothing is held back: whatever leads to the same result counts.
import { Check, X } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { create } from 'zustand'
import { leave, practice } from '@/practice/on'
import { PHONE, useMedia } from '@/shell/hooks'
import { Button, IconButton, cx } from '@/ui'
import { boxOf, fillIn, press } from './dom'
import { setWalked, showWalks, startWalk } from './state'
import type { Box } from './tags'
import { WALKS, seek, type Step } from './walks'
import './guide.css'

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms))
/** Does the step for them. Where the control is behind another one, that is opened first. */
async function act(s: Step) {
  let el = seek(s.at)
  for (let i = 0; !el && s.or && i < 2; i++) { const way = seek(s.or); if (way) press(way.matches('.side-item') ? way.querySelector<HTMLElement>('button') ?? way : way); await wait(350); el = seek(s.at) }
  if (!el) return
  if (s.type) return fillIn(el.matches('input, textarea') ? el as HTMLInputElement : el.querySelector<HTMLInputElement>('input, textarea')!, s.type, s.enter)
  if (s.all) { for (let n = 0; el && n < 20; n++) { press(el); await wait(260); el = seek(s.at) } return }
  press(el.matches('.side-item') ? el.querySelector<HTMLElement>('button[aria-label^="Options for"]') ?? el : el)
}

/** Kept while the list of walkthroughs is open over it. */
const useAt = create(() => ({ n: 0, open: true }))
const onward = (from: number) => useAt.setState((s) => (s.n === from ? { n: from + 1 } : s))

export function Walk() {
  const walk = WALKS.find((w) => w.id === practice!.walk)!; const { n, open } = useAt(); const [box, setBox] = useState<Box | null>(null), [busy, setBusy] = useState(false)
  const step = walk?.steps[n] as Step | undefined, over = !!walk && n >= walk.steps.length; const card = useRef<HTMLElement>(null), title = useRef<HTMLHeadingElement>(null); const phone = useMedia(PHONE)
  useLayoutEffect(() => { if (!open) return; const d = document.documentElement; d.dataset.guide = 'walk'; return () => { delete d.dataset.guide } }, [open])
  useEffect(() => { title.current?.focus() }, [])
  useEffect(() => { if (over) setWalked(walk.id) }, [over, walk])
  useEffect(() => { card.current?.querySelector('.wa-step.on')?.scrollIntoView({ block: 'nearest' }) }, [n])

  const still = useRef(Date.now() + 400) // no scrolling before this
  // Where the step is on the screen, and whether it is done. Asked again after anything changed, at most once a frame.
  const look = useCallback(() => {
    if (!step) return setBox(null); const near = seek(step.at), el = near ?? (step.or ? seek(step.or) : null), b = el ? boxOf(el) : null
    // Further down the page: bring it into view, unless the person is scrolling just now.
    if (!near && Date.now() > still.current) { const far = seek(step.at, true); if (far) { still.current = Date.now() + 900; far.scrollIntoView({ block: 'center' }) } }
    setBox((o) => (o && b && o.x === b.x && o.y === b.y && o.w === b.w && o.h === b.h ? o : b))
  }, [step])
  useEffect(() => {
    if (!open || !step) return; let frame = 0, going = 0; const begun = step.done?.() ? 0 : 1 // done before it was asked: say so for a moment, then go on
    const check = () => { frame = 0; look(); if (step.done?.() && !going) going = window.setTimeout(() => { if (step.done!()) onward(n); else going = 0 }, begun ? 450 : 900) }
    const soon = () => { if (!frame) frame = requestAnimationFrame(check) }
    check(); const m = new MutationObserver(soon); m.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'style', 'data-state', 'aria-selected', 'aria-checked', 'data-open'] })
    addEventListener('scroll', soon, true); addEventListener('resize', soon); addEventListener('input', soon, true); const t = setInterval(soon, 400)
    return () => { cancelAnimationFrame(frame); clearTimeout(going); clearInterval(t); m.disconnect(); removeEventListener('scroll', soon, true); removeEventListener('resize', soon); removeEventListener('input', soon, true) }
  }, [step, open, look, n])
  useEffect(() => { const f = () => { still.current = Date.now() + 4000 }; addEventListener('wheel', f, { passive: true }); addEventListener('touchmove', f, { passive: true }); return () => { removeEventListener('wheel', f); removeEventListener('touchmove', f) } }, [])
  // Pressing something here must not close the menu that the next step is in, so other parts do not hear of it.
  useEffect(() => { const el = card.current; if (!el) return; const stop = (e: Event) => e.stopPropagation(), keep = (e: Event) => { if (document.querySelector('[role="menu"], [role="dialog"]')) e.preventDefault() }
    el.addEventListener('pointerdown', stop); el.addEventListener('mousedown', keep); el.addEventListener('focusin', stop); return () => { el.removeEventListener('pointerdown', stop); el.removeEventListener('mousedown', keep); el.removeEventListener('focusin', stop) } }, [open])

  if (!walk || !open) return null
  const next = WALKS.find((w) => w.id === walk.next && !(phone && w.wide)), doIt = async () => { setBusy(true); try { await act(step!) } finally { setBusy(false) } }
  return <>
    {box && <div className="gd-point" aria-hidden><svg className="gd-dim"><defs><mask id="gd-hole"><rect width="100%" height="100%" fill="#fff" /><rect x={box.x} y={box.y} width={box.w} height={box.h} rx={8} fill="#000" /></mask></defs><rect width="100%" height="100%" mask="url(#gd-hole)" /></svg></div>}
    {box && <div className="gd-ring" aria-hidden style={{ translate: `${box.x}px ${box.y}px`, width: box.w, height: box.h }} />}
    <section ref={card} className="gd gd-side gd-walk" aria-labelledby="gd-walk-h" aria-live="off">
      <header><h2 id="gd-walk-h" ref={title} tabIndex={-1}>{walk.name}</h2><IconButton label="Stop the walkthrough" onClick={() => useAt.setState({ open: false })}><X size={18} /></IconButton></header>
      <div className="gd-list scroll"><ol className="wa-steps">{walk.steps.map((s, i) => <li key={s.name} className={cx('wa-step', i === n && 'on', i < n && 'done')} aria-current={i === n ? 'step' : undefined}>
        <span className="gd-n num" aria-hidden>{i < n ? <Check size={13} strokeWidth={3} /> : i + 1}</span><div><b>{s.name}{i < n && <span className="sr">, done</span>}</b>
          {i === n && <><p>{s.say}</p>{s.done ? <Button small busy={busy} onClick={() => void doIt()}>Do it for me</Button> : <Button small kind="primary" onClick={() => onward(n)}>Continue</Button>}</>}</div></li>)}</ol>
        {over && <div className="wa-end"><h3>That is it</h3><p>{walk.end}</p></div>}</div>
      <p className="sr" role="status">{over ? `Finished. ${walk.end}` : `Step ${n + 1} of ${walk.steps.length}. ${step!.name}. ${step!.say}`}</p>
      <footer>{over ? <><Button small kind="quiet" onClick={leave}>Leave practice</Button><span className="grow" />{next && <Button small kind="primary" onClick={() => startWalk(next)}>Next: {next.name}</Button>}</> : <><Button small kind="quiet" onClick={showWalks}>All walkthroughs</Button><span className="grow" /><span className="small muted num">{n + 1} of {walk.steps.length}</span></>}</footer>
    </section>
  </>
}
