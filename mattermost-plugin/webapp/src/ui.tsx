import React, { useEffect, useRef, useState } from 'react'
import { ApiError, asError } from './api'

export const cx = (...c: (string | false | undefined)[]) => c.filter(Boolean).join(' ')

type ButtonProps = React.ButtonHTMLAttributes<HTMLButtonElement> & { kind?: 'primary' | 'quiet' | 'danger' | 'link'; busy?: boolean }
export const Button = ({ kind, busy, className, disabled, type = 'button', ...p }: ButtonProps) =>
  <button {...p} type={type} className={cx(kind === 'link' ? 'upg-link' : 'upg-btn', kind && kind !== 'link' && 'upg-' + kind, className)} disabled={disabled || busy} aria-busy={busy || undefined} />

export const Field = ({ label, hint, error, children }: { label: string; hint?: React.ReactNode; error?: string; children: React.ReactNode }) =>
  <div className="upg-field"><label><span>{label}</span>{children}</label>{hint && <small>{hint}</small>}{error && <p className="upg-bad" role="alert">{error}</p>}</div>

export const ErrorText = ({ error }: { error?: ApiError | string }) => (error ? <p className="upg-bad" role="alert">{typeof error === 'string' ? error : error.message}</p> : null)

/** Shown until the first answer is in; later errors sit above what is already there. */
export function Loaded<T>({ q, children }: { q: { data?: T; error?: ApiError; reload: () => unknown }; children: (d: T) => React.ReactNode }) {
  return <>
    {q.error && <div className="upg-row"><ErrorText error={q.error} /><Button onClick={() => void q.reload()}>Try again</Button></div>}
    {q.data !== undefined ? children(q.data) : !q.error && <p className="upg-muted" role="status">Loading</p>}
  </>
}

/** Runs one change at a time and keeps the error to show in place. */
export function useAction() {
  const [busy, setBusy] = useState(false); const [error, setError] = useState<ApiError>()
  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true); setError(undefined)
    try { await fn(); return true } catch (e) { setError(asError(e)); return false } finally { setBusy(false) }
  }
  return { busy, error, run, clear: () => setError(undefined) }
}

/** The browser's own modal: it holds the focus, and close() puts it back where it was. */
export function Dialog({ title, onClose, onSubmit, footer, children }: { title: string; onClose: () => void; onSubmit: () => void; footer: React.ReactNode; children: React.ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { const d = ref.current!; d.showModal(); d.querySelector<HTMLElement>('input, textarea, select, button')?.focus(); return () => d.close() }, [])
  // Mattermost has its own keys on the page; Escape here closes only this.
  return <dialog ref={ref} className="upg-dialog" aria-label={title} onCancel={(e) => { e.preventDefault(); onClose() }} onKeyDown={(e) => { e.stopPropagation(); if (e.key === 'Escape') { e.preventDefault(); onClose() } }}>
    <form onSubmit={(e) => { e.preventDefault(); e.stopPropagation(); onSubmit() }}><h2>{title}</h2><div className="upg-col">{children}</div><div className="upg-row upg-foot">{footer}</div></form>
  </dialog>
}

export const Confirm = ({ title, body, action, onClose, onYes }: { title: string; body: string; action: string; onClose: () => void; onYes: () => void }) =>
  <Dialog title={title} onClose={onClose} onSubmit={() => { onClose(); onYes() }} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="danger">{action}</Button></>}><p>{body}</p></Dialog>

export const Ext = ({ href, children }: { href: string; children: React.ReactNode }) =>
  /^https?:\/\//i.test(href) ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a> : <>{children}</>

/** Somebody else's text: line breaks kept, web addresses made links. */
export const Plain = ({ text }: { text: string }) =>
  <p className="upg-plain">{text.split(/(https?:\/\/[^\s<>"'|\]]+)/).map((part, i) => (i % 2 ? <Ext key={i} href={part}>{part}</Ext> : part))}</p>

export async function copy(text: string): Promise<void> {
  if (navigator.clipboard) return navigator.clipboard.writeText(text)
  const t = document.body.appendChild(document.createElement('textarea')) // plain http has no clipboard API
  t.value = text; t.select()
  const ok = document.execCommand('copy'); t.remove()
  if (!ok) throw new Error('The browser would not copy it. Select the text and copy it yourself.')
}
export function CopyButton({ text, label }: { text: string; label: string }) {
  const [said, setSaid] = useState(''); const a = useAction()
  return <><Button onClick={() => void a.run(async () => { await copy(text); setSaid('Copied') })}>{label}</Button><span role="status" className="upg-muted">{said}</span><ErrorText error={a.error} /></>
}

const PATH = 'M8.5 19H16a3.5 3.5 0 0 0 0-7H8a3.5 3.5 0 0 1 0-7h7.5'
export const HeaderIcon = () => <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden><circle cx="6" cy="19" r="2.5" /><circle cx="18" cy="5" r="2.5" /><path d={PATH} /></svg>
// The app bar takes an image, which cannot follow the theme: a mid grey reads on light and dark.
export const iconURL = 'data:image/svg+xml,' + encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="#7a7d85" stroke-width="2" stroke-linecap="round"><circle cx="6" cy="19" r="2.5"/><circle cx="18" cy="5" r="2.5"/><path d="${PATH}"/></svg>`)
