// Made-up entries on a screen that is empty, while "Show me around" explains it. They come from the practice team, only
// exist in this tab, and are taken out again as soon as the screen changes or the guide closes.
import { api, type List } from '@/api/client'
import type { CatchUp, ID, Message, MyWork, RunningList, UpgradeBoard } from '@/api/types'
import { MADE_UP, isMadeUp, setExamples } from '@/practice/on'
import { currentTeam } from '@/shell/nav'
import { openPanel, usePanel } from '@/state/panel'
import { get, refreshCatchUp, useStore } from '@/state/store'

const none = async (path: string) => !(await api.get<List<unknown>>(path)).items.length
const ofTeam = async (what: string) => { const t = currentTeam(); return !!t && (await none(`/teams/${t}/${what}`)) }
const TEAMS = /^\/teams\/[^/]+/.source
/** For each screen that can be empty: is it, and which lists the examples answer for. The rest is asked by id. */
const EMPTY: Record<string, { is: (path: string) => Promise<boolean>; lists?: RegExp }> = {
  'catch-up': { is: async () => { const c: CatchUp = get().catchUp ?? (await refreshCatchUp()); return !c.items.length }, lists: /^\/catch-up$/ },
  channel: { is: async (p) => { const id = p.split('/')[2]; return !!get().channels[id] && !(await api.get<{ messages: Message[] }>(`/channels/${id}/messages`, { limit: 20 })).messages.some((m) => m.kind !== 'system') } },
  threads: { is: async () => !(await api.get<List<unknown>>('/threads', { filter: 'unread' })).items.length, lists: /^\/threads$/ },
  saved: { is: () => none('/saved'), lists: /^\/saved$/ },
  drafts: { is: async () => !Object.keys(get().drafts).length && (await none('/scheduled')), lists: /^\/scheduled$/ },
  work: { is: async () => { const w = await api.get<MyWork>('/me/work'); return !w.tasks.length && !w.cards.length && !get().me?.jiraLinked && !get().catchUp?.items.some((i) => i.type === 'upgrade') }, lists: /^\/me\/work$/ },
  boards: { is: () => ofTeam('boards'), lists: new RegExp(TEAMS + '/boards$') },
  upgrades: { is: async () => { const t = currentTeam(); return !!t && !(await api.get<UpgradeBoard>(`/teams/${t}/upgrades`)).upgrades.length }, lists: new RegExp(TEAMS + '/upgrades$') },
  running: { is: async () => { const t = currentTeam(); return !!t && !(await api.get<RunningList>(`/teams/${t}/running`)).items.length }, lists: new RegExp(TEAMS + '/(running|upgrades)$') },
  playbooks: { is: () => ofTeam('playbooks'), lists: new RegExp(TEAMS + '/playbooks$') },
  runs: { is: async () => { const t = currentTeam(); return !!t && !(await api.get<List<unknown>>(`/teams/${t}/runs`, { status: 'active' })).items.length }, lists: new RegExp(TEAMS + '/runs$') },
  pages: { is: (p) => none(`/channels/${p.split('/')[2]}/pages`) },
}
export const isEmpty = (place: string, path: string) => EMPTY[place]?.is(path).catch(() => false) ?? Promise.resolve(false)

let undo: (() => void) | null = null
/** From here on the made-up team answers for this screen, and for everything asked about its people and messages. */
export async function fill(place: string) {
  clear(); const { create } = await import('@/practice/server'); const s = get(); const team = create({ me: s.me!, settings: s.settings, live: false }), lists = EMPTY[place]?.lists
  // Known to the screens by name, but not in anybody's sidebar and with nothing waiting in them.
  useStore.setState((x) => ({ channels: { ...x.channels, ...Object.fromEntries(team.channels().map((c) => [c.id, { ...c, hidden: true, unread: 0, mentionCount: 0 }])) }, users: { ...Object.fromEntries(team.users().map((u) => [u.id, u])), ...x.users } }))
  setExamples((method, path, q, body) => (path.includes(MADE_UP) || (q && JSON.stringify(q).includes(MADE_UP)) || (body && !(body instanceof FormData) && JSON.stringify(body).includes(MADE_UP)) || (method === 'GET' && lists?.test(path)) ? team.handle(method, path, q, body) : undefined))
  // The yellow count means somebody needs this person, and nobody does.
  const off = useStore.subscribe((x) => { if (x.catchUp?.items.some(madeUp) && x.catchUpCount) useStore.setState({ catchUpCount: 0 }) })
  undo = () => { off(); setExamples(null) }
}
const madeUp = (i: CatchUp['items'][number]) => isMadeUp('message' in i ? i.message.id : 'runId' in i && i.runId ? i.runId : 'upgradeId' in i ? i.upgradeId : null)
/** Takes every trace of them out of the app again, and once more for an answer that was still on its way. */
export function clear() { if (!undo) return; undo(); undo = null; sweep(); setTimeout(() => { if (!undo) sweep() }, 1500) }
function sweep() {
  const real = <T,>(m: Record<ID, T>) => (Object.keys(m).some(isMadeUp) ? Object.fromEntries(Object.entries(m).filter(([k]) => !isMadeUp(k))) : m)
  const p = usePanel.getState().panel; if (p && JSON.stringify(p).includes(MADE_UP)) openPanel(null)
  const had = !!get().catchUp?.items.some(madeUp)
  useStore.setState((s) => ({ channels: real(s.channels), users: real(s.users), messages: real(s.messages), timelines: real(s.timelines), threads: real(s.threads), threadInfo: real(s.threadInfo), newReplies: real(s.newReplies), answers: real(s.answers), receipts: real(s.receipts), edits: real(s.edits), newFrom: real(s.newFrom), viewing: isMadeUp(s.viewing) ? null : s.viewing, ...(had ? { catchUp: null } : {}) }))
  if (had) void refreshCatchUp().catch(() => {})
}
