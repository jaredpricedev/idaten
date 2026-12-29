// The choices behind muting several channels and the way to Catch up, as plain functions.
import type { ID, MyChannel } from '@/api/types'

/** The channels whose setting would change. Only these are sent, and only these are put back by Undo. */
export const muteChange = (channels: Record<ID, MyChannel>, ids: ID[], muted: boolean): ID[] => ids.filter((id) => channels[id] && channels[id].muted !== muted)

/** What a section's menu offers: unmute when every one is muted, else mute. Nothing for an empty section. */
export function sectionMute(channels: Record<ID, MyChannel>, ids: ID[], direct: boolean): { muted: boolean; label: string } | null {
  const mine = ids.filter((id) => channels[id]); if (!mine.length) return null
  const muted = !mine.every((id) => channels[id].muted); const verb = muted ? 'Mute' : 'Unmute', noun = direct ? 'conversation' : 'channel'
  return { muted, label: mine.length === 1 ? `${verb} this ${noun}` : `${verb} these ${mine.length} ${noun}s` }
}

const byName = new Intl.Collator(undefined, { numeric: true }).compare
/** Busiest first: most unread, then by name. */
export const busiest = (list: { id: ID; name: string; unread: number }[]) => [...list].sort((a, b) => b.unread - a.unread || byName(a.name, b.name))

/** What Save has to do, given what was muted when the list opened and what is ticked now. */
export function muteDiff(before: Set<ID>, now: Set<ID>) { return { mute: [...now].filter((i) => !before.has(i)), unmute: [...before].filter((i) => !now.has(i)) } }

export function mutedSaid(muted: number, unmuted: number): string {
  const n = (k: number) => `${k} ${k === 1 ? 'channel' : 'channels'}`
  return muted && unmuted ? `Muted ${n(muted)} and unmuted ${unmuted}.` : muted ? `Muted ${n(muted)}.` : unmuted ? `Unmuted ${n(unmuted)}.` : 'Nothing changed.'
}

export const chunks = <T>(l: T[], size: number): T[][] => Array.from({ length: Math.ceil(l.length / size) }, (_, i) => l.slice(i * size, (i + 1) * size))

export const flagText = (n: number) => (n === 1 ? '1 message waits for you here. Show it in Catch up' : `${n} messages wait for you here. Show them in Catch up`)
export const startText = (n: number) => (n === 1 ? '1 thing waits for you.' : `${n} things wait for you.`)
