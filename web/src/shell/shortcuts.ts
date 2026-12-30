import type { FocusProfile, Macro, Prefs } from '@/api/types'

export const PROFILES = [
  ['available', 'Available', 'Use your usual desktop notifications.'],
  ['deep', 'Deep Work', 'Silence routine desktop alerts. Urgent messages, alerts, acknowledgements and reminders still get through.'],
  ['on-call', 'On Call', 'Include incoming alerts and urgent channel messages even when you are not mentioned.'],
] as const
export const profileName = (v?: FocusProfile) => PROFILES.find(([k]) => k === v)?.[1] ?? 'Available'

interface Step { label: string; group: string; patch?: Prefs; to?: string; unread?: boolean }
// A small, closed vocabulary. Stored actions cannot initiate writes to shared data or navigate to arbitrary URLs.
export const steps: Record<string, Step> = {
  ...Object.fromEntries(PROFILES.map(([focusProfile, name]) => ['focus-' + focusProfile, { label: name, group: 'Focus', patch: { focusProfile } }])),
  incident: { label: 'Start Incident mode', group: 'Incidents', patch: { incidentMode: true } },
  normal: { label: 'End Incident mode', group: 'Incidents', patch: { incidentMode: false } },
  ultra: { label: 'Turn on Ultra', group: 'Ultra', patch: { ultra: true } },
  standard: { label: 'Turn off Ultra', group: 'Ultra', patch: { ultra: false } },
  dark: { label: 'Dark', group: 'Theme', patch: { theme: 'dark' } },
  light: { label: 'Light', group: 'Theme', patch: { theme: 'light' } },
  system: { label: 'Device theme', group: 'Theme', patch: { theme: 'system' } },
  compact: { label: 'Compact', group: 'Density', patch: { density: 'compact' } },
  comfortable: { label: 'Comfortable', group: 'Density', patch: { density: 'comfortable' } },
  unread: { label: 'Unread channels only', group: 'Sidebar', unread: true },
  all: { label: 'Show all channels', group: 'Sidebar', unread: false },
  ...Object.fromEntries([['catch-up', 'Catch up'], ['threads', 'Threads'], ['saved', 'Saved'], ['drafts', 'Drafts'], ['search', 'Search'], ['work', 'Work'], ['work/replay', 'Incident replay'], ['work/handover', 'Shift handover']].map(([path, label]) => [path, { label: 'Open ' + label, group: 'Destination', to: '/' + path }])),
}

export function plan(actions: string[]) {
  const patch: Prefs = {}, groups = new Set<string>()
  let to: string | undefined, unread: boolean | undefined
  if (!Array.isArray(actions) || actions.length < 2 || actions.length > 7) return null
  for (const id of actions) {
    if (typeof id !== 'string' || !Object.hasOwn(steps, id)) return null
    const step = steps[id]
    if (groups.has(step.group)) return null
    groups.add(step.group)
    if (step.to) to = step.to
    if (step.unread !== undefined) unread = step.unread
    Object.assign(patch, step.patch)
  }
  return { patch, to, unread }
}
export function macros(p: Prefs): Macro[] {
  return Array.isArray(p.macros) ? p.macros.filter((m) => typeof m?.name === 'string' && m.name.trim() && plan(m.actions)).slice(0, 10) : []
}

export function pins(p: Prefs) {
  return Array.isArray(p.pinnedQueries) ? p.pinnedQueries.filter((v) => typeof v?.q === 'string' && v.q.trim() && (!v.teamId || typeof v.teamId === 'string')).slice(0, 10) : []
}

const valid = (id: unknown) => typeof id === 'string' && /^[a-z0-9-]{1,64}$/i.test(id)
export function parked(p: Prefs) {
  return Array.isArray(p.parked) ? p.parked.filter((item) => valid(item?.channelId) && [item.messageId, item.replyId, item.rootId].every((id) => id === undefined || valid(id))).slice(0, 12) : []
}
