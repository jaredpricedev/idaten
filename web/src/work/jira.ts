// What the interface knows about Jira: the connection, the issues on screen, and the changes a person makes to them.
// Cards anywhere read from one cache, so a change in one place shows in all of them.
import { useEffect } from 'react'
import { create } from 'zustand'
import { api, Failure, type List } from '@/api/client'
import type { JiraIssue, JiraIssueDetail, JiraStatus } from '@/api/types'
import { on } from '@/state/socket'
import { useStore } from '@/state/store'
import { failed } from './common'

interface JiraState {
  status: JiraStatus | null
  issues: Record<string, JiraIssue>
  /** Keys the server did not return: unknown, or not visible to me. */
  missing: Record<string, true>
  cardsError: Failure | null
}
export const useJira = create<JiraState>(() => ({ status: null, issues: {}, missing: {}, cardsError: null }))
const get = useJira.getState, set = useJira.setState

let statusReq: Promise<void> | null = null
export function loadStatus(again = false) {
  if (again) statusReq = null
  return (statusReq ??= api.get<JiraStatus>('/jira/status').then((status) => set({ status })).catch(() => { statusReq = null }))
}
export function useJiraStatus() { const s = useJira((x) => x.status); useEffect(() => void loadStatus(), []); return s }
useStore.subscribe((s, o) => { if (s.me?.id !== o.me?.id || s.me?.jiraLinked !== o.me?.jiraLinked) { statusReq = null; set({ status: null, issues: {}, missing: {}, cardsError: null }); if (s.me) void loadStatus() } })

/** Listeners for any change to an issue, for lists that keep their own order. */
export function putIssues(list: JiraIssue[]) {
  if (!list.length) return
  set((s) => { const issues = { ...s.issues }, missing = { ...s.missing }; for (const i of list) { const { key } = i; issues[key] = pickIssue(i); delete missing[key] } return { issues, missing } })
}
// A JiraIssueDetail carries more than the cache needs; keep only the card fields so lists stay light.
const pickIssue = (i: JiraIssue): JiraIssue => { const { comments, transitions, links, subtasks, messages, ...rest } = i as JiraIssueDetail; void comments; void transitions; void links; void subtasks; void messages; return rest }

const wanted = new Set<string>(); let timer = 0
/** Ask for cards. Everything asked for within a moment goes out as one request. */
export function requestCards(keys: string[], again = false) {
  const { issues, missing } = get()
  for (const k of keys) if (again || (!issues[k] && !missing[k])) wanted.add(k)
  if (wanted.size && !timer) timer = window.setTimeout(flush, 30)
}
async function flush() {
  timer = 0
  const all = [...wanted]; wanted.clear()
  for (let i = 0; i < all.length; i += 50) {
    const keys = all.slice(i, i + 50)
    try {
      const r = await api.get<List<JiraIssue>>('/jira/cards', { keys: keys.join(',') })
      set({ cardsError: null }); putIssues(r.items)
      const got = new Set(r.items.map((x) => x.key))
      set((s) => ({ missing: { ...s.missing, ...Object.fromEntries(keys.filter((k) => !got.has(k)).map((k) => [k, true as const])) } }))
    } catch (e) { set({ cardsError: e as Failure }) }
  }
}
on('jira.updated', (d: { issue: JiraIssue }) => {
  const old = get().issues[d.issue.key]
  if (old) putIssues([{ ...d.issue, url: d.issue.url || old.url, epicName: d.issue.epicName || old.epicName }])
})
on('hello', (d: { resumed: boolean }) => { if (!d.resumed) requestCards(Object.keys(get().issues), true) })

export const fetchDetail = async (key: string) => { const d = await api.get<JiraIssueDetail>('/jira/issues/' + encodeURIComponent(key)); putIssues([d]); return d }

/** Show the change at once; take it back if Jira refuses, and say why in Jira's words. */
async function optimistic(key: string, change: Partial<JiraIssue>, send: () => Promise<unknown>) {
  const old = get().issues[key]
  if (old) set((s) => ({ issues: { ...s.issues, [key]: { ...old, ...change } } }))
  try {
    const r = await send()
    if (r && typeof r === 'object' && 'key' in r) putIssues([r as JiraIssue]); else await fetchDetail(key)
  } catch (e) {
    if (old) set((s) => ({ issues: { ...s.issues, [key]: old } }))
    throw e
  }
}
export interface IssuePatch { summary?: string; description?: string; assignee?: string; priority?: string; labels?: string[]; dueDate?: string | null }
export const patchIssue = (key: string, p: IssuePatch, assigneeDisplay?: string) =>
  optimistic(key, { ...p, ...(p.assignee !== undefined ? { assigneeDisplay: assigneeDisplay ?? '' } : {}) } as Partial<JiraIssue>, () => api.patch(`/jira/issues/${key}`, p))
export const transitionIssue = (key: string, t: JiraIssueDetail['transitions'][number], fields: Record<string, unknown> = {}, comment = '') =>
  optimistic(key, { status: t.to, statusCategory: t.toCategory as JiraIssue['statusCategory'] }, () => api.post(`/jira/issues/${key}/transition`, { id: t.id, fields, comment }))
export const trying = (p: Promise<unknown>) => p.catch(failed)

export const PRIORITIES = ['Highest', 'High', 'Medium', 'Low', 'Lowest']
export const jiraUsers = async (q: string, project?: string) => (await api.get<List<{ username: string; displayName: string }>>('/jira/users', { q, project })).items
export const searchIssues = async (params: { jql?: string; q?: string; limit?: number }) => { const r = await api.get<List<JiraIssue>>('/jira/issues', params); putIssues(r.items); return r.items }
export const keyRe = /^[A-Z][A-Z0-9_]+-[1-9]\d*$/
export const looksLikeJql = (s: string) => /(!=|>=|<=|[=~<>]|\b(ORDER BY|IS (NOT )?EMPTY|IS (NOT )?NULL|IN\s*\(|NOT IN|WAS)\b)/i.test(s)
