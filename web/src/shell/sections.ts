// What the sidebar shows, worked out from state. Pure, so it can be tested and cached.
import type { ID, MyChannel, SidebarSection } from '@/api/types'
import { parked } from './shortcuts'
import { channelTitle, inTeam, type State } from '@/state/store'

// One comparer for all of it: localeCompare with options builds a new one for every pair, and this runs on every message.
const byName = new Intl.Collator(undefined, { numeric: true }).compare
export type Sort = SidebarSection['sort']
export interface LayoutSection { key: string; name: string; custom: boolean; sort: Sort; folded: boolean; ids: ID[]; total: number; all: ID[] /* every channel in it, shown or not */ }
export interface LayoutUI { unreadOnly: boolean; folded: Record<string, boolean>; sort: Record<string, Sort> }
type Src = Pick<State, 'channels' | 'sections' | 'users' | 'me' | 'viewing'>

export const isDirect = (c: Pick<MyChannel, 'kind'>) => c.kind === 'dm' || c.kind === 'group'
/** Bold in the list. A muted channel is only shown as unread when someone mentions me there. */
export const isUnread = (c: MyChannel) => c.mentionCount > 0 || (c.unread > 0 && !c.muted)
const shown = (c: MyChannel, viewing: ID | null) => (!c.archivedAt || c.id === viewing) && (!c.hidden || isUnread(c) || c.id === viewing)
const recent = (c: MyChannel) => c.lastMessageAt ?? c.createdAt

export function buildLayout(s: Src, team: ID | null, ui: LayoutUI): LayoutSection[] {
  const tucked = new Set(parked(s.me?.prefs ?? {}).map((p) => p.channelId))
  const mine = Object.values(s.channels).filter((c) => (isDirect(c) || inTeam(c, team)) && shown(c, s.viewing))
  const byId = new Map(mine.map((c) => [c.id, c])); const taken = new Set<ID>()
  const title = new Map<ID, string>(); const name = (c: MyChannel) => { let t = title.get(c.id); if (t === undefined) title.set(c.id, (t = channelTitle(c, s as State).toLowerCase())); return t }
  const order = (l: MyChannel[], sort: Sort) => sort === 'alpha' ? l.sort((a, b) => byName(name(a), name(b))) : sort === 'recent' ? l.sort((a, b) => (recent(b) < recent(a) ? -1 : recent(b) > recent(a) ? 1 : 0)) : l
  const make = (key: string, label: string, custom: boolean, l: MyChannel[], sort: Sort, folded: boolean): LayoutSection => {
    const keep = l.filter((c) => c.id === s.viewing || (!tucked.has(c.id) && ((!ui.unreadOnly && !folded) || isUnread(c))))
    return { key, name: label, custom, sort, folded, ids: order([...keep], sort).map((c) => c.id), total: l.length, all: l.map((c) => c.id) }
  }
  const out: LayoutSection[] = []
  for (const x of [...(s.sections[team ?? ''] ?? [])].sort((a, b) => a.position - b.position)) {
    const l = x.channelIds.map((i) => byId.get(i)).filter((c): c is MyChannel => !!c && !taken.has(c.id)); l.forEach((c) => taken.add(c.id)); out.push(make(x.id, x.name, true, l, x.sort, x.collapsed))
  }
  const rest = mine.filter((c) => !taken.has(c.id))
  out.push(make('channels', 'Channels', false, rest.filter((c) => !isDirect(c)), ui.sort.channels ?? 'alpha', !!ui.folded.channels))
  out.push(make('direct', 'Direct messages', false, rest.filter(isDirect), ui.sort.direct ?? 'recent', !!ui.folded.direct))
  return out
}
const same = (a: LayoutSection[], b: LayoutSection[]) => a.length === b.length && a.every((x, i) => { const y = b[i]; return x.key === y.key && x.name === y.name && x.sort === y.sort && x.folded === y.folded && x.total === y.total && x.all.length === y.all.length && x.all.every((id, k) => id === y.all[k]) && x.ids.length === y.ids.length && x.ids.every((id, k) => id === y.ids[k]) })
/** The same array comes back while nothing visible about the order changed, so the list does not re-render on every message. */
export function layoutSelector(team: ID | null, ui: LayoutUI) {
  let last: LayoutSection[] | null = null, src: Src | null = null
  return (s: Src) => {
    if (last && src && src.channels === s.channels && src.sections === s.sections && src.users === s.users && src.viewing === s.viewing && src.me?.id === s.me?.id && src.me?.prefs?.parked === s.me?.prefs?.parked) return last
    src = { channels: s.channels, sections: s.sections, users: s.users, me: s.me, viewing: s.viewing }
    const next = buildLayout(s, team, ui); return last && same(last, next) ? last : (last = next)
  }
}

/** Put a channel in a section (null: back to the default list), before another channel or at the end. */
export function moveChannel(list: SidebarSection[], ch: ID, to: ID | null, before: ID | null = null): SidebarSection[] {
  if (before === ch) return list
  return list.map((x) => {
    const ids = x.channelIds.filter((i) => i !== ch)
    if (x.id === to) { const at = before ? ids.indexOf(before) : -1; ids.splice(at < 0 ? ids.length : at, 0, ch) }
    return ids.length === x.channelIds.length && ids.every((i, k) => i === x.channelIds[k]) ? x : { ...x, channelIds: ids }
  })
}
/** Move one place up or down among the channels on screen, so ids that are hidden or gone do not swallow a step. */
export function nudge(list: SidebarSection[], ch: ID, dir: -1 | 1, visible: ID[]): SidebarSection[] {
  const sec = list.find((x) => x.channelIds.includes(ch)); if (!sec) return list
  const i = visible.indexOf(ch), other = visible[i + dir]; if (i < 0 || !other) return list
  return moveChannel(list, ch, sec.id, dir < 0 ? other : (visible[i + 2] ?? null))
}
export function moveSection(list: SidebarSection[], id: ID, dir: -1 | 1): SidebarSection[] {
  const l = [...list].sort((a, b) => a.position - b.position); const i = l.findIndex((x) => x.id === id), j = i + dir
  if (i < 0 || j < 0 || j >= l.length) return list
  ;[l[i], l[j]] = [l[j], l[i]]; return l.map((x, position) => ({ ...x, position }))
}
