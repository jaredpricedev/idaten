import type { ID, Message, RunDetail, User } from '@/api/types'
import type { Shift } from '@/work/shift'

/** Build from the live practice records. Taking an alert, ending a decision or finishing a task
 * changes the next snapshot just as it would on the server. */
export function practiceShift(ch: ID, messages: Message[], owners: Shift['changes'], runs: RunDetail[], users: User[]): Shift {
  const s: Shift = { at: new Date().toISOString(), alerts: [], changes: [], decisions: [], work: [], names: {}, limited: false }
  for (const u of users) s.names[u.id] = u.displayName || u.username
  for (const m of messages) {
    if (m.channelId !== ch || m.deletedAt || m.burnSeconds || m.props.dataRemoved) continue
    const a = m.props.alert, d = m.props.mark
    if (a) {
      s.alerts.unshift({ messageId: m.id, title: m.props.attachments?.[0]?.title || 'Alert', owner: a.owner, firedAt: a.firedAt, resolvedAt: a.resolvedAt })
      s.changes.push(...owners.filter((o) => o.messageId === m.id))
    }
    if (d?.kind === 'decision') s.decisions.unshift({ messageId: m.id, text: m.body, at: d.at, by: d.by, ended: d.ended ?? null })
  }
  for (const r of runs) {
    if (r.channelId !== ch || r.status !== 'active') continue
    for (const t of r.tasks) {
      if (t.state === 'done' || t.state === 'skipped') continue
      s.work.push({ kind: 'task', id: t.id, parentId: r.id, source: r.name, title: t.title, owner: t.assigneeId, dueAt: t.dueAt, dueOn: null })
    }
  }
  return s
}
