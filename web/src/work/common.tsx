// Shared pieces of the work screens: loading, errors, the searchable picker and team/people helpers.
import { useCallback, useEffect, useId, useRef, useState, type ReactElement, type ReactNode } from 'react'
import { api, Failure, type List } from '@/api/client'
import { copyText } from '@/lib/markdown'
import type { ID, Team, User } from '@/api/types'
import { on } from '@/state/socket'
import { addUsers, displayName, need, useShared, useStore } from '@/state/store'
import { Avatar, Button, Popover, Skeleton, Spinner, cx, toast } from '@/ui'
import './work.css'

export const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))
export const failed = (e: unknown) => toast(errText(e), { error: true })

export interface Loaded<T> { data: T | undefined; error: Failure | undefined; slow: boolean; loading: boolean; reload: () => Promise<void>; set: (f: T | ((old: T) => T)) => void }
/** Fetch when the key changes. Old data stays on screen during a reload; a late answer to an old key is dropped. */
export function useLoad<T>(key: string | null, fn: () => Promise<T>): Loaded<T> {
  const [s, setS] = useState<{ key: string | null; data?: T; error?: Failure; loading: boolean }>({ key, loading: !!key })
  const [slow, setSlow] = useState(false)
  const gen = useRef(0); const run = useRef(fn); run.current = fn
  const reload = useCallback(async () => {
    if (key === null) return
    const n = ++gen.current
    setS((o) => ({ key, data: o.key === key ? o.data : undefined, loading: true }))
    try { const data = await run.current(); if (n === gen.current) setS({ key, data, loading: false }) }
    catch (e) { if (n === gen.current) setS((o) => ({ key, data: o.data, error: e as Failure, loading: false })) }
  }, [key])
  useEffect(() => { void reload() }, [reload])
  useEffect(() => { setSlow(false); if (!s.loading) return; const t = setTimeout(() => setSlow(true), 150); return () => clearTimeout(t) }, [s.loading, key])
  const set = useCallback((f: T | ((old: T) => T)) => setS((o) => (o.data === undefined && typeof f === 'function' ? o : { ...o, data: typeof f === 'function' ? (f as (old: T) => T)(o.data as T) : f })), [])
  const current = s.key === key
  return { data: current ? s.data : undefined, error: current ? s.error : undefined, loading: s.loading, slow, reload, set }
}
/** Reload when any of these events arrive (several in a burst count once). */
export function useReloadOn(types: string[], reload: () => unknown, match?: (d: any) => boolean) {
  const f = useRef({ reload, match }); f.current = { reload, match }
  useEffect(() => {
    let t = 0
    const go = (d: any) => { if (f.current.match && !f.current.match(d)) return; clearTimeout(t); t = window.setTimeout(() => void f.current.reload(), 250) }
    const off = [...types.map((x) => on(x, go)), on('hello', (d: { resumed: boolean }) => { if (!d.resumed) void f.current.reload() })]
    return () => { clearTimeout(t); off.forEach((u) => u()) }
  }, [types.join()]) // eslint-disable-line react-hooks/exhaustive-deps
}

export function ErrorBox({ error, retry, children }: { error: unknown; retry?: () => void; children?: ReactNode }) {
  return <div className="wk-error" role="alert"><span>{errText(error)}</span>{retry && <Button small onClick={retry}>Try again</Button>}{children}</div>
}
/** The three states every fetched screen has. */
export function Loading<T>({ q, lines, children }: { q: Loaded<T>; lines?: number; children: (data: T) => ReactNode }) {
  if (q.data !== undefined) return <>{q.error && <ErrorBox error={q.error} retry={q.reload} />}{children(q.data)}</>
  if (q.error) return <ErrorBox error={q.error} retry={q.reload} />
  return q.slow ? <Skeleton lines={lines} /> : null
}

export interface Option { id: string; label: string; detail?: ReactNode; icon?: ReactNode; checked?: boolean; disabled?: boolean }
/** A button that opens a list to choose from, with type-to-search. Two clicks, or arrows and Enter. */
export function Picker({ trigger, label, options, search, onPick, onOpen, loading, note, open: given, onOpenChange }: {
  trigger: ReactElement; label: string; options: Option[] | ((q: string) => Option[] | Promise<Option[]>); search?: boolean
  onPick: (id: string, o: Option) => void; onOpen?: () => void; loading?: boolean; note?: ReactNode; open?: boolean; onOpenChange?: (o: boolean) => void
}) {
  const [own, setOwn] = useState(false); const open = given ?? own
  const change = (o: boolean) => { setOwn(o); onOpenChange?.(o); if (o) onOpen?.() }
  return <Popover trigger={trigger} open={open} onOpenChange={change} className="wk-picker">
    {open && <PickerList label={label} options={options} search={search} loading={loading} note={note} onPick={(id, o) => { change(false); onPick(id, o) }} />}
  </Popover>
}
function PickerList({ label, options, search, onPick, loading, note }: { label: string; options: Parameters<typeof Picker>[0]['options']; search?: boolean; onPick: (id: string, o: Option) => void; loading?: boolean; note?: ReactNode }) {
  const [q, setQ] = useState(''); const [found, setFound] = useState<Option[]>([]); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const [at, setAt] = useState(0); const box = useRef<HTMLDivElement>(null); const id = useId(); const gen = useRef(0)
  const fn = typeof options === 'function' ? options : null
  useEffect(() => {
    if (!fn) return
    const n = ++gen.current; setBusy(true); setErr('')
    const t = setTimeout(async () => { try { const r = await fn(q); if (n === gen.current) { setFound(r); setAt(0) } } catch (e) { if (n === gen.current) setErr(errText(e)) } finally { if (n === gen.current) setBusy(false) } }, q ? 200 : 0)
    return () => clearTimeout(t)
  }, [q]) // eslint-disable-line react-hooks/exhaustive-deps
  const list = fn ? found : (options as Option[]).filter((o) => o.label.toLowerCase().includes(q.toLowerCase()))
  const i = Math.min(at, Math.max(0, list.length - 1))
  useEffect(() => { box.current?.querySelector('[data-on="true"]')?.scrollIntoView({ block: 'nearest' }) }, [i])
  const key = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') setAt((i + 1) % (list.length || 1)); else if (e.key === 'ArrowUp') setAt((i - 1 + list.length) % (list.length || 1))
    else if (e.key === 'Home' && !search) setAt(0); else if (e.key === 'End' && !search) setAt(list.length - 1)
    else if (e.key === 'Enter') { if (list[i] && !list[i].disabled) onPick(list[i].id, list[i]) } else return
    e.preventDefault(); e.stopPropagation()
  }
  const active = list[i] ? `${id}-${i}` : undefined
  return <div onKeyDown={key}>
    {search && <input className="input wk-picker-q" autoFocus role="combobox" aria-expanded aria-controls={id} aria-activedescendant={active} aria-label={label} placeholder={label} value={q} onChange={(e) => { setQ(e.target.value); setAt(0) }} />}
    <div ref={(el) => { box.current = el; if (el && !search && !el.contains(document.activeElement)) el.focus() }} id={id} role="listbox" aria-label={label} tabIndex={search ? -1 : 0} aria-activedescendant={search ? undefined : active} className="wk-picker-list">
      {list.map((o, n) => <button key={o.id} id={`${id}-${n}`} type="button" role="option" tabIndex={-1} aria-selected={n === i} data-on={n === i} aria-checked={o.checked} disabled={o.disabled} className="menu-item" onMouseMove={() => setAt(n)} onClick={() => onPick(o.id, o)}>
        {o.icon}<span className="grow truncate">{o.label}</span>{o.detail && <span className="muted">{o.detail}</span>}{o.checked && <span aria-label="current">✓</span>}</button>)}
    </div>
    {(busy || loading) && <div className="wk-picker-note"><Spinner size={14} /> Looking</div>}
    {err && <div className="wk-picker-note error" role="alert">{err}</div>}
    {!busy && !loading && !err && !list.length && !note && <div className="wk-picker-note">Nothing matches.</div>}
    {note && <div className="wk-picker-note">{note}</div>}
  </div>
}

// ───── teams and people
export function useTeam(): [Team | undefined, (id: ID) => void, Team[]] {
  const teams = useShared((s) => Object.values(s.teams).filter((t) => t.role && !t.archivedAt).sort((a, b) => a.name.localeCompare(b.name)))
  const last = useStore((s) => s.me?.prefs.lastTeamId)
  const [pick, setPick] = useState(() => localStorage.getItem('idaten.work.team') ?? '')
  const team = teams.find((t) => t.id === pick) ?? teams.find((t) => t.id === last) ?? teams[0]
  return [team, (id) => { localStorage.setItem('idaten.work.team', id); setPick(id) }, teams]
}
export async function teamMembers(teamId: ID, q = '') {
  const r = await api.get<List<{ user: User }>>(`/teams/${teamId}/members`, { q })
  const users = r.items.map((m) => m.user); addUsers(users); return users
}
/** People of a team as picker options. `none` adds a way to clear the choice. */
export const peopleOptions = (teamId: ID, current: ID | null | undefined, none = 'No one') => async (q: string): Promise<Option[]> => [
  ...(q || !none ? [] : [{ id: '', label: none, checked: !current }]),
  ...(await teamMembers(teamId, q)).filter((u) => !u.deactivatedAt).map((u) => ({ id: u.id, label: displayName(u), detail: '@' + u.username, icon: <Avatar user={u} size={20} />, checked: u.id === current })),
]
export function Person({ id, teamId, onPick, label = 'Assignee', size = 20, compact, none = 'Unassigned' }: { id: ID | null; teamId: ID; onPick?: (id: ID | null) => void; label?: string; size?: number; compact?: boolean; none?: string }) {
  const user = useStore((s) => (id ? s.users[id] : undefined))
  useEffect(() => need([id]), [id])
  const name = id ? displayName(user) : none
  const inner = <>{id ? <Avatar user={user} size={size} /> : <span className="wk-nobody" style={{ width: size, height: size }} aria-hidden />}{!compact && <span className="truncate">{name}</span>}</>
  if (!onPick) return <span className="wk-person" title={name}>{inner}{compact && <span className="sr">{name}</span>}</span>
  return <Picker label={label} search options={peopleOptions(teamId, id)} onPick={(v) => onPick(v || null)} trigger={<button type="button" className={cx('wk-chip', compact && 'icon')} aria-label={`${label}: ${name}. Change`} title={name}>{inner}</button>} />
}

// ───── dates
export const isoDay = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
export const shortDay = (s: string) => { const d = new Date(s.length === 10 ? s + 'T00:00:00' : s); return d.toLocaleDateString([], { month: 'short', day: 'numeric', year: d.getFullYear() === new Date().getFullYear() ? undefined : 'numeric' }) }
export const overdue = (day: string | null | undefined) => !!day && day < isoDay(new Date())
export const toLocalInput = (t: string | null) => { if (!t) return ''; const d = new Date(t); return `${isoDay(d)}T${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}` }
export function useNow(ms = 30000) { const [n, set] = useState(Date.now()); useEffect(() => { const t = setInterval(() => set(Date.now()), ms); return () => clearInterval(t) }, [ms]); return n }
export async function copy(text: string, what = 'Copied') { if (await copyText(text)) toast(what) }
/** Text written by someone else, shown as text, with web addresses made into links. */
export function Plain({ text, className }: { text: string; className?: string }) {
  return <div className={cx('wk-plain', className)}>{text.split(/(https?:\/\/[^\s<>"')\]|]+)/g).map((p, i) => (i % 2 ? <a key={i} href={p} target="_blank" rel="noopener noreferrer">{p}</a> : p))}</div>
}
