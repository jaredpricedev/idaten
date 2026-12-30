// Saved searches: my own (kept in this browser) and the favourites I starred in Jira.
import { useEffect } from 'react'
import { create } from 'zustand'
import { useShallow } from 'zustand/react/shallow'
import { api, type List } from '@/api/client'
import { useStore } from '@/state/store'
import { useJiraStatus } from './jira'

export interface Filter { id: string; name: string; jql: string; own?: boolean }
export const MINE: Filter = { id: 'mine', name: 'Assigned to me', jql: 'assignee = currentUser() AND statusCategory != Done ORDER BY priority DESC, updated DESC' }
export const CREATED: Filter = { id: 'created', name: 'Created by me', jql: 'reporter = currentUser() ORDER BY created DESC' }
const key = () => 'muster.work.filters.' + (useStore.getState().me?.id ?? '')
const read = (): Filter[] => { try { return JSON.parse(localStorage.getItem(key()) ?? '[]') as Filter[] } catch { return [] } }
const useStoreF = create<{ own: Filter[]; jira: Filter[] }>(() => ({ own: [], jira: [] }))
const write = (own: Filter[]) => { localStorage.setItem(key(), JSON.stringify(own)); useStoreF.setState({ own }) }
export function addFilter(jql: string, name = jql.length > 40 ? jql.slice(0, 39) + '…' : jql) { write([...read().filter((f) => f.jql !== jql), { id: 'own:' + jql, name, jql, own: true }]) }
export const removeFilter = (id: string) => write(read().filter((f) => f.id !== id))
export function useFilters(): Filter[] {
  const linked = useJiraStatus()?.linked
  useEffect(() => { useStoreF.setState({ own: read() }) }, [])
  useEffect(() => { if (linked) api.get<List<Filter>>('/jira/filters').then((r) => useStoreF.setState({ jira: r.items })).catch(() => {}) }, [linked])
  return useStoreF(useShallow((s) => [...s.own, ...s.jira]))
}
