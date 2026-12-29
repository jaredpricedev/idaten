// Finding controls on the screen, measuring them, and doing with them what a hand would do.
import type { Box } from './tags'

const clips = new WeakMap<Element, Element[]>()
function clippers(el: Element): Element[] {
  const known = clips.get(el); if (known) return known
  const l: Element[] = []; for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) if (getComputedStyle(p).overflow !== 'visible') l.push(p)
  clips.set(el, l); return l
}
/** The part of a control that can be seen. A row of tabs is as wide as the page, so it is measured by what is in it. */
export function boxOf(el: Element, hug?: true | 'self'): Box | null {
  const l0 = hug === true && el.children.length ? [...el.children].map((c) => c.getBoundingClientRect()).filter((r) => r.width) : [el.getBoundingClientRect()], pad = hug ? 5 : 1; if (!l0.length) return null
  let l = Math.min(...l0.map((r) => r.left)) - pad, t = Math.min(...l0.map((r) => r.top)) - pad, right = Math.max(...l0.map((r) => r.right)) + pad, b = Math.max(...l0.map((r) => r.bottom)) + pad
  for (const c of hug === true ? [el, ...clippers(el)] : clippers(el)) { if (c === el && getComputedStyle(el).overflow === 'visible') continue; const v = c.getBoundingClientRect(); l = Math.max(l, v.left); t = Math.max(t, v.top); right = Math.min(right, v.right); b = Math.min(b, v.bottom) }
  return right - l < 10 || b - t < 10 ? null : { x: l, y: t, w: right - l, h: b - t }
}
export const visible = (el: Element) => !!boxOf(el)
export const pressable = (el: Element | null): el is HTMLElement => !!el && el.matches('button:not(:disabled), a[href], input, textarea, summary')
/** Does what a hand on the control would do. A menu opens for the keyboard, so its first entry has the focus. */
export function press(el: HTMLElement) {
  if (el.matches('.msg')) { el.focus(); const r = el.getBoundingClientRect(); el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 60, clientY: r.top + 24 })) }
  else if (el.matches('input:not([type="checkbox"], [type="radio"]), textarea')) el.focus()
  else if (el.matches('[role="menuitem"][aria-haspopup="menu"]')) { el.focus(); el.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true })) }
  else if (el.getAttribute('aria-haspopup') === 'menu') { el.focus(); el.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })) }
  else { el.focus(); el.click() }
  // It may have led to another page, and taken the control with it.
  setTimeout(() => { if (document.activeElement === document.body) document.getElementById('main')?.focus({ preventScroll: true }) }, 60)
}

/** Types into a field as a person would: the field hears of every change, and Enter if that is asked. */
export function fillIn(el: HTMLInputElement | HTMLTextAreaElement, text: string, enter?: boolean) {
  el.focus(); const set = Object.getOwnPropertyDescriptor(el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype, 'value')!.set!
  set.call(el, text); el.dispatchEvent(new Event('input', { bubbles: true })); el.setSelectionRange?.(text.length, text.length)
  if (enter) setTimeout(() => { el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })); el.form?.requestSubmit() }, 120)
}
