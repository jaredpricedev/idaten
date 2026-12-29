// The record of one team, shared by the screen and the panel beside it, so that both change together.
import { useEffect } from 'react'
import { create } from 'zustand'
import { api, type Failure } from '@/api/client'
import type { ID, RunningList } from '@/api/types'
import { addUsers } from '@/state/store'
import { useReloadOn } from './common'

interface Held { data?: RunningList; error?: Failure }
const useHeld = create<Record<ID, Held>>(() => ({}))
const busy = new Set<ID>(), again = new Set<ID>()

export async function loadRunning(team: ID): Promise<void> {
  if (busy.has(team)) { again.add(team); return }
  busy.add(team)
  try { const data = await api.get<RunningList>(`/teams/${team}/running`); addUsers(data.users); useHeld.setState({ [team]: { data } }) }
  catch (e) { useHeld.setState((s) => ({ [team]: { data: s[team]?.data, error: e as Failure } })) }
  finally { busy.delete(team); if (again.delete(team)) void loadRunning(team) }
}

export function useRunning(team: ID) {
  const held = useHeld((s) => s[team])
  useEffect(() => { void loadRunning(team) }, [team])
  // Ending, editing or deleting a linked decision changes what the list says about it.
  useReloadOn(['running.changed', 'message.updated', 'message.deleted'], () => loadRunning(team), (d) => (d.teamId ? d.teamId === team : !!useHeld.getState()[team]?.data?.decisions[d.message?.id ?? d.id]))
  return { data: held?.data, error: held?.error, reload: () => loadRunning(team) }
}
