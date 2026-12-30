// Shared controls. Use these rather than new ones; they carry focus, labels and keyboard behaviour.
import * as D from '@radix-ui/react-dialog'
import * as M from '@radix-ui/react-dropdown-menu'
import * as P from '@radix-ui/react-popover'
import * as T from '@radix-ui/react-tooltip'
import { CheckCheck, LoaderCircle, X } from 'lucide-react'
import { useEffect, useId, useState, type ButtonHTMLAttributes, type InputHTMLAttributes, type ReactElement, type ReactNode, type SelectHTMLAttributes, type TextareaHTMLAttributes } from 'react'
import { create } from 'zustand'
import type { Presence, User } from '@/api/types'
import './ui.css'

/** Room between a menu and the window's edge; the marking bars take some of it, and so does a walkthrough beside the page. */
export const edge = () => {
  const n = document.documentElement.hasAttribute('data-marked') ? 28 : 8, w = document.querySelector('.gd-walk')?.getBoundingClientRect(); if (!w) return n
  return w.left > 0 ? { top: n, bottom: n, left: 8, right: innerWidth - w.left + 8 } : { top: n, bottom: innerHeight - w.top + 8, left: 8, right: 8 }
}
const cx = (...c: (string | false | null | undefined)[]) => c.filter(Boolean).join(' ')
export { cx }

type BtnProps = ButtonHTMLAttributes<HTMLButtonElement> & { kind?: 'primary' | 'quiet' | 'danger' | 'danger-primary'; small?: boolean; busy?: boolean }
export function Button({ kind, small, busy, className, children, disabled, type = 'button', ...p }: BtnProps) {
  return <button type={type} className={cx('btn', kind?.replace('-', ' '), small && 'sm', className)} disabled={disabled || busy} aria-busy={busy} {...p}>{busy && <Spinner size={14} />}{children}</button>
}
/** An icon-only button. The label is both the accessible name and the tooltip. */
export function IconButton({ label, shortcut, small, className, side, type = 'button', ...p }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string; shortcut?: string; small?: boolean; side?: 'top' | 'bottom' | 'left' | 'right' }) {
  return <Tip text={label} shortcut={shortcut} side={side}><button type={type} aria-label={label} className={cx('icon-btn', small && 'sm', className)} {...p} /></Tip>
}
export function Tip({ text, shortcut, side = 'top', children }: { text: ReactNode; shortcut?: string; side?: 'top' | 'bottom' | 'left' | 'right'; children: ReactElement }) {
  return <T.Root delayDuration={350}><T.Trigger asChild>{children}</T.Trigger><T.Portal><T.Content className="tip" side={side} sideOffset={5}>{text}{shortcut && <kbd>{shortcut}</kbd>}</T.Content></T.Portal></T.Root>
}
export const TipProvider = T.Provider
export function Spinner({ size = 18 }: { size?: number }) { return <LoaderCircle size={size} className="spin" aria-hidden /> }

export function Field({ label, hint, error, children }: { label: string; hint?: ReactNode; error?: string; children: (a: { id: string; 'aria-describedby'?: string; 'aria-invalid'?: boolean }) => ReactNode }) {
  const id = useId()
  return <div className="field"><label htmlFor={id}>{label}</label>{children({ id, 'aria-describedby': hint || error ? id + 'd' : undefined, 'aria-invalid': !!error || undefined })}{(error || hint) && <div id={id + 'd'} className={error ? 'error' : 'hint'}>{error || hint}</div>}</div>
}
export function Input({ className, ...p }: InputHTMLAttributes<HTMLInputElement>) { return <input className={cx('input', className)} autoComplete="off" {...p} /> }
export function TextArea({ className, ...p }: TextareaHTMLAttributes<HTMLTextAreaElement>) { return <textarea className={cx('input', className)} {...p} /> }
export function Select({ className, ...p }: SelectHTMLAttributes<HTMLSelectElement>) { return <select className={cx('input', className)} {...p} /> }
export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean }) { return <button type="button" role="switch" aria-checked={checked} aria-label={label} disabled={disabled} className="switch" onClick={() => onChange(!checked)} /> }
export function Tabs<K extends string>({ value, onChange, items, label }: { value: K; onChange: (k: K) => void; items: { id: K; label: ReactNode }[]; label: string }) {
  return <div className="tabs" role="tablist" aria-label={label}>{items.map((i) => <button key={i.id} type="button" role="tab" aria-selected={value === i.id} className="tab" onClick={() => onChange(i.id)}>{i.label}</button>)}</div>
}

// Most dialogs open from a menu, whose items are gone by the time the dialog closes. Remember the last real place of the focus.
let lastFocus: HTMLElement | null = null
if (typeof document !== 'undefined') document.addEventListener('focusin', (e) => { const t = e.target as HTMLElement; if (!t.closest?.('[role="menu"], [role="dialog"]')) lastFocus = t })
const dialogOpen = () => !!document.querySelector('[role="dialog"]')
/** For menus: a dialog that a menu item opened keeps the focus; without this it goes back to the menu's button. */
export const keepDialogFocus = (e: Event) => { if (dialogOpen()) e.preventDefault() }
/** After a dialog: back to where the person was, unless what they did has moved the focus on purpose. */
export const focusBack = (e: Event) => { e.preventDefault(); setTimeout(() => { if (document.activeElement && document.activeElement !== document.body) return; const under = [...document.querySelectorAll<HTMLElement>('[role="dialog"]')].at(-1); (under ?? (lastFocus?.isConnected ? lastFocus : document.getElementById('main')))?.focus({ preventScroll: true }) }) }

export function Dialog({ open, onClose, title, children, footer, width, onSubmit }: { open: boolean; onClose: () => void; title: string; children: ReactNode; footer?: ReactNode; width?: number; onSubmit?: () => void }) {
  const inner = <><div className="dialog-body scroll">{children}</div>{footer && <div className="dialog-foot">{footer}</div>}</>
  return <D.Root open={open} onOpenChange={(o) => !o && onClose()}><D.Portal><D.Overlay className="overlay" /><D.Content className="dialog" aria-describedby={undefined} onCloseAutoFocus={focusBack} style={{ ['--w' as string]: width ? width + 'px' : undefined }}>
    <div className="dialog-head"><D.Title asChild><h2>{title}</h2></D.Title><D.Close asChild><button className="icon-btn" aria-label="Close"><X size={18} /></button></D.Close></div>
    {onSubmit ? <form style={{ display: 'contents' }} onSubmit={(e) => { e.preventDefault(); e.stopPropagation(); onSubmit() }}>{inner}</form> : inner}
  </D.Content></D.Portal></D.Root>
}
/** Made when it is opened, not with the button: the room beside it may have changed since. */
const Opened = ({ children }: { children: () => ReactElement }) => children()
export interface MenuEntry { label: string; icon?: ReactNode; onSelect?: () => void; danger?: boolean; disabled?: boolean; shortcut?: string; checked?: boolean; hidden?: boolean }
type MenuItems = (MenuEntry | 'sep' | { heading: string })[]
export function Menu({ trigger, items, align = 'start', side }: { trigger: ReactElement; items: MenuItems | (() => MenuItems); align?: 'start' | 'end'; side?: 'top' | 'bottom' | 'right' }) {
  return <M.Root modal={false}><M.Trigger asChild>{trigger}</M.Trigger><M.Portal><Opened>{() => <M.Content className="menu" align={align} side={side} sideOffset={4} collisionPadding={edge()} onCloseAutoFocus={keepDialogFocus}>
    {(typeof items === 'function' ? items() : items).map((i, n) => i === 'sep' ? <M.Separator key={n} className="menu-sep" /> : 'heading' in i ? <M.Label key={n} className="menu-label">{i.heading}</M.Label> : i.hidden ? null :
      <M.Item key={n} className={cx('menu-item', i.danger && 'danger')} disabled={i.disabled} onSelect={i.onSelect}>{i.icon}<span className="grow">{i.label}</span>{i.checked && <span aria-label="selected">✓</span>}{i.shortcut && <kbd>{i.shortcut}</kbd>}</M.Item>)}
  </M.Content>}</Opened></M.Portal></M.Root>
}
export function Popover({ trigger, children, open, onOpenChange, align = 'start', side, className }: { trigger: ReactElement; children: ReactNode; open?: boolean; onOpenChange?: (o: boolean) => void; align?: 'start' | 'end' | 'center'; side?: 'top' | 'bottom' | 'left' | 'right'; className?: string }) {
  return <P.Root open={open} onOpenChange={onOpenChange}><P.Trigger asChild>{trigger}</P.Trigger><P.Portal><Opened>{() => <P.Content className={cx('menu', className)} align={align} side={side} sideOffset={5} collisionPadding={edge()}>{children}</P.Content>}</Opened></P.Portal></P.Root>
}

const HUES = ['#0b6b7d', '#7a4fa3', '#a8483f', '#2f6db3', '#4d7a2c', '#a3591b', '#3d5a8a', '#96406f']
const availability: Record<Presence, string> = { online: 'Online', away: 'Away', dnd: 'Do not disturb', offline: 'Offline' }
export function Avatar({ user, size = 36, presence, src }: { user?: Pick<User, 'id' | 'username' | 'displayName' | 'avatarFileId'> | null; size?: number; presence?: Presence; src?: string }) {
  const [bad, setBad] = useState(false)
  const name = user?.displayName || user?.username || '?'
  const url = src ?? (user?.avatarFileId ? `/api/v1/users/${user.id}/avatar?v=${user.avatarFileId}` : '')
  useEffect(() => setBad(false), [url])
  let h = 0x811c9dc5; for (const c of user?.id ?? name) h = Math.imul(h ^ c.charCodeAt(0), 0x01000193); h = (h ^ (h >>> 16)) >>> 0 // ids share a long prefix, so mix it all
  const words = name.trim().split(/[\s._-]+/); const initials = ((words[0]?.[0] ?? '') + (words.length > 1 ? words.at(-1)![0] : '')).toUpperCase()
  return <span className="avatar" style={{ ['--sz' as string]: size + 'px', background: HUES[h % HUES.length] }}>
    {url && !bad ? <img src={url} alt="" loading="lazy" onError={() => setBad(true)} /> : <span aria-hidden data-initials={initials} />}
    {presence && <span className={'presence ' + presence} role="img" aria-label={availability[presence]} title={availability[presence]} />}
  </span>
}
/** The one signal: something here needs you. Pass a count, or nothing for a plain flag. */
export function Flag({ count, label }: { count?: number; label: string }) { return <span className="flag" role="img" aria-label={label}>{count ? (count > 99 ? '99+' : count) : ''}</span> }
export function Pill({ tone, children }: { tone?: 'todo' | 'in_progress' | 'done' | 'danger' | 'warn' | 'ok'; children: ReactNode }) { return <span className={cx('pill', tone)}>{children}</span> }
export function Empty({ title, children, action, illustration }: { title: string; children?: ReactNode; action?: ReactNode; illustration?: ReactNode }) { return <div className="empty">{illustration}<h2>{title}</h2>{children && <p>{children}</p>}{action}</div> }
export function Skeleton({ lines = 6 }: { lines?: number }) { return <div role="status" aria-label="Loading" style={{ display: 'grid', gap: 14, padding: 20 }}>{Array.from({ length: lines }, (_, i) => <div key={i} className="skel" style={{ height: 14, width: `${45 + ((i * 37) % 50)}%` }} />)}</div> }

interface ToastT { id: number; text: string; error?: boolean; success?: boolean; action?: { label: string; run: () => void } }
const useToasts = create<{ list: ToastT[] }>(() => ({ list: [] })); let n = 0
export function toast(text: string, o: Omit<ToastT, 'text' | 'id'> & { ms?: number } = {}) { const id = ++n; useToasts.setState((s) => ({ list: [...s.list.slice(-2), { id, text, ...o }] })); setTimeout(() => useToasts.setState((s) => ({ list: s.list.filter((t) => t.id !== id) })), o.ms ?? (o.error ? 8000 : 4000)) }
export function Toasts() { const { list } = useToasts(); return <div className="toasts" role="status" aria-live="polite">{list.map((t) => <div key={t.id} className={cx('toast', t.error && 'error')}>{t.success && <CheckCheck className="toast-check" size={20} aria-hidden />}{t.text}{t.action && <button onClick={() => { t.action!.run(); useToasts.setState((s) => ({ list: s.list.filter((x) => x.id !== t.id) })) }}>{t.action.label}</button>}</div>)}</div> }

/** confirm() replacement: const ok = await ask({title, body, action: 'Delete message', danger: true}) */
interface Ask { title: string; body: ReactNode; action: string; danger?: boolean }
const useAsk = create<{ q: (Ask & { done: (v: boolean) => void }) | null }>(() => ({ q: null }))
export const ask = (q: Ask) => new Promise<boolean>((done) => useAsk.setState({ q: { ...q, done } }))
export function AskHost() { const { q } = useAsk(); const end = (v: boolean) => { q?.done(v); useAsk.setState({ q: null }) }
  return <Dialog open={!!q} onClose={() => end(false)} title={q?.title ?? ''} width={440} footer={<><Button onClick={() => end(false)}>Cancel</Button><Button autoFocus kind={q?.danger ? 'danger-primary' : 'primary'} onClick={() => end(true)}>{q?.action}</Button></>}><div>{q?.body}</div></Dialog> }
