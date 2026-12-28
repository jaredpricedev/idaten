// Choosing people: type to search, Enter adds, Backspace removes the last one.
import { useEffect, useId, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { api } from '@/api/client'
import type { ID, User } from '@/api/types'
import { Avatar, cx } from '@/ui'
import { addUsers, displayName, get } from '@/state/store'
import { useDebounced } from './hooks'
import { rank } from './fuzzy'

export function PeoplePicker({ value, onChange, label, query, max = 50, exclude = [], hint, autoFocus }: { value: User[]; onChange: (l: User[]) => void; label: string; query?: Record<string, string | undefined>; max?: number; exclude?: ID[]; hint?: string; autoFocus?: boolean }) {
  const [q, setQ] = useState(''); const [found, setFound] = useState<User[]>([]); const [at, setAt] = useState(0); const [open, setOpen] = useState(false); const [err, setErr] = useState(''); const [done, setDone] = useState('')
  const id = useId(); const box = useRef<HTMLInputElement>(null); const dq = useDebounced(q.trim(), 140); const key = JSON.stringify(query ?? {})
  useEffect(() => { const c = new AbortController(); setErr('')
    api.get<{ items: User[] }>('/users', { q: dq, limit: 12, ...query }, c.signal).then((r) => { addUsers(r.items); setFound(r.items); setDone(dq); setAt(0) }).catch((e) => { if (e.name !== 'AbortError') setErr(e.message) }); return () => c.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [dq, key])
  // People already known answer at once; the server's list follows.
  const known = dq !== done && q && !query ? rank(q, Object.values(get().users).filter((u) => !u.deactivatedAt), (u) => [u.displayName, u.username], undefined, 8) : []
  const skip = new Set([...exclude, ...value.map((u) => u.id)]); const list = [...new Map([...known, ...found].map((u) => [u.id, u])).values()].filter((u) => !skip.has(u.id) && !u.deactivatedAt); const show = open && value.length < max
  const add = (u?: User) => { if (!u || value.length >= max) return; onChange([...value, u]); setQ(''); box.current?.focus() }
  return <div className="sh-people"><label htmlFor={id}>{label}</label>
    <div className="sh-people-box" onClick={() => box.current?.focus()}>
      {value.map((u) => <span key={u.id} className="sh-people-chip"><Avatar user={u} size={18} />{displayName(u)}<button type="button" aria-label={`Remove ${displayName(u)}`} onClick={() => onChange(value.filter((x) => x.id !== u.id))}><X size={13} /></button></span>)}
      <input ref={box} id={id} value={q} autoFocus={autoFocus} autoComplete="off" role="combobox" aria-expanded={show} aria-controls={id + 'l'} aria-activedescendant={show && list[at] ? id + list[at].id : undefined} aria-describedby={hint ? id + 'h' : undefined} placeholder={value.length ? '' : 'Name, username or email'}
        onFocus={() => setOpen(true)} onBlur={() => setOpen(false)} onChange={(e) => { setQ(e.target.value); setOpen(true); setAt(0) }}
        onKeyDown={(e) => { if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); setOpen(true); setAt((i) => Math.max(0, Math.min(list.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))) } else if (e.key === 'Enter' && show && list[at] && (q || !value.length)) { e.preventDefault(); add(list[at]) } else if (e.key === 'Backspace' && !q && value.length) onChange(value.slice(0, -1)); else if (e.key === 'Escape' && q) { e.preventDefault(); e.stopPropagation(); setQ('') } }} />
    </div>
    {hint && <div id={id + 'h'} className="hint">{hint}</div>}{err && <div className="error" role="alert">{err}</div>}
    {(open || autoFocus) && <div id={id + 'l'} role="listbox" aria-label="People" className="sh-people-list scroll">
      {list.map((u, i) => <div key={u.id} id={id + u.id} role="option" aria-selected={i === at} className={cx('sh-pick', i === at && 'on')} onMouseMove={() => i !== at && setAt(i)} onMouseDown={(e) => { e.preventDefault(); add(u) }}><Avatar user={u} size={26} presence={u.presence} /><span className="grow truncate">{displayName(u)} <span className="muted small">@{u.username}</span></span>{u.isGuest && <span className="small muted">Guest</span>}{u.kind === 'bot' && <span className="small muted">Bot</span>}</div>)}
      {!list.length && !err && dq === done && <p className="side-none">{q ? `Nobody matches “${q}”.` : 'Everyone here is already included.'}</p>}
    </div>}</div>
}
