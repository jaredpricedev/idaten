// One box for everything: channels, people, pages, commands, an issue key, or a search.
import * as D from '@radix-ui/react-dialog'
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { FileText, Hash, Lock, Search, SquareCheck, Users } from 'lucide-react'
import { api } from '@/api/client'
import type { Channel, MyChannel, SearchResult, User } from '@/api/types'
import { Avatar, cx, Flag } from '@/ui'
import { addUsers, channelTitle, displayName, get, openDirect } from '@/state/store'
import { openPanel, useDialog } from '@/state/panel'
import { commands } from './commands'
import { rank } from './fuzzy'
import { fail, useDebounced } from './hooks'
import { currentTeam, go, goChannel, useNav } from './nav'
import { isUnread } from './sections'

interface Hit { key: string; group: string; name: string; note?: string; icon: ReactNode; end?: ReactNode; strong?: boolean; run: () => void | Promise<void> }
const chIcon = (c: Pick<Channel, 'kind'>, u?: User) => c.kind === 'dm' ? <Avatar user={u} size={22} presence={u?.presence} /> : c.kind === 'group' ? <Users size={17} /> : c.kind === 'private' ? <Lock size={16} /> : <Hash size={17} />

export function Switcher({ onClose }: { onClose: () => void }) {
  const [q, setQ] = useState(''); const [at, setAt] = useState(0); const dq = useDebounced(q.trim(), 160)
  const [more, setMore] = useState<{ q: string; users: User[]; channels: { channel: Channel; joined: boolean }[]; pages: SearchResult['pages'] }>({ q: '', users: [], channels: [], pages: [] })
  useEffect(() => {
    if (dq.length < 2) return; const c = new AbortController(); const team = currentTeam(); const quiet = <T,>(p: Promise<T>, d: T) => p.catch(() => d)
    void Promise.all([quiet(api.get<{ items: User[] }>('/users', { q: dq, limit: 8 }, c.signal), { items: [] }), team && !get().me!.isGuest ? quiet(api.get<{ items: { channel: Channel; joined: boolean }[] }>(`/teams/${team}/channels`, { q: dq }, c.signal), { items: [] }) : { items: [] }, quiet(api.get<Pick<SearchResult, 'pages'>>('/search', { q: dq }, c.signal), { pages: [] })])
      .then(([u, ch, s]) => { if (c.signal.aborted) return; addUsers(u.items); setMore({ q: dq, users: u.items, channels: ch.items, pages: s.pages ?? [] }) }); return () => c.abort()
  }, [dq])

  const hits = useMemo<Hit[]>(() => {
    const s = get(), me = s.me!.id, recent = useNav.getState().recent, here = location.pathname.split('/')[2]; const t = q.trim()
    const mine = Object.values(s.channels).filter((c) => !c.archivedAt); const other = (c: MyChannel) => (c.kind === 'dm' ? s.users[c.memberIds.find((i) => i !== me) ?? me] : undefined)
    const teamName = (c: Pick<Channel, 'teamId'>) => (c.teamId && Object.values(s.teams).filter((x) => x.role).length > 1 ? s.teams[c.teamId]?.name : undefined)
    const chan = (c: MyChannel, group: string): Hit => ({ key: 'c' + c.id, group, name: channelTitle(c, s), note: teamName(c) ?? (c.kind === 'dm' && other(c) ? '@' + other(c)!.username : undefined), icon: chIcon(c, other(c)), strong: isUnread(c), end: c.mentionCount ? <Flag count={c.mentionCount} label={`${c.mentionCount} mentions`} /> : undefined, run: () => goChannel(c.id) })
    if (!t) {
      const waiting = mine.filter((c) => c.mentionCount && c.id !== here).slice(0, 5), seen = new Set(waiting.map((c) => c.id))
      return [...waiting.map((c) => chan(c, 'Waiting on you')), ...recent.map((i) => s.channels[i]).filter((c) => c && c.id !== here && !c.archivedAt && !seen.has(c.id)).slice(0, 7).map((c) => chan(c, 'Recent')), ...commands().slice(0, 9).map((c): Hit => ({ key: 'x' + c.id, group: 'Go to', name: c.name, icon: c.icon, end: c.keys && <kbd>{c.keys}</kbd>, run: c.run }))]
    }
    const text = t.replace(/^[#@~]/, ''), only = t[0]; const out: Hit[] = []
    if (s.settings?.jiraEnabled && /^[a-z][a-z0-9_]+-\d+$/i.test(t)) { const key = t.toUpperCase(); out.push({ key: 'jira', group: 'Jira', name: `Open ${key}`, icon: <SquareCheck size={17} />, run: () => openPanel({ kind: 'jira', key }) }) }
    const boost = (c: MyChannel) => { const i = recent.indexOf(c.id); return (i < 0 ? 0 : 90 - i * 3) + (c.mentionCount ? 60 : isUnread(c) ? 30 : 0) - (c.hidden ? 20 : 0) }
    const cs = rank(text, mine.filter((c) => (only === '#' || only === '~' ? c.teamId : only === '@' ? !c.teamId : true)), (c) => [channelTitle(c, s), c.slug, ...(other(c) ? [other(c)!.username] : [])], boost, 8); out.push(...cs.map((c) => chan(c, 'Channels and conversations')))
    const haveDm = new Set(cs.map((c) => other(c)?.id)); const people = only === '#' || only === '~' ? [] : rank(text, [...new Map([...Object.values(s.users), ...(more.q && t.startsWith(more.q.slice(0, 2)) ? more.users : [])].map((u) => [u.id, u])).values()].filter((u) => !u.deactivatedAt && u.id !== me && !haveDm.has(u.id)), (u) => [u.displayName, u.username, u.email], undefined, 6)
    out.push(...people.map((u): Hit => ({ key: 'u' + u.id, group: 'People', name: displayName(u), note: '@' + u.username, icon: <Avatar user={u} size={22} presence={u.presence} />, run: async () => { const c = await openDirect([u.id]); goChannel(c.id) } })))
    if (only !== '@') { const known = new Set(mine.map((c) => c.id)); out.push(...more.channels.filter((x) => !x.joined && !known.has(x.channel.id) && rank(text, [x], (y) => [y.channel.name, y.channel.slug, y.channel.purpose]).length).slice(0, 5).map((x): Hit => ({ key: 'j' + x.channel.id, group: 'Channels to join', name: x.channel.name, note: x.channel.purpose, icon: chIcon(x.channel), run: () => goChannel(x.channel.id) }))) }
    if (!'#@~'.includes(only)) {
      out.push(...more.pages.filter((p) => rank(text, [p], (y) => [y.title]).length).slice(0, 4).map((p): Hit => ({ key: 'p' + p.id, group: 'Pages', name: p.title || 'Untitled', note: s.channels[p.channelId] && channelTitle(s.channels[p.channelId], s), icon: <FileText size={17} />, run: () => go(`/c/${p.channelId}/pages/${p.id}`) })))
      out.push(...rank(text, commands(), (c) => [c.name, c.words ?? ''], undefined, 4, 200).map((c): Hit => ({ key: 'x' + c.id, group: 'Go to', name: c.name, icon: c.icon, end: c.keys && <kbd>{c.keys}</kbd>, run: c.run })))
      out.push({ key: 'search', group: 'Search', name: `Search messages for “${t}”`, icon: <Search size={17} />, run: () => go('/search?q=' + encodeURIComponent(t)) })
    }
    return out
  }, [q, more])
  const i = Math.min(at, hits.length - 1); const list = useRef<HTMLDivElement>(null)
  useEffect(() => { list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' }) }, [i, hits])
  const pick = (h?: Hit) => { if (!h) return; onClose(); Promise.resolve().then(h.run).catch(fail) }
  return <D.Root open onOpenChange={(o) => !o && onClose()}><D.Portal><D.Overlay className="overlay" /><D.Content className="dialog sh-switcher" aria-describedby={undefined} onCloseAutoFocus={(e) => { if (useDialog.getState().dialog) e.preventDefault() }}>
    <D.Title className="sr">Find anything</D.Title>
    <div className="sh-switch-in"><Search size={18} aria-hidden /><input autoFocus value={q} placeholder="Channel, person, page or command" aria-label="Find a channel, person, page or command" role="combobox" aria-expanded aria-controls="switch-list" aria-activedescendant={hits[i] ? 'hit-' + hits[i].key : undefined} autoComplete="off" spellCheck={false} onChange={(e) => { setQ(e.target.value); setAt(0) }}
      onKeyDown={(e) => { const n = hits.length; if (e.key === 'ArrowDown' || (e.key === 'n' && e.ctrlKey)) { e.preventDefault(); setAt((i + 1) % n) } else if (e.key === 'ArrowUp' || (e.key === 'p' && e.ctrlKey)) { e.preventDefault(); setAt((i - 1 + n) % n) } else if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); if ((e.ctrlKey || e.metaKey) && q.trim()) { onClose(); go('/search?q=' + encodeURIComponent(q.trim())) } else pick(hits[i]) } }} /></div>
    <div ref={list} id="switch-list" role="listbox" aria-label="Results" className="sh-switch-list scroll">{hits.map((h, k) => <div key={h.key} role="presentation">{(k === 0 || hits[k - 1].group !== h.group) && <div className="menu-label" role="presentation">{h.group}</div>}
      <div id={'hit-' + h.key} role="option" aria-selected={k === i} className={cx('sh-pick', k === i && 'on')} onMouseMove={() => k !== i && setAt(k)} onClick={() => pick(h)}><span className="sh-pick-icon">{h.icon}</span><span className={cx('truncate', h.strong && 'sh-strong')}>{h.name}</span>{h.note && <span className="muted small truncate grow">{h.note}</span>}{h.end && <span className="sh-pick-end">{h.end}</span>}</div></div>)}</div>
  </D.Content></D.Portal></D.Root>
}
