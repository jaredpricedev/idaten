// One box for everything: channels, people, pages, commands, an issue key, or a search.
import * as D from '@radix-ui/react-dialog'
import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { FileText, Hash, Lock, Search, SearchX, SquareCheck, Users, X } from 'lucide-react'
import { api } from '@/api/client'
import type { Channel, MyChannel, SearchResult, User } from '@/api/types'
import { Avatar, cx, Flag, IconButton } from '@/ui'
import { addUsers, channelTitle, displayName, get, openDirect } from '@/state/store'
import { openPanel, useDialog } from '@/state/panel'
import { channelCommands, commands, type Command } from './commands'
import { rank } from './fuzzy'
import { fail, useDebounced } from './hooks'
import { currentTeam, go, goChannel, mod, useNav } from './nav'
import { isUnread } from './sections'

interface Hit { key: string; group: string; name: string; note?: string; icon: ReactNode; end?: ReactNode; strong?: boolean; run: () => void | Promise<void> }
const chIcon = (c: Pick<Channel, 'kind'>, u?: User) => c.kind === 'dm' ? <Avatar user={u} size={22} presence={u?.presence} /> : c.kind === 'group' ? <Users size={17} /> : c.kind === 'private' ? <Lock size={16} /> : <Hash size={17} />

const filters = [['#', 'Channels'], ['@', 'People'], ['>', 'Actions']] as const
const commandHit = (c: Command, group: string, note?: string): Hit => ({
  key: 'x' + c.id, group, name: c.name, note, icon: c.icon, end: c.keys && <kbd>{c.keys}</kbd>, run: c.run,
})

export function Switcher({ onClose }: { onClose: () => void }) {
  const [q, setQ] = useState(''); const [selected, select] = useState<string | null>(null)
  const input = useRef<HTMLInputElement>(null), list = useRef<HTMLDivElement>(null)
  const opener = useRef<HTMLElement | null>(null)
  const t = q.trim(), prefix = t[0] === '~' ? '#' : filters.find(([p]) => t[0] === p)?.[0]
  const text = prefix ? t.slice(1).trim() : t
  const dq = useDebounced(text, 160)
  const change = (value: string) => { setQ(value); select(null) }
  const filter = (p: string) => { change((prefix === p ? '' : p) + text); input.current?.focus() }
  const [more, setMore] = useState<{ q: string; users: User[]; channels: { channel: Channel; joined: boolean }[]; pages: SearchResult['pages'] }>({ q: '', users: [], channels: [], pages: [] })
  useEffect(() => {
    if (prefix === '>' || text.length < 2 || dq !== text) return
    const c = new AbortController(), team = currentTeam()
    const quiet = <T,>(p: Promise<T>, d: T) => p.catch(() => d)
    void Promise.all([
      prefix !== '#' ? quiet(api.get<{ items: User[] }>('/users', { q: text, limit: 8 }, c.signal), { items: [] }) : { items: [] },
      prefix !== '@' && team && !get().me!.isGuest ? quiet(api.get<{ items: { channel: Channel; joined: boolean }[] }>(`/teams/${team}/channels`, { q: text }, c.signal), { items: [] }) : { items: [] },
      !prefix ? quiet(api.get<Pick<SearchResult, 'pages'>>('/search', { q: text }, c.signal), { pages: [] }) : { pages: [] },
    ]).then(([u, ch, s]) => {
      if (c.signal.aborted) return
      if (u.items.length) addUsers(u.items)
      setMore({ q: t, users: u.items, channels: ch.items, pages: s.pages ?? [] })
    })
    return () => c.abort()
  }, [dq, prefix, text, t])

  const hits = useMemo<Hit[]>(() => {
    const s = get(), me = s.me!.id, recent = useNav.getState().recent, here = location.pathname.startsWith('/c/') ? location.pathname.split('/')[2] : ''
    const current = s.channels[here], local = current ? channelCommands(current) : []
    const context = current && channelTitle(current, s)
    const contextual = local.map((c) => commandHit(c, `In ${context}`))
    const all = commands()
    const actions = (items: Command[], group: string) => items.map((c) => commandHit(c, group, local.includes(c) ? context : undefined))
    const labels = (c: Command) => [c.name, c.words ?? '']
    if (prefix === '>') {
      if (!text) return [...contextual, ...actions(all, 'Actions')]
      return actions(rank(text, [...local, ...all], labels, undefined, local.length + all.length), 'Actions')
    }
    const mine = Object.values(s.channels).filter((c) => !c.archivedAt); const other = (c: MyChannel) => (c.kind === 'dm' ? s.users[c.memberIds.find((i) => i !== me) ?? me] : undefined)
    const teamName = (c: Pick<Channel, 'teamId'>) => (c.teamId && Object.values(s.teams).filter((x) => x.role).length > 1 ? s.teams[c.teamId]?.name : undefined)
    const chan = (c: MyChannel, group: string): Hit => {
      const peer = other(c), n = c.mentionCount, unread = isUnread(c)
      return {
        key: 'c' + c.id, group, name: channelTitle(c, s), note: teamName(c) ?? (peer && '@' + peer.username),
        icon: chIcon(c, peer), strong: unread, run: () => goChannel(c.id),
        end: n ? <Flag count={n} label={n === 1 ? '1 mention' : `${n} mentions`} />
          : unread && <span className="muted small num">{c.unread} unread</span>,
      }
    }
    if (!t) {
      const waiting = mine.filter((c) => c.mentionCount && c.id !== here).slice(0, 5), seen = new Set(waiting.map((c) => c.id))
      const previous = recent.map((id) => s.channels[id]).filter((c) => c && c.id !== here && !c.archivedAt && !seen.has(c.id))
      return [
        ...waiting.map((c) => chan(c, 'Waiting on you')),
        ...previous.slice(0, 7).map((c) => chan(c, 'Recent conversations')),
        ...actions(all.filter((c) => c.id.startsWith('resume-')).slice(0, 3), 'Parked'),
        ...actions(all.filter((c) => c.id.startsWith('macro-')).slice(0, 3), 'My macros'),
        ...contextual,
        ...actions(all.slice(0, 9), 'Quick actions'),
      ]
    }
    const out: Hit[] = []
    if (s.settings?.jiraEnabled && /^[a-z][a-z0-9_]+-\d+$/i.test(t)) { const key = t.toUpperCase(); out.push({ key: 'jira', group: 'Jira', name: `Open ${key}`, icon: <SquareCheck size={17} />, run: () => openPanel({ kind: 'jira', key }) }) }
    const boost = (c: MyChannel) => { const i = recent.indexOf(c.id); return (i < 0 ? 0 : 90 - i * 3) + (c.mentionCount ? 60 : isUnread(c) ? 30 : 0) - (c.hidden ? 20 : 0) }
    const cs = rank(text, mine.filter((c) => (prefix === '#' ? c.teamId : prefix === '@' ? !c.teamId : true)), (c) => [channelTitle(c, s), c.slug, ...(other(c) ? [other(c)!.username] : [])], boost, 8); out.push(...cs.map((c) => chan(c, 'Channels and conversations')))
    const haveDm = new Set(cs.map((c) => other(c)?.id)); const people = prefix === '#' ? [] : rank(text, [...new Map([...Object.values(s.users), ...(more.q === t ? more.users : [])].map((u) => [u.id, u])).values()].filter((u) => !u.deactivatedAt && u.id !== me && !haveDm.has(u.id)), (u) => [u.displayName, u.username, u.email], undefined, 6)
    out.push(...people.map((u): Hit => ({ key: 'u' + u.id, group: 'People', name: displayName(u), note: '@' + u.username, icon: <Avatar user={u} size={22} presence={u.presence} />, run: async () => { const c = await openDirect([u.id]); goChannel(c.id) } })))
    if (prefix !== '@' && more.q === t) { const known = new Set(mine.map((c) => c.id)); out.push(...more.channels.filter((x) => !x.joined && !known.has(x.channel.id) && rank(text, [x], (y) => [y.channel.name, y.channel.slug, y.channel.purpose]).length).slice(0, 5).map((x): Hit => ({ key: 'j' + x.channel.id, group: 'Channels to join', name: x.channel.name, note: x.channel.purpose, icon: chIcon(x.channel), run: () => goChannel(x.channel.id) }))) }
    if (!prefix) {
      if (more.q === t) out.push(...more.pages.filter((p) => rank(text, [p], (y) => [y.title]).length).slice(0, 4).map((p): Hit => ({ key: 'p' + p.id, group: 'Pages', name: p.title || 'Untitled', note: s.channels[p.channelId] && channelTitle(s.channels[p.channelId], s), icon: <FileText size={17} />, run: () => go(`/c/${p.channelId}/pages/${p.id}`) })))
      out.push(...actions(rank(text, [...local, ...all], labels, undefined, 4, 200), 'Actions'))
      out.push({ key: 'search', group: 'Search', name: `Search messages for “${t}”`, icon: <Search size={17} />, run: () => go('/search?q=' + encodeURIComponent(t)) })
    }
    return out
  }, [t, prefix, text, more])

  // Keep the chosen item stable when a remote result arrives above it.
  const i = Math.max(0, hits.findIndex((h) => h.key === selected))
  useEffect(() => {
    if (!list.current) return
    if (!i) list.current.scrollTop = 0
    else list.current.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [i, hits])
  const pick = (h?: Hit) => { if (!h) return; onClose(); Promise.resolve().then(h.run).catch(fail) }
  const search = prefix !== '>' && !!t
  const keys = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing) return
    const down = e.key === 'ArrowDown' || (e.key === 'n' && e.ctrlKey)
    const up = e.key === 'ArrowUp' || (e.key === 'p' && e.ctrlKey)
    if (down || up) {
      e.preventDefault()
      if (hits.length) select(hits[(i + (down ? 1 : -1) + hits.length) % hits.length].key)
    } else if (e.key === 'Enter') {
      e.preventDefault()
      if (e.ctrlKey || e.metaKey) { if (search) { onClose(); go('/search?q=' + encodeURIComponent(t)) } }
      else pick(hits[i])
    }
  }
  const loading = prefix !== '>' && text.length >= 2 && more.q !== t
  const empty = prefix === '>' ? 'No matching actions' : prefix === '#' ? 'No matching channels' : 'No matching people'
  return <D.Root open onOpenChange={(o) => !o && onClose()}><D.Portal><D.Overlay className="overlay" />
    <D.Content className="dialog sh-switcher" aria-describedby={undefined}
      onOpenAutoFocus={(e) => {
        e.preventDefault()
        opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
        input.current?.focus()
      }}
      onCloseAutoFocus={(e) => {
        e.preventDefault()
        if (!useDialog.getState().dialog && document.activeElement === document.body) opener.current?.focus({ preventScroll: true })
      }}>
      <D.Title className="sr">Find anything</D.Title>
      <div className="sh-switch-in"><Search size={19} aria-hidden />
        <input ref={input} value={q} placeholder="Find anything" aria-label="Find a channel, person, page or command"
          role="combobox" aria-expanded aria-controls="switch-list" aria-autocomplete="list" aria-describedby="switch-help"
          aria-activedescendant={hits[i] ? 'hit-' + hits[i].key : undefined} autoComplete="off" spellCheck={false}
          onChange={(e) => change(e.target.value)} onKeyDown={keys} />
        <IconButton label="Close" shortcut="Esc" onClick={onClose}><X size={17} /></IconButton>
      </div>
      <div className="sh-switch-filters" role="group" aria-label="Filter results">
        {filters.map(([key, name]) => <button type="button" key={key} aria-pressed={prefix === key} onClick={() => filter(key)}>
          <span className="mono" aria-hidden>{key}</span>{name}
        </button>)}
      </div>
      <div ref={list} id="switch-list" role="listbox" aria-label="Results" className="sh-switch-list scroll">
        {hits.map((h, k) => <div key={h.key} role="presentation">
          {(k === 0 || hits[k - 1].group !== h.group) && <div className="menu-label truncate" aria-hidden>{h.group}</div>}
          <div id={'hit-' + h.key} role="option" aria-description={h.group} aria-selected={k === i} className={cx('sh-pick', k === i && 'on')}
            onMouseMove={() => k !== i && select(h.key)} onClick={() => pick(h)}>
            <span className="sh-pick-icon">{h.icon}</span>
            <span className={cx('truncate', h.strong && 'sh-strong')}>{h.name}</span>
            {h.note && <span className="muted small truncate grow">{h.note}</span>}
            {h.end && <span className="sh-pick-end">{h.end}</span>}
          </div>
        </div>)}
      </div>
      <div role="status" className={hits.length ? 'sr' : 'sh-switch-empty'}>
        {hits.length ? (hits.length === 1 ? '1 result' : `${hits.length} results`) : loading ? 'Searching…' : <><SearchX size={22} aria-hidden /><b>{empty}</b>Try a shorter name or remove the filter.</>}
      </div>
      <div className="sh-switch-help" id="switch-help">
        <span className="sr">Type # for channels, @ for people or &gt; for actions.</span>
        <span><kbd>↑</kbd><kbd>↓</kbd> Move</span>
        <span><kbd>Enter</kbd> Select</span>
        {search && <span><kbd>{mod}Enter</kbd> Search messages</span>}
        <span><kbd>Esc</kbd> Close</span>
      </div>
    </D.Content>
  </D.Portal></D.Root>
}
