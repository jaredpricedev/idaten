// Who is on call in a channel, asked once per channel and again when the turn ends or the rota changes. Never polled.
import { useEffect } from 'react'
import { create } from 'zustand'
import { api } from '@/api/client'
import type { ID, RotaView } from '@/api/types'
import { on } from '@/state/socket'
import { addUsers, displayName, useStore } from '@/state/store'

const useRotas = create<Record<ID, RotaView | null>>(() => ({}))
const timers = new Map<ID, number>()
async function load(channel: ID) {
  try {
    const r = await api.get<RotaView>(`/channels/${channel}/rota`); addUsers(r.users); useRotas.setState({ [channel]: r })
    clearTimeout(timers.get(channel))
    // setTimeout holds at most 24 days; a longer turn is asked about once on the way.
    if (r.onCall) timers.set(channel, window.setTimeout(() => void load(channel), Math.min(Math.max(1000, +new Date(r.onCall.until) - Date.now() + 1000), 2 ** 31 - 1)))
  } catch { useRotas.setState({ [channel]: null }) /* the line says nobody has it, which is still true */ }
}
const again = (d: { channelId?: ID }) => { if (d.channelId && d.channelId in useRotas.getState()) void load(d.channelId) }
for (const t of ['rota.changed', 'channel.member_added', 'channel.member_removed']) on(t, again)
on('hello', (d: { resumed: boolean }) => { if (!d.resumed) for (const id of Object.keys(useRotas.getState())) void load(id) })

export function useOnCall(channel: ID): { id: ID; name: string } | null {
  const view = useRotas((s) => s[channel])
  useEffect(() => { if (!(channel in useRotas.getState())) { useRotas.setState({ [channel]: null }); void load(channel) } }, [channel])
  const id = view?.onCall?.userId
  const name = useStore((s) => (id ? displayName(s.users[id]) : ''))
  return id ? { id, name } : null
}
