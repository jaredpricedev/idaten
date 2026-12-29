// Choosing which channels of this team stay quiet: one list, busiest first, one Save.
import { useEffect, useMemo, useRef, useState, type KeyboardEvent as RK } from 'react'
import { useLocation } from 'wouter'
import { Hash, Lock } from 'lucide-react'
import { create } from 'zustand'
import type { ID } from '@/api/types'
import { Button, Dialog, Input } from '@/ui'
import { get, inTeam, useStore } from '@/state/store'
import { applyMutes } from './actions'
import { currentTeam } from './nav'
import { isDirect } from './sections'
import { busiest, muteDiff } from './mute'

const useMute = create<{ open: boolean }>(() => ({ open: false }))
export const openMute = () => useMute.setState({ open: true })
const close = () => useMute.setState({ open: false })

export function MuteDialog() {
  const open = useMute((s) => s.open); const [loc] = useLocation()
  useEffect(close, [loc])
  return open ? <Choose /> : null
}

function Choose() {
  const team = currentTeam()
  // The order and the first ticks are taken once: a message arriving must not move a row from under the pointer.
  const [{ list, before }] = useState(() => {
    const mine = Object.values(get().channels).filter((c) => !isDirect(c) && inTeam(c, team) && !c.archivedAt)
    return { list: busiest(mine.map((c) => ({ id: c.id, name: c.name, unread: c.unread, kind: c.kind }))) as { id: ID; name: string; unread: number; kind: string }[], before: new Set(mine.filter((c) => c.muted).map((c) => c.id)) }
  })
  const teamName = useStore((s) => s.teams[team ?? '']?.name)
  const [q, setQ] = useState(''); const [on, setOn] = useState(before); const box = useRef<HTMLUListElement>(null); const find = () => document.getElementById('sh-mute-find')
  const shown = useMemo(() => { const w = q.trim().toLowerCase(); return w ? list.filter((c) => c.name.toLowerCase().includes(w)) : list }, [list, q])
  const change = muteDiff(before, on); const dirty = change.mute.length + change.unmute.length > 0
  const flip = (id: ID) => setOn((s) => { const n = new Set(s); if (!n.delete(id)) n.add(id); return n })
  const save = () => { if (!dirty) return; close(); void applyMutes(change.mute, change.unmute) }
  const ticks = () => [...(box.current?.querySelectorAll<HTMLInputElement>('input') ?? [])]
  const keys = (e: RK) => {
    const l = ticks(), i = l.indexOf(e.target as HTMLInputElement); if (i < 0) return
    const to = e.key === 'ArrowDown' ? l[i + 1] : e.key === 'ArrowUp' ? (i ? l[i - 1] : find()) : e.key === 'Home' ? l[0] : e.key === 'End' ? l.at(-1) : undefined
    if (to !== undefined || e.key === 'ArrowDown') { e.preventDefault(); to?.focus() }
  }
  return <Dialog open onClose={close} title="Mute channels" width={460} onSubmit={save}
    footer={<><span className="sh-mute-n grow small muted num" aria-live="polite">{on.size} of {list.length} muted</span><Button onClick={close}>Cancel</Button><Button type="submit" kind="primary" disabled={!dirty}>Save</Button></>}>
    <p className="muted small">A muted channel stays quiet until someone mentions you by name.</p>
    <Input id="sh-mute-find" type="search" autoFocus aria-label={`Find a channel in ${teamName ?? 'this team'}`} placeholder="Find a channel" value={q} onChange={(e) => setQ(e.target.value)}
      onKeyDown={(e) => { if (e.key === 'ArrowDown') { e.preventDefault(); ticks()[0]?.focus() } else if (e.key === 'Enter') { e.preventDefault(); if (q.trim() && shown[0]) flip(shown[0].id); else save() } }} />
    <ul ref={box} className="sh-mute scroll" aria-label="Channels, busiest first" onKeyDown={keys}>
      {shown.map((c) => <li key={c.id}><label className="sh-mute-row">
        <input type="checkbox" checked={on.has(c.id)} onChange={() => flip(c.id)} />
        <span className="sh-pick-icon" aria-hidden>{c.kind === 'private' ? <Lock size={15} /> : <Hash size={16} />}</span>
        <span className="grow truncate">{c.name}</span>
        {c.unread > 0 && <span className="small muted num sh-nowrap">{c.unread > 99 ? '99+' : c.unread} unread</span>}
      </label></li>)}
      {!shown.length && <li className="sh-mute-none muted small">{list.length ? `No channel matches “${q.trim()}”.` : 'You are in no channels in this team yet.'}</li>}
    </ul>
  </Dialog>
}
