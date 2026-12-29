// Where the person is: current team, sidebar options, moving between channels.
import { create } from 'zustand'
import { navigate } from 'wouter/use-browser-location'
import { api } from '@/api/client'
import type { ID, SidebarSection } from '@/api/types'
import { get, savePrefs, set, useStore } from '@/state/store'
import { inPractice } from '@/practice/on'
import { fail, isPhone } from './hooks'
import { buildLayout, isUnread, type LayoutUI, type Sort } from './sections'

interface Nav extends LayoutUI { team: ID | null; drawer: boolean; stop: string; recent: ID[]; asked: number /* times a count was pressed to see it in Catch up */ }
const KEY = 'muster.sidebar'
const saved = (): Partial<Nav> => { try { return JSON.parse(localStorage.getItem(KEY) ?? '{}') } catch { return {} } }
export const useNav = create<Nav>(() => ({ unreadOnly: false, folded: {}, sort: {}, recent: [], ...(inPractice ? {} : saved()), team: null, drawer: false, stop: '', asked: 0 }))
useNav.subscribe((s) => { if (!inPractice) try { localStorage.setItem(KEY, JSON.stringify({ unreadOnly: s.unreadOnly, folded: s.folded, sort: s.sort, recent: s.recent })) } catch { /* private window */ } })

const pick = (chosen: ID | null) => { const { teams, me } = get(); const mine = (i?: ID | null) => !!i && !!teams[i]?.role && !teams[i].archivedAt; return mine(chosen) ? chosen : mine(me?.prefs.lastTeamId) ? me!.prefs.lastTeamId! : (Object.values(teams).filter((t) => t.role && !t.archivedAt).sort((a, b) => a.name.localeCompare(b.name))[0]?.id ?? null) }
export const currentTeam = () => pick(useNav.getState().team)
export function useTeamId() { const t = useNav((s) => s.team); useStore((s) => s.teams); useStore((s) => s.me?.prefs.lastTeamId); return pick(t) }
export function switchTeam(id: ID) { if (currentTeam() === id && useNav.getState().team) return; useNav.setState({ team: id }); if (get().me?.prefs.lastTeamId !== id) savePrefs({ lastTeamId: id }).catch(() => {}) }

export const foldDefault = (k: string, v: boolean) => useNav.setState((s) => ({ folded: { ...s.folded, [k]: v } }))
export const sortDefault = (k: string, v: Sort) => useNav.setState((s) => ({ sort: { ...s.sort, [k]: v } }))
export const visited = (id: ID) => useNav.setState((s) => ({ recent: [id, ...s.recent.filter((x) => x !== id)].slice(0, 30) }))

export async function saveSections(team: ID, next: SidebarSection[]) {
  const old = get().sections[team] ?? []; if (next === old) return
  const list = next.map((x, position) => (x.position === position ? x : { ...x, position }))
  set((s) => ({ sections: { ...s.sections, [team]: list } }))
  try { await api.put(`/teams/${team}/sections`, { sections: list }) } catch (e) { set((s) => ({ sections: { ...s.sections, [team]: old } })); fail(e) }
}

/** Go somewhere. From the phone drawer the entry is replaced, so Back does not reopen the drawer. */
export function go(path: string) { const { drawer } = useNav.getState(); if (drawer) useNav.setState({ drawer: false }); navigate(path, { replace: drawer }) }
export const goChannel = (id: ID) => go('/c/' + id)
/** Once a person has opened Catch up, the sidebar stops pointing at it, on every device. */
export function sawCatchUp() { if (get().me && !get().me!.prefs.catchUpSeen) savePrefs({ catchUpSeen: true }).catch(() => {}) }
/** Catch up with the first thing waiting in this channel chosen. Pressing it again adds no history. */
export function showInCatchUp(channel: ID) {
  sawCatchUp(); useNav.setState((s) => ({ asked: s.asked + 1 })); const to = '/catch-up?channel=' + channel
  if (location.pathname + location.search !== to) return go(to)
  useNav.setState({ drawer: false }); navigate(to, { replace: true })
}
export function openDrawer() { if (useNav.getState().drawer) return; history.pushState({ drawer: true }, ''); useNav.setState({ drawer: true }) }
export function closeDrawer() { if (!useNav.getState().drawer) return; useNav.setState({ drawer: false }); if (history.state?.drawer) history.back() }

/** Next or previous channel in the order the sidebar shows them; unread ones only when asked. */
export function step(dir: -1 | 1, unread: boolean) {
  const s = get(), n = useNav.getState(); const ids = buildLayout(s, currentTeam(), unread ? { ...n, unreadOnly: true } : n).flatMap((x) => x.ids); if (!ids.length) return
  const here = location.pathname.startsWith('/c/') ? location.pathname.split('/')[2] : null; let i = here ? ids.indexOf(here) : -1
  if (i < 0) i = dir > 0 ? -1 : ids.length
  for (let k = 0; k < ids.length; k++) { i = (i + dir + ids.length) % ids.length; if (ids[i] !== here && (!unread || isUnread(s.channels[ids[i]]))) return goChannel(ids[i]) }
}
export const mac = /Mac|iPhone|iPad/.test(navigator.platform)
export const mod = mac ? '⌘' : 'Ctrl+'
export { isPhone }
