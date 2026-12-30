import { memo, useEffect, useMemo, useRef, useState, type KeyboardEvent as RK, type PointerEvent as RP, type ReactNode, type RefObject } from 'react'
import * as M from '@radix-ui/react-dropdown-menu'
import { Bell, Bookmark, CircleQuestionMark, FlaskConical, ChevronDown, ChevronRight, Ellipsis, Hash, KanbanSquare, Lock, LogOut, Keyboard, MessagesSquare, PencilLine, Phone, Plus, Search, Settings, Shield, Smile, FilePenLine, ListChecks, Check } from 'lucide-react'
import { useLocation } from 'wouter'
import type { ID } from '@/api/types'
import { ask, Avatar, keepDialogFocus, Button, cx, Dialog, Field, Flag, Input, Menu, toast, Tip, edge } from '@/ui'
import { Landscape } from '@/ui/Landscape'
import { can, channelTitle, displayName, get, inTeam, useMe, useShared, useStore } from '@/state/store'
import { openDialog } from '@/state/panel'
import { useLink } from '@/state/socket'
import { closeDrawer, currentTeam, foldDefault, go, goChannel, mod, saveSections, sawCatchUp, showInCatchUp, sortDefault, switchTeam, useNav, useTeamId } from './nav'
import { showAround, showWalks } from '@/guide/state'
import { isDirect, isUnread, layoutSelector, moveChannel, moveSection, type LayoutSection } from './sections'
import { profileName } from './shortcuts'
import { ParkedMenu, modeItems } from './Modes'
import { RowMenu, openRowMenu } from './RowMenu'
import { applyMutes, markChannelRead, setPresence, signOut } from './actions'
import { openMute } from './Mute'
import { flagText, sectionMute, startText } from './mute'
import { create } from 'zustand'
import { useShallow } from 'zustand/react/shallow'

const useDrag = Object.assign(create<{ id: ID | null; line: { top: number; whole: number } | null }>(() => ({ id: null, line: null })), { moved: false })

export function Sidebar() {
  const drawer = useNav((s) => s.drawer); const el = useRef<HTMLElement>(null)
  // Swipe left closes the drawer on a phone.
  const touch = useRef<{ x: number; y: number } | null>(null)
  useEffect(() => { if (drawer) el.current?.querySelector<HTMLElement>('.side-search')?.focus({ preventScroll: true }) }, [drawer])
  return <nav ref={el} className="side" data-open={drawer || undefined} aria-label="Channels and views"
    onTouchStart={(e) => { touch.current = { x: e.touches[0].clientX, y: e.touches[0].clientY } }}
    onTouchEnd={(e) => { const t = touch.current, c = e.changedTouches[0]; touch.current = null; if (drawer && t && t.x - c.clientX > 70 && Math.abs(t.y - c.clientY) < 50) closeDrawer() }}
    onKeyDown={(e) => { if (e.key === 'Escape' && drawer && !e.defaultPrevented) closeDrawer() }}>
    <Top /><Views /><ParkedMenu /><Channels /><Foot /><RowMenu />
  </nav>
}

function Top() {
  const team = useTeamId(); const teams = useStore((s) => s.teams); const guest = useStore((s) => !!s.me?.isGuest)
  const mine = useMemo(() => Object.values(teams).filter((t) => t.role && !t.archivedAt).sort((a, b) => a.name.localeCompare(b.name)), [teams])
  // "id:mentions:unread" per team; a string keeps this from re-rendering on every message
  const state = useShared((s) => { const m = new Map<ID, [number, boolean]>(); for (const c of Object.values(s.channels)) if (c.teamId && !c.archivedAt) for (const t of [c.teamId, ...(c.sharedTeamIds ?? [])]) { const v = m.get(t) ?? [0, false]; m.set(t, [v[0] + c.mentionCount, v[1] || isUnread(c)]) } return [...m].map(([k, [n, u]]) => `${k}:${n}:${u ? 1 : 0}`) })
  const by = useMemo(() => new Map(state.map((x) => { const [k, n, u] = x.split(':'); return [k, { n: +n, u: u === '1' }] })), [state])
  const others = mine.filter((t) => t.id !== team); const n = useStore((s) => Object.values(s.channels).reduce((a, c) => a + (c.teamId && !c.archivedAt && !inTeam(c, team) ? c.mentionCount : 0), 0)); const unread = others.some((t) => by.get(t.id)?.u)
  return <>
    <div className="side-top">
      <M.Root modal={false}><M.Trigger asChild><button className="side-team" aria-label={`Team: ${teams[team ?? '']?.name ?? 'none'}.${n ? ` ${n} mentions in other teams.` : unread ? ' Unread messages in other teams.' : ''} Switch team`}>
        {n > 0 && <span className="sh-edge"><Flag count={n} label={`${n} mentions in other teams`} /></span>}<span className="truncate">{teams[team ?? '']?.name ?? 'No team'}</span><ChevronDown size={16} aria-hidden />{!n && unread && <span className="side-dot" />}</button></M.Trigger>
        <M.Portal><M.Content className="menu" align="start" sideOffset={4} collisionPadding={edge()} onCloseAutoFocus={keepDialogFocus}>
          {mine.map((t) => { const x = by.get(t.id); return <M.Item key={t.id} className="menu-item" onSelect={() => { switchTeam(t.id); if (location.pathname.startsWith('/c/')) go('/catch-up') }}><span className="team-flag">{!!x?.n && <Flag count={x.n} label={`${x.n} mentions`} />}</span><span className={cx('grow truncate', x?.u && 'sh-strong')}>{t.name}</span>{t.id === team ? <Check size={16} aria-label="Current team" /> : x?.u && !x.n ? <span className="small muted">Unread</span> : null}</M.Item> })}
          {!mine.length && guest && <M.Label className="menu-label">You are not in a team yet.</M.Label>}{mine.length > 0 && !guest && <M.Separator className="menu-sep" />}
          {!guest && <M.Item className="menu-item" onSelect={() => openDialog({ kind: 'team-create' })}><Plus size={16} /><span className="grow">Join or create a team</span></M.Item>}
          {team && (teams[team]?.role === 'admin' || can('teams.manage')) && <M.Item className="menu-item" onSelect={() => openDialog({ kind: 'invite', teamId: team })}><Plus size={16} /><span className="grow">Add people to {teams[team]?.name}</span></M.Item>}
        </M.Content></M.Portal></M.Root>
      <Menu align="end" trigger={<button className="icon-btn" aria-label="New"><Plus size={18} /></button>} items={[
        { label: 'New message', icon: <MessagesSquare size={16} />, onSelect: () => openDialog({ kind: 'direct' }) }, { label: 'New channel', icon: <Hash size={16} />, hidden: guest || !team, onSelect: () => openDialog({ kind: 'channel-create' }) }, { label: 'Browse channels', icon: <Search size={16} />, hidden: guest || !team, onSelect: () => openDialog({ kind: 'channel-browse' }) },
        { label: 'New section', icon: <ListChecks size={16} />, hidden: !team, onSelect: () => newSection() }, { label: 'Start a run', icon: <KanbanSquare size={16} />, hidden: guest || !team, onSelect: () => openDialog({ kind: 'run-start' }) }]} />
    </div>
    <button className="side-search" onClick={() => openDialog({ kind: 'switcher' })}><Search size={16} aria-hidden /><span className="grow">Find anything</span><kbd>{mod}K</kbd></button>
  </>
}

function View({ to, icon, name, flag, bold, count, hint }: { to: string; icon: ReactNode; name: string; flag?: number; bold?: boolean; count?: number; hint?: string }) {
  const [loc] = useLocation(); const active = loc === to || (to !== '/catch-up' && loc.startsWith(to + '/'))
  return <a href={to} className={cx('side-row', (bold || !!flag) && 'unread')} aria-current={active ? 'page' : undefined} aria-describedby={hint} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); if (to === '/catch-up') sawCatchUp(); go(to) }}>
    {!!flag && <span className="sh-edge"><Flag count={flag} label={`${flag} waiting on you`} /></span>}<span className="side-icon">{icon}</span><span className="grow truncate">{name}</span>{!!count && <span className="side-count num">{count > 99 ? '99+' : count}</span>}</a>
}
function Views() {
  const catchUp = useStore((s) => s.catchUpCount), threads = useStore((s) => s.threadUnread), drafts = useStore((s) => Object.keys(s.drafts).length)
  const unseen = useStore((s) => !s.me?.prefs.catchUpSeen) && catchUp > 0
  return <div className="side-views">
    <div className="side-first"><View to="/catch-up" name="Catch up" icon={<Bell size={17} />} flag={catchUp} hint={unseen ? 'side-start' : undefined} />
      {unseen && <a id="side-start" className="side-start" href="/catch-up" tabIndex={-1} aria-hidden onClick={(e) => { e.preventDefault(); sawCatchUp(); go('/catch-up') }}>{startText(catchUp)} <span>Start here</span></a>}</div><View to="/threads" name="Threads" icon={<MessagesSquare size={17} />} bold={threads > 0} count={threads} />
    <View to="/saved" name="Saved" icon={<Bookmark size={17} />} /><View to="/drafts" name="Drafts" icon={<FilePenLine size={17} />} count={drafts} /><View to="/work" name="Work" icon={<KanbanSquare size={17} />} />
  </div>
}

function Channels() {
  const team = useTeamId(); const ui = useNav(useShallow((s) => ({ unreadOnly: s.unreadOnly, folded: s.folded, sort: s.sort })))
  const sel = useMemo(() => layoutSelector(team, ui), [team, ui]); const layout = useStore(sel)
  const [loc] = useLocation(); const here = loc.startsWith('/c/') ? loc.split('/')[2] : null
  const box = useRef<HTMLDivElement>(null); const drop = useDragDrop(box, team)
  const empty = layout.every((x) => !x.ids.length)
  // One stop for Tab; arrows move inside the list.
  const keys = (e: RK) => {
    const from = e.target as HTMLElement, item = from.closest('.side-item'), flag = item?.querySelector<HTMLElement>('.side-flag'), row = item?.querySelector<HTMLElement>('[data-row]')
    if (flag && !e.altKey && !e.ctrlKey && !e.metaKey && (from === flag ? e.key === 'ArrowRight' : from === row && e.key === 'ArrowLeft')) { e.preventDefault(); return (from === flag ? row! : flag).focus() }
    if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key) || e.altKey || e.ctrlKey || e.metaKey) return
    const l = [...box.current!.querySelectorAll<HTMLElement>('[data-stop]')]; const i = l.indexOf(from === flag ? row! : from.closest<HTMLElement>('[data-stop]')!); if (i < 0) return
    e.preventDefault(); (e.key === 'Home' ? l[0] : e.key === 'End' ? l.at(-1)! : l[Math.max(0, Math.min(l.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)))]).focus()
  }
  const stop = useNav((s) => s.stop); const stops = useMemo(() => new Set(layout.flatMap((x) => ['s:' + x.key, ...x.ids])), [layout]); const tab = stops.has(stop) ? stop : here && stops.has(here) ? here : 's:' + layout[0].key
  useEffect(() => { if (here) box.current?.querySelector(`[data-row="${here}"]`)?.scrollIntoView({ block: 'nearest' }) }, [here])
  return <div ref={box} className="side-list scroll" onKeyDown={keys} onPointerDown={drop.down}
    onContextMenu={(e) => { const r = (e.target as HTMLElement).closest('.side-item')?.querySelector<HTMLElement>('[data-row]'); if (!r) return; e.preventDefault(); const b = r.getBoundingClientRect(); openRowMenu(r.dataset.row!, e.clientX || b.left + 40, e.clientY || b.bottom) }}>
    <div className="side-filter"><button className="side-toggle" aria-pressed={ui.unreadOnly} onClick={() => useNav.setState({ unreadOnly: !ui.unreadOnly })}>{ui.unreadOnly ? 'Showing unread only' : 'Unread only'}</button></div>
    {layout.map((x) => <Section key={x.key} s={x} here={here} tab={tab} team={team} quiet={ui.unreadOnly && !x.ids.length} />)}
    {ui.unreadOnly && empty && <p className="side-none">No unread channels.</p>}
    {team && <div className="side-scene"><Landscape place={team} /></div>}
    <DropLine />
  </div>
}

const Section = memo(function Section({ s, here, tab, team, quiet }: { s: LayoutSection; here: ID | null; tab: string; team: ID | null; quiet: boolean }) {
  const guest = useStore((s) => !!s.me?.isGuest); const mute = useStore(useShallow((c) => sectionMute(c.channels, s.all, s.key === 'direct'))); if (quiet) return null
  const fold = () => { if (!s.custom) foldDefault(s.key, !s.folded); else if (team) void saveSections(team, (get().sections[team] ?? []).map((x) => (x.id === s.key ? { ...x, collapsed: !s.folded } : x))) }
  const sort = (v: LayoutSection['sort']) => { if (!s.custom) sortDefault(s.key, v); else if (team) void saveSections(team, (get().sections[team] ?? []).map((x) => (x.id === s.key ? { ...x, sort: v } : x))) }
  return <section className="side-sec" data-sec={s.key} aria-label={s.name}>
    <div className="side-head"><button className="side-fold" data-stop tabIndex={tab === 's:' + s.key ? 0 : -1} aria-expanded={!s.folded} onFocus={() => useNav.setState({ stop: 's:' + s.key })} onClick={fold}><ChevronRight size={14} aria-hidden /><span className="truncate">{s.name}</span></button>
      {!s.custom && (s.key === 'direct' || (team && !guest)) && <button className="icon-btn sm side-more" aria-label={s.key === 'direct' ? 'New message' : 'Find or add a channel'} onClick={() => openDialog({ kind: s.key === 'direct' ? 'direct' : 'channel-browse' })}><Plus size={15} /></button>}
      <Menu align="end" trigger={<button className="icon-btn sm side-more" aria-label={`Options for ${s.name}`}><Ellipsis size={15} /></button>} items={[
        { heading: 'Order' }, { label: 'As I arrange them', hidden: !s.custom, checked: s.sort === 'manual', onSelect: () => sort('manual') }, { label: 'By name', checked: s.sort === 'alpha', onSelect: () => sort('alpha') }, { label: 'Most recent first', checked: s.sort === 'recent', onSelect: () => sort('recent') }, 'sep',
        { label: 'Mark all read', onSelect: () => void markSection(s) },
        { label: mute?.label ?? '', hidden: !mute, onSelect: () => mute && void (mute.muted ? applyMutes(s.all, []) : applyMutes([], s.all)) }, { label: 'Choose channels to mute', hidden: !team || s.key === 'direct', onSelect: openMute },
        { label: 'Rename section', hidden: !s.custom, onSelect: () => renameSection(s.key) }, { label: 'Move section up', hidden: !s.custom, onSelect: () => team && void saveSections(team, moveSection(get().sections[team] ?? [], s.key, -1)) }, { label: 'Move section down', hidden: !s.custom, onSelect: () => team && void saveSections(team, moveSection(get().sections[team] ?? [], s.key, 1)) },
        { label: 'New section', hidden: !team, onSelect: () => newSection() }, { label: 'Delete section', danger: true, hidden: !s.custom, onSelect: () => void deleteSection(s) }]} /></div>
    {s.ids.map((id) => <Row key={id} id={id} here={here === id} stop={tab === id} />)}
    {!s.total && !s.folded && <p className="side-none">{s.custom ? 'Drag channels here, or use Move to section.' : s.key === 'direct' ? 'No conversations yet.' : team ? 'You are in no channels yet.' : 'Channels appear here once you are in a team.'}</p>}
  </section>
})

const Row = memo(function Row({ id, here, stop }: { id: ID; here: boolean; stop: boolean }) {
  const c = useStore((s) => s.channels[id]); const draft = useStore((s) => !!s.drafts[id]) && !here
  const other = c && (c.memberIds.length > 1 ? c.memberIds.filter((i) => i !== get().me?.id) : c.memberIds); const user = useStore((s) => (c?.kind === 'dm' && other ? s.users[other[0]] : undefined)); const title = useStore((s) => (c ? channelTitle(c, s) : ''))
  if (!c) return null
  const unread = isUnread(c)
  const label = [title, c.kind === 'private' ? 'private channel' : c.kind === 'public' ? 'channel' : user ? user.presence : 'group message', c.mentionCount ? `${c.mentionCount} ${c.mentionCount === 1 ? "mention" : "mentions"}` : unread ? 'unread' : '', c.muted ? 'muted' : '', c.liveCallId ? 'call in progress' : '', draft ? 'draft' : ''].filter(Boolean).join(', ')
  const waits = c.mentionCount
  return <div className="side-item"><a id={'row-' + id} href={'/c/' + id} data-row={id} data-stop draggable={false} tabIndex={stop ? 0 : -1} aria-label={label} aria-current={here ? 'page' : undefined} className={cx('side-row', unread && 'unread', c.muted && 'muted-row')} onFocus={() => useNav.setState({ stop: id })}
    onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey) return; e.preventDefault(); if (!useDrag.moved) goChannel(id) }}>
    <span className="side-icon" aria-hidden>{c.kind === 'dm' ? <Avatar user={user} size={20} presence={user?.kind === 'bot' ? undefined : user?.presence} /> : c.kind === 'group' ? <span className="side-group num">{other!.length}</span> : c.kind === 'private' ? <Lock size={15} /> : <Hash size={16} />}</span>
    <span className="grow truncate">{title}</span>
    {draft && <PencilLine size={14} className="side-mark" aria-hidden />}{c.liveCallId && <Phone size={14} className="side-mark live" aria-hidden />}
  </a>{waits > 0 && <Tip text={flagText(waits)} side="right"><button type="button" className="side-flag" tabIndex={stop ? 0 : -1} aria-label={flagText(waits)} aria-describedby={'row-' + id} onClick={() => showInCatchUp(id)}><span aria-hidden><Flag count={waits} label="" /></span></button></Tip>}<button className="icon-btn sm side-kebab" tabIndex={-1} aria-label={`Options for ${title}`} onClick={(e) => { const b = e.currentTarget.getBoundingClientRect(); openRowMenu(id, b.left, b.bottom + 2) }}><Ellipsis size={15} /></button></div>
})

function Foot() {
  const stored = useMe(), live = useLink((s) => s.state === 'live'); const me = live && stored.presence === 'offline' ? { ...stored, presence: 'online' as const } : stored // I am plainly here
  const status = me.statusText || (me.prefs.focusProfile && me.prefs.focusProfile !== 'available' ? profileName(me.prefs.focusProfile) : '')
  const admin = me.permissions.some((p) => p === '*' || /\.(read|manage)$/.test(p))
  const p = (label: string, value: '' | 'away' | 'dnd', now: string) => ({ label, checked: me.presence === now, onSelect: () => void setPresence(value) })
  return <div className="side-foot"><Menu side="top" trigger={<button className="side-me" aria-label={`${displayName(me)}${status ? ' ' + status : ''}, ${me.presence}. Your account`}><Avatar user={me} size={30} presence={me.presence} /><span className="grow"><span className="truncate sh-block">{displayName(me)}</span>{' '}{status && <span className="truncate sh-block small muted">{status}</span>}</span></button>} items={[
    { label: me.statusText ? 'Change status' : 'Set a status', icon: <Smile size={16} />, onSelect: () => openDialog({ kind: 'status' }) }, 'sep', p('Online', '', 'online'), p('Away', 'away', 'away'), p('Do not disturb', 'dnd', 'dnd'), 'sep',
    ...modeItems(me.prefs), 'sep',
    { label: 'Settings', icon: <Settings size={16} />, onSelect: () => go('/settings') }, { label: 'Administration', icon: <Shield size={16} />, hidden: !admin, onSelect: () => go('/admin') }, { label: 'Show me around', icon: <CircleQuestionMark size={16} />, shortcut: 'F1', onSelect: () => setTimeout(showAround) }, { label: 'Walkthroughs', icon: <FlaskConical size={16} />, onSelect: () => setTimeout(showWalks) }, { label: 'Keyboard shortcuts', icon: <Keyboard size={16} />, shortcut: mod + '/', onSelect: () => openDialog({ kind: 'shortcuts' }) }, 'sep', { label: 'Sign out', icon: <LogOut size={16} />, onSelect: () => void signOut() }]} />
    <Tip text="Show me around" shortcut="F1"><button className="icon-btn" aria-label="Show me around" onClick={showAround}><CircleQuestionMark size={17} /></button></Tip>
    <Tip text="Settings"><button className="icon-btn" aria-label="Settings" onClick={() => go('/settings')}><Settings size={17} /></button></Tip></div>
}

// ───── sections: create, rename, delete, mark read
const useNaming = create<{ q: { id?: string; name: string; channel?: ID } | null }>(() => ({ q: null }))
export const newSection = (channel?: ID) => useNaming.setState({ q: { name: '', channel } })
const renameSection = (id: string) => { const t = currentTeam(); const s = t && get().sections[t]?.find((x) => x.id === id); if (s) useNaming.setState({ q: { id, name: s.name } }) }
export function SectionName() {
  const q = useNaming((s) => s.q); const [name, setName] = useState(''); useEffect(() => setName(q?.name ?? ''), [q]); const end = () => useNaming.setState({ q: null })
  const save = () => { const t = currentTeam(), v = name.trim(); if (!t || !v || !q) return; const l = get().sections[t] ?? []
    if (q.id) void saveSections(t, l.map((x) => (x.id === q.id ? { ...x, name: v } : x))); else { const id = crypto.randomUUID(); let next = [...l, { id, name: v, position: l.length, collapsed: false, sort: 'manual' as const, channelIds: [] }]; if (q.channel) next = moveChannel(next, q.channel, id) as typeof next; void saveSections(t, next) } end() }
  return <Dialog open={!!q} onClose={end} title={q?.id ? 'Rename section' : 'New section'} width={420} onSubmit={save} footer={<><Button onClick={end}>Cancel</Button><Button type="submit" kind="primary" disabled={!name.trim()}>{q?.id ? 'Rename' : 'Create section'}</Button></>}><Field label="Section name">{(a) => <Input {...a} autoFocus maxLength={60} value={name} onChange={(e) => setName(e.target.value)} />}</Field></Dialog>
}
async function deleteSection(s: LayoutSection) { const t = currentTeam(); if (!t) return; if (s.total && !(await ask({ title: `Delete the section “${s.name}”?`, body: 'Its channels go back to Channels and Direct messages. You stay in all of them.', action: 'Delete section', danger: true }))) return; await saveSections(t, (get().sections[t] ?? []).filter((x) => x.id !== s.key)) }
async function markSection(s: LayoutSection) { const ids = s.ids.filter((i) => { const c = get().channels[i]; return c && (c.unread || c.mentionCount) }); if (!ids.length) return void toast('Everything in this section is read.'); await Promise.all(ids.map((i) => markChannelRead(i))) }

// ───── dragging channels
function DropLine() { const l = useDrag((s) => s.line); return l ? <div className={cx('side-drop', l.whole > 0 && 'whole')} style={{ top: l.top, height: l.whole || undefined }} aria-hidden /> : null }
function useDragDrop(box: RefObject<HTMLDivElement | null>, team: ID | null) {
  const end = useRef<(() => void) | null>(null); useEffect(() => () => end.current?.(), [])
  const down = (e: RP) => {
    useDrag.moved = false; const a = (e.target as HTMLElement).closest<HTMLElement>('a[data-row]'); if (!a || e.button !== 0 || e.pointerType === 'touch' || !team || !box.current) return
    const id = a.dataset.row!, y0 = e.clientY, x0 = e.clientX, root = box.current; let ghost: HTMLElement | null = null, target: { sec: ID | null; before: ID | null } | null = null, scroll = 0, raf = 0
    const tick = () => { if (scroll) root.scrollTop += scroll; raf = requestAnimationFrame(tick) }
    const move = (m: PointerEvent) => {
      if (!ghost) { if (Math.hypot(m.clientX - x0, m.clientY - y0) < 6) return; useDrag.moved = true; ghost = document.createElement('div'); ghost.className = 'side-ghost'; ghost.textContent = channelTitle(get().channels[id]); document.body.append(ghost); document.body.classList.add('dragging'); useDrag.setState({ id }); raf = requestAnimationFrame(tick) }
      m.preventDefault(); ghost.style.transform = `translate(${m.clientX + 12}px, ${m.clientY + 8}px)`
      const r = root.getBoundingClientRect(); scroll = m.clientY < r.top + 36 ? -8 : m.clientY > r.bottom - 36 ? 8 : 0
      const hit = document.elementFromPoint(m.clientX, m.clientY); const sec = hit?.closest<HTMLElement>('[data-sec]'); if (!sec || !root.contains(sec)) { target = null; return useDrag.setState({ line: null }) }
      const custom = (get().sections[team] ?? []).find((x) => x.id === sec.dataset.sec), sb = sec.getBoundingClientRect(), off = root.scrollTop - r.top
      if (!custom || custom.sort !== 'manual') { target = { sec: custom?.id ?? null, before: null }; return useDrag.setState({ line: { top: sb.top + off, whole: sb.height } }) }
      const rows = [...sec.querySelectorAll<HTMLElement>('[data-row]')]; const next = rows.find((x) => { const b = x.getBoundingClientRect(); return m.clientY < b.top + b.height / 2 })
      target = { sec: custom.id, before: next?.dataset.row ?? null }; const y = next ? next.getBoundingClientRect().top : sb.bottom; useDrag.setState({ line: { top: y + off - 1, whole: 0 } })
    }
    const stop = (apply: boolean) => { removeEventListener('pointermove', move); removeEventListener('pointerup', up); removeEventListener('pointercancel', cancel); removeEventListener('keydown', esc, true); cancelAnimationFrame(raf); ghost?.remove(); document.body.classList.remove('dragging'); end.current = null; useDrag.setState({ id: null, line: null }); if (apply && target) void saveSections(team, moveChannel(get().sections[team] ?? [], id, target.sec, target.before)) }
    const up = () => stop(true), cancel = () => stop(false), esc = (k: KeyboardEvent) => { if (k.key === 'Escape' && ghost) { k.preventDefault(); k.stopPropagation(); cancel() } }
    addEventListener('pointermove', move); addEventListener('pointerup', up); addEventListener('pointercancel', cancel); addEventListener('keydown', esc, true); end.current = cancel
  }
  return { down }
}
