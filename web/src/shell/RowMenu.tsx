import { edge } from '@/ui'
// One menu for every channel row, opened at the pointer or by the menu key, so 300 rows do not carry 300 menus.
import * as M from '@radix-ui/react-dropdown-menu'
import { ChevronRight } from 'lucide-react'
import type { ReactNode } from 'react'
import { create } from 'zustand'
import type { ID, MyChannel } from '@/api/types'
import { get, useStore } from '@/state/store'
import { openPanel } from '@/state/panel'
import { copyLink, leaveChannel, markChannelRead, setMine } from './actions'
import { currentTeam, go, saveSections, showInCatchUp, useNav } from './nav'
import { buildLayout, isDirect, moveChannel, nudge } from './sections'
import { newSection } from './Sidebar'

const useRow = create<{ at: { id: ID; x: number; y: number } | null; leaving?: boolean /* focus goes to what was chosen, not back to the row */ }>(() => ({ at: null }))
export const openRowMenu = (id: ID, x: number, y: number) => useRow.setState({ at: { id, x, y } })
const LEVELS: { id: MyChannel['notify']; name: string }[] = [{ id: 'default', name: 'Use my default' }, { id: 'all', name: 'Every message' }, { id: 'mentions', name: 'Mentions only' }, { id: 'none', name: 'Nothing' }]

export function RowMenu() {
  const at = useRow((s) => s.at); const c = useStore((s) => (at ? s.channels[at.id] : undefined)); const team = currentTeam(); const sections = useStore((s) => (team ? s.sections[team] : undefined)) ?? []
  if (!at || !c) return null
  const close = () => useRow.setState({ at: null }); const inSec = sections.find((x) => x.channelIds.includes(c.id)); const direct = isDirect(c)
  const move = (dir: -1 | 1) => { if (!team || !inSec) return; const vis = buildLayout(get(), team, useNav.getState()).find((x) => x.key === inSec.id)?.ids ?? []; void saveSections(team, nudge(sections, c.id, dir, vis)) }
  const item = (label: string, run: () => void, o: { danger?: boolean; checked?: boolean } = {}) => <M.Item className={'menu-item' + (o.danger ? ' danger' : '')} onSelect={run}><span className="grow">{label}</span>{o.checked && <span aria-label="selected">✓</span>}</M.Item>
  const sub = (label: string, children: ReactNode) => <M.Sub><M.SubTrigger className="menu-item"><span className="grow">{label}</span><ChevronRight size={15} /></M.SubTrigger><M.Portal><M.SubContent className="menu" collisionPadding={edge()}>{children}</M.SubContent></M.Portal></M.Sub>
  return <M.Root open modal={false} onOpenChange={(o) => !o && close()}><M.Trigger asChild><span key={at.id + at.x + at.y} className="menu-point" style={{ left: at.x, top: at.y }} aria-hidden /></M.Trigger><M.Portal>
    <M.Content className="menu" align="start" sideOffset={2} collisionPadding={edge()} aria-label="Channel options" onCloseAutoFocus={(e) => { e.preventDefault(); if (useRow.getState().leaving) return useRow.setState({ leaving: false }); setTimeout(() => { if (!document.querySelector('[role="dialog"]')) document.querySelector<HTMLElement>(`a[data-row="${at.id}"]`)?.focus({ preventScroll: true }) }) }}>
      {c.mentionCount > 0 && item('Show what waits in Catch up', () => { useRow.setState({ leaving: true }); showInCatchUp(c.id) })}
      {(c.unread > 0 || c.mentionCount > 0) && item('Mark as read', () => void markChannelRead(c.id))}
      {item(c.muted ? 'Unmute' : 'Mute', () => void setMine(c.id, { muted: !c.muted }))}
      {sub('Notify me about', LEVELS.map((l) => <M.Item key={l.id} className="menu-item" onSelect={() => void setMine(c.id, { notify: l.id })}><span className="grow">{l.name}</span>{c.notify === l.id && <span aria-label="selected">✓</span>}</M.Item>))}
      {team && sub('Move to section', <>{sections.map((x) => <M.Item key={x.id} className="menu-item" disabled={x.id === inSec?.id} onSelect={() => void saveSections(team, moveChannel(sections, c.id, x.id))}><span className="grow">{x.name}</span>{x.id === inSec?.id && <span aria-label="selected">✓</span>}</M.Item>)}
        {inSec && item(direct ? 'Direct messages' : 'Channels', () => void saveSections(team, moveChannel(sections, c.id, null)))}{(sections.length > 0 || inSec) && <M.Separator className="menu-sep" />}{item('New section', () => newSection(c.id))}</>)}
      {inSec?.sort === 'manual' && <>{item('Move up', () => move(-1))}{item('Move down', () => move(1))}</>}
      <M.Separator className="menu-sep" />
      {item('Copy link', () => void copyLink('/c/' + c.id))}
      {item('Channel details', () => { go('/c/' + c.id); openPanel({ kind: 'channel', channelId: c.id }) })}
      {direct ? item('Hide conversation', () => { void setMine(c.id, { hidden: true }); if (location.pathname === '/c/' + c.id) go('/catch-up') }) : item('Leave channel', () => void leaveChannel(c.id).then((ok) => { if (ok && location.pathname.startsWith('/c/' + c.id)) go('/catch-up') }), { danger: true })}
    </M.Content></M.Portal></M.Root>
}
