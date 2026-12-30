import type { AlertHistory, ID, Time } from '@/api/types'

export interface Shift {
  at: Time
  alerts: { messageId: ID; title: string; owner: ID | null; firedAt: Time; resolvedAt: Time | null }[]
  changes: (AlertHistory['history'][number] & { messageId: ID })[] // newest first
  decisions: { messageId: ID; text: string; at: Time; by: ID; ended: Time | null }[]
  work: { id: ID; parentId: ID; kind: 'task' | 'card'; source: string; title: string; owner: ID | null; dueAt: Time | null; dueOn: string | null }[]
  names: Record<ID, string>
  limited: boolean
}

export interface Moment {
  at: Time
  messageId: ID
  title: string
  kind: 'fired' | 'resolved' | 'owner' | 'decision' | 'ended'
  detail: string
}

const ms = Date.parse
const name = (s: Shift, id: ID | null) => id ? s.names[id] || 'Former member' : 'Unassigned'
const excerpt = (s: string) => s.trim().replace(/\s+/g, ' ') || 'Open the original message'

/** A decision linked by time only is channel context, not an inferred cause of an alert. */
export function replay(s: Shift, alertId = ''): Moment[] {
  const timeline: Moment[] = []
  const alerts = new Map(s.alerts.filter((a) => !alertId || a.messageId === alertId).map((a) => [a.messageId, a]))
  const focus = alerts.get(alertId)
  for (const a of alerts.values()) {
    timeline.push({ at: a.firedAt, messageId: a.messageId, kind: 'fired', title: a.title || 'Alert', detail: 'Alert fired' })
  }
  // Preserve database order even where the browser rounds two changes to the same millisecond.
  for (const x of s.changes.slice().reverse()) {
    const a = alerts.get(x.messageId)
    if (!a) continue
    const by = name(s, x.actorId)
    const detail = x.action === 'handed' ? by + ' handed over to ' + name(s, x.userId) : by + (x.action === 'took' ? ' took ownership' : ' released the alert')
    timeline.push({ at: x.at, messageId: x.messageId, kind: 'owner', title: a.title || 'Alert', detail })
  }
  const during = (at: Time) => !focus || (ms(at) >= ms(focus.firedAt) && (!focus.resolvedAt || ms(at) <= ms(focus.resolvedAt)))
  for (const d of s.decisions) {
    const title = excerpt(d.text)
    if (during(d.at)) timeline.push({ at: d.at, messageId: d.messageId, title, kind: 'decision', detail: name(s, d.by) + ' marked a channel decision' })
    if (d.ended && during(d.ended)) timeline.push({ at: d.ended, messageId: d.messageId, title, kind: 'ended', detail: 'Channel decision ended' })
  }
  for (const a of alerts.values()) {
    if (a.resolvedAt) timeline.push({ at: a.resolvedAt, messageId: a.messageId, kind: 'resolved', title: a.title || 'Alert', detail: 'Alert resolved' })
  }
  return timeline.sort((a, b) => ms(a.at) - ms(b.at))
}
export interface Entry { key: string; title: string; detail: string; href: string }
export interface Group { title: string; items: Entry[] }

/** Time range controls decisions only. Older open alerts and work must stay visible across shifts. */
export function handover(s: Shift, hours: number, date: (at: Time) => string): Group[] {
  const since = ms(s.at) - hours * 3600_000
  const alerts = s.alerts.filter((a) => !a.resolvedAt).sort((a, b) => Number(!!a.owner) - Number(!!b.owner) || ms(a.firedAt) - ms(b.firedAt))
  const decisions = s.decisions.filter((d) => ms(d.ended ?? d.at) >= since)
  return [
    { title: 'Unresolved alerts', items: alerts.map((a) => ({
      key: 'alert/' + a.messageId, title: excerpt(a.title || 'Alert'),
      detail: name(s, a.owner) + ' · Firing since ' + date(a.firedAt), href: '/m/' + a.messageId,
    })) },
    { title: 'Decisions in the last ' + hours + ' hours', items: decisions.map((d) => ({
      key: 'decision/' + d.messageId, title: excerpt(d.text), href: '/m/' + d.messageId,
      detail: d.ended ? 'No longer in effect · ' + date(d.ended) : name(s, d.by) + ' · ' + date(d.at),
    })) },
    { title: 'Outstanding work', items: s.work.map((w) => ({
      key: w.kind + '/' + w.id, title: excerpt(w.title),
      detail: [w.source, name(s, w.owner), w.dueAt ? 'Due ' + date(w.dueAt) : w.dueOn ? 'Due ' + w.dueOn : ''].filter(Boolean).join(' · '),
      href: w.kind === 'task' ? '/work/runs/' + w.parentId : '/work/boards/' + w.parentId + '?card=' + w.id,
    })) },
  ]
}

export const limitNotice = 'Partial snapshot. Some items or earlier ownership changes are outside the display limit.'
export function draft(channel: string, asOf: string, origin: string, groups: Group[], limited: boolean, omitted: ReadonlySet<string>): string {
  const lines = ['Shift handover · ' + channel, asOf]
  if (limited) lines.push(limitNotice)
  for (const g of groups) {
    lines.push('', g.title)
    const selected = g.items.filter((item) => !omitted.has(item.key))
    if (!selected.length) lines.push(g.items.length ? 'None selected.' : 'None in this snapshot.')
    for (const item of selected) lines.push('- ' + item.title + ' — ' + item.detail + '\n  ' + origin + item.href)
  }
  // Neutralize chat mentions without corrupting email addresses or links.
  return lines.join('\n').replace(/(^|[^\p{L}\p{N}_@./-])@(?=[A-Za-z0-9])/gu, '$1＠')
}
