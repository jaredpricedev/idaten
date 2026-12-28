// Pieces shared by the administration screens.
import { useEffect, useState, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { ID, MyChannel, User } from '@/api/types'
import { Button, Input, ask } from '@/ui'
import { can, channelTitle, get } from '@/state/store'
import { useDebounced } from '@/shell/hooks'

export function Section({ title, actions, intro, children }: { title: string; actions?: ReactNode; intro?: ReactNode; children: ReactNode }) {
  return <section className="adm-section">
    <header className="adm-head"><h2>{title}</h2>{actions}</header>
    {intro && <p className="adm-intro muted small">{intro}</p>}
    {children}
  </section>
}
/** Wide tables scroll on their own, so the page never does sideways. */
export function Table({ label, head, children, empty }: { label: string; head: ReactNode[]; children: ReactNode; empty?: ReactNode }) {
  return <div className="adm-table" role="region" aria-label={label} tabIndex={0}>
    <table className="table"><thead><tr>{head.map((h, i) => <th key={i} scope="col">{h || <span className="sr">Actions</span>}</th>)}</tr></thead><tbody>{children}</tbody></table>
    {empty && <p className="adm-empty muted small">{empty}</p>}
  </div>
}
export const ReadOnly = ({ children }: { children: ReactNode }) => <p className="adm-note small" role="note">{children}</p>

export const words = (s: string) => s.split(',').map((x) => x.trim()).filter(Boolean)

export function query(o: Record<string, string>) {
  const s = new URLSearchParams(Object.entries(o).filter(([, v]) => v)).toString()
  return s ? '?' + s : ''
}

let unsaved = false
/** Ask before leaving a screen with edits that have not been saved: links, buttons that navigate, and closing the tab. */
export function useGuard(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return
    unsaved = true
    const unload = (e: BeforeUnloadEvent) => e.preventDefault()
    const push = history.pushState
    history.pushState = function (state, title, url) {
      const go = () => push.call(history, state, title, url)
      if (!unsaved || !url || new URL(url, location.href).pathname === location.pathname) return go()
      void confirmLeave().then((ok) => { if (ok) go() })
    }
    addEventListener('beforeunload', unload)
    return () => { unsaved = false; history.pushState = push; removeEventListener('beforeunload', unload) }
  }, [dirty])
}
export async function confirmLeave() {
  if (!unsaved) return true
  const ok = await ask({ title: 'Leave without saving?', body: 'Your changes on this screen have not been saved.', action: 'Discard changes', danger: true })
  if (ok) unsaved = false
  return ok
}

export interface Pick { id: ID; label: string }
function Picker({ label, chosen, onChange, search, placeholder, one }: { label: string; chosen: Pick[]; onChange: (l: Pick[]) => void; search: (q: string) => Promise<Pick[]>; placeholder: string; one?: boolean }) {
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Pick[] | null>(null)
  const debounced = useDebounced(q.trim(), 200)
  useEffect(() => {
    let live = true
    if (!debounced) setFound(null)
    else search(debounced).then((l) => live && setFound(l), () => live && setFound([]))
    return () => { live = false }
  }, [debounced])
  const add = (p: Pick) => { onChange(one ? [p] : [...chosen.filter((c) => c.id !== p.id), p]); setQ(''); setFound(null) }
  return <div className="field">
    <span className="label">{label}</span>
    {!!chosen.length && <ul className="adm-chosen">{chosen.map((c) => <li key={c.id}><span className="truncate">{c.label}</span>
      <button type="button" className="icon-btn sm" aria-label={`Remove ${c.label}`} onClick={() => onChange(chosen.filter((x) => x.id !== c.id))}><X size={14} /></button></li>)}</ul>}
    <Input aria-label={label} placeholder={placeholder} value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); if (found?.[0]) add(found[0]) } }} />
    {found && <ul className="adm-found" aria-label={`${label}: matches`}>{found.length ? found.map((p) => <li key={p.id}><button type="button" className="menu-item" onClick={() => add(p)}>{p.label}</button></li>) : <li className="muted small adm-none">No match</li>}</ul>}
  </div>
}

const person = (u: User): Pick => ({ id: u.id, label: `${u.displayName || u.username} (@${u.username})` })
export const searchPeople = async (q: string) => (await api.get<List<User>>('/users', { q, limit: 8 })).items.map(person)
export const PeoplePicker = (p: { label: string; chosen: Pick[]; onChange: (l: Pick[]) => void; one?: boolean }) => <Picker {...p} search={searchPeople} placeholder="Search by name or username" />

const UUID = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/i
const allChannels = () => can('teams.manage') || can('compliance.manage')
const mine = (c: MyChannel): Pick => ({ id: c.id, label: channelTitle(c) })
export async function searchChannels(q: string): Promise<Pick[]> {
  const id = UUID.exec(q)?.[0]
  if (id) return [{ id, label: get().channels[id] ? mine(get().channels[id]).label : `Channel ${id}` }]
  if (allChannels()) {
    const r = await api.get<List<{ id: ID; name: string; teamId: ID }>>('/admin/channels', { q, limit: 8 })
    return r.items.map((c) => ({ id: c.id, label: get().teams[c.teamId] ? `${c.name} (${get().teams[c.teamId].name})` : c.name }))
  }
  return Object.values(get().channels).map(mine).filter((c) => c.label.toLowerCase().includes(q.toLowerCase())).slice(0, 8)
}
export const ChannelPicker = (p: { label: string; chosen: Pick[]; onChange: (l: Pick[]) => void; one?: boolean }) =>
  <Picker {...p} search={searchChannels} placeholder={allChannels() ? 'Search channels, or paste a channel link' : 'Your channels, or paste a channel link or ID'} />

export function More({ next, busy, onClick }: { next: string; busy: boolean; onClick: () => void }) {
  return next ? <div className="adm-more"><Button small busy={busy} onClick={onClick}>Load more</Button></div> : null
}

/** A list the server pages with a cursor. */
export function usePaged<T>(path: string, params: Record<string, string>) {
  const [state, setState] = useState<{ items: T[] | null; next: string; error: string; busy: boolean }>({ items: null, next: '', error: '', busy: false })
  const [n, setN] = useState(0)
  const key = path + query(params)
  useEffect(() => {
    const stop = new AbortController()
    setState((s) => ({ ...s, busy: true, error: '' }))
    api.get<List<T>>(path, params, stop.signal).then((r) => setState({ items: r.items, next: r.nextCursor, error: '', busy: false }),
      (e) => { if (!stop.signal.aborted) setState({ items: null, next: '', error: e.message, busy: false }) })
    return () => stop.abort()
  }, [key, n])
  const more = async () => {
    setState((s) => ({ ...s, busy: true }))
    try { const r = await api.get<List<T>>(path, { ...params, cursor: state.next }); setState((s) => ({ items: [...(s.items ?? []), ...r.items], next: r.nextCursor, error: '', busy: false })) }
    catch (e) { setState((s) => ({ ...s, busy: false, error: (e as Error).message })) }
  }
  return { ...state, more, reload: () => setN((x) => x + 1), replace: (f: (l: T[]) => T[]) => setState((s) => ({ ...s, items: s.items && f(s.items) })) }
}
