// What the upgrade screens say in words, and reading a QUIRK configuration.
import type { ID, Pause, RunningVersion, Upgrade, UpgradeEvent, UpgradeFlow, UpgradeStage, UpgradeStep } from '@/api/types'
import { ago, clock, stamp } from '@/lib/time'

export const SYMBOL: Record<UpgradeStep['state'], string> = { done: '✓', now: '', blocked: '▲', unsure: '?', later: '' }
export const WORD: Record<UpgradeStep['state'], string> = { done: 'Done', now: 'Next', blocked: 'Waiting', unsure: 'Nobody confirmed it', later: 'Not yet' }
export const target = (u: Pick<Upgrade, 'versions'>) => u.versions.at(-1) ?? ''
export const when = (t: string) => { const s = stamp(t), c = clock(t); return s === c ? c : `${s} ${c}` }
export const span = (from: string | null, to: string | null) => (from && to ? `${when(from)} to ${when(to)}` : to ? `until ${when(to)}` : from ? `from ${when(from)}` : '')
export const elapsed = (t: string, now: number) => { const m = Math.max(1, Math.round((now - +new Date(t)) / 60000)); return m < 90 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days` }
export const holders = (f: UpgradeFlow, role: string): ID[] => (role ? (f.roles.find((r) => r.name === role)?.userIds ?? []) : [])
export const isMine = (u: Upgrade, f: UpgradeFlow, me: ID, now: number) => !u.ended && (
  (!u.blocked && !(u.startsAt && +new Date(u.startsAt) > now) && holders(f, u.steps.find((s) => s.id === u.currentId)?.role ?? '').includes(me)) || u.liftable.some((id) => holders(f, u.steps.find((s) => s.id === id)?.role ?? '').includes(me)))

/** How the next step stands to its pause, or how long it has waited. */
export function waiting(u: Upgrade, now: number): string {
  if (!u.currentId || u.blocked) return ''
  const start = u.startsAt ? +new Date(u.startsAt) : 0, end = u.endsAt ? +new Date(u.endsAt) : Infinity
  if (start > now) return `can start ${when(u.startsAt!)}`
  if (end < now) return `its window ended ${when(u.endsAt!)}`
  return `waiting ${elapsed(u.since, now)}${end < Infinity ? `, window ends ${when(u.endsAt!)}` : ''}`
}
export const windowOver = (u: Upgrade, now: number) => !!u.currentId && !!u.endsAt && +new Date(u.endsAt) < now
export const unconfirmed = (u: Upgrade) => u.steps.filter((s) => s.state === 'unsure')

const SAID: Record<UpgradeEvent['action'], string> = { start: 'started tracking it', done: 'marked done', saw: 'read it as done', undo: 'took back', lift: 'lifted', blocked: 'said it waits', unblocked: 'said it no longer waits', ticket: 'linked', path: 'changed the path to', finish: 'finished it', cancel: 'stopped tracking it', reopen: 'opened it again', run: 'started a run for' }
export function historyLine(e: UpgradeEvent, u: Upgrade): string {
  const step = u.steps.find((s) => s.id === e.step)?.label ?? ''
  const what = e.action === 'ticket' ? (e.data.ticket ? `linked ${e.step.startsWith('ticket:') ? `the ${e.step.slice(7)} ticket ` : ''}${ticketName(e.data.ticket)}` : 'removed a ticket')
    : e.action === 'path' ? `${SAID.path} ${(e.data.versions ?? []).join(', ')}` : ['done', 'saw', 'undo', 'lift', 'run'].includes(e.action) ? `${SAID[e.action]}: ${step || e.step}${e.action === 'done' && e.data.run ? ', after its run' : ''}` : SAID[e.action]
  return [what + (e.data.for ? ` for the ${e.data.for}` : ''), span(e.data.from ?? null, e.data.to ?? null), e.text].filter(Boolean).join('. ')
}
/** What to call a ticket: its key, also when it is an address in another Jira. */
export const ticketName = (t: string) => (t.includes(':') ? (/\/browse\/([A-Z][A-Z0-9_]+-\d+)/.exec(t)?.[1] ?? 'Ticket') : t)

/** A pause of this upgrade that is still on. It has to be lifted before the upgrade is stopped or finished. */
export const heldPauses = (u: Upgrade, now: number) => u.steps.filter((s) => s.kind === 'pause' && s.mark && !s.liftedAt && (!s.mark.to || +new Date(s.mark.to) > now))
/** "dev on 18.2.0", also when a path without stops labels the step "dev upgraded". */
export const stepName = (label: string, stepId: string) => label.replace(/ upgraded$/, ' on ' + stepId.split(':').slice(2).join(':'))
/** "6 of 9 done" */
export const progress = (r: { done: number; total: number }) => (r.total ? `${r.done} of ${r.total} done` : 'no tasks')

/** Plain text for an email or a status report. */
export function brief(u: Upgrade, now: number, href: string): string {
  const cur = u.steps.find((s) => s.id === u.currentId); const gaps = unconfirmed(u)
  return [
    `${u.app} ${target(u)}${u.fromVersion ? `, from ${u.fromVersion}` : ''}${u.ticket ? ` (${ticketName(u.ticket.key)})` : ''}`,
    ...u.steps.map((s) => `${s.state === 'done' ? '[x]' : s.state === 'unsure' ? '[?]' : '[ ]'} ${s.label}`),
    cur ? `Next: ${cur.label}${cur.role ? `, ${cur.role}` : ''}${waiting(u, now) ? `, ${waiting(u, now)}` : ''}` : 'Every step is past.',
    ...(u.blocked ? [`Waiting for: ${u.blocked.text}`] : []), ...(gaps.length ? [`Not confirmed: ${gaps.map((s) => s.label).join(', ')}`] : []), href,
  ].join('\n')
}
export const runningFor = (u: Upgrade, st: UpgradeStage, all: RunningVersion[]) => st.environments.map((e) => ({ env: e, r: all.find((x) => x.environment === e && x.app.toLowerCase() === u.app.toLowerCase()) }))
export const reportAge = (r: RunningVersion) => ago(r.reportedAt)
/** A report older than a day is old: whatever reports every few minutes has stopped. */
export const isOld = (r: Pick<RunningVersion, 'reportedAt'>, now: number) => now - +new Date(r.reportedAt) > 864e5

// ───── pauses
export const pauseEnd = (p: Pause) => Math.min(p.liftedAt ? +new Date(p.liftedAt) : Infinity, p.to ? +new Date(p.to) : Infinity)
export const isOn = (p: Pause, now: number) => +new Date(p.from) <= now && pauseEnd(p) > now
export const overlaps = (p: Pause, all: Pause[], now: number) => all.filter((o) => o.id !== p.id && o.stageId === p.stageId && pauseEnd(o) > now && pauseEnd(p) > now && +new Date(o.from) < pauseEnd(p) && +new Date(p.from) < pauseEnd(o))

/** An id that stays put when the name changes later. */
export function slug(name: string, taken: string[]): string { const b = name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 32) || 'stage'; let s = b; for (let i = 2; taken.includes(s); i++) s = `${b}-${i}`; return s }

/** The `upgrades` block of QUIRK's config/quirk.json, or the whole file. People are not in it, so roles come over empty. */
export function fromQuirk(text: string, now: UpgradeFlow): UpgradeFlow {
  let j: any; try { j = JSON.parse(text) } catch { throw new Error('That is not valid JSON. Paste config/quirk.json, or its "upgrades" block.') }
  const u = j?.upgrades ?? j; if (!Array.isArray(u?.stages) || !u.stages.length) throw new Error('There are no upgrade stages in that. Paste config/quirk.json, or its "upgrades" block.')
  const str = (v: unknown) => (typeof v === 'string' ? v.trim() : ''); const ids: string[] = []; const names = new Set<string>([str(u.ticket_by), str(u.approved_by)])
  const stages: UpgradeStage[] = u.stages.map((s: any) => {
    const old = now.stages.find((x) => x.name === str(s.name)); const id = old && !ids.includes(old.id) ? old.id : slug(str(s.name), [...ids, ...now.stages.map((x) => x.id)]); ids.push(id); names.add(str(s.pause_by)); names.add(str(s.upgrade_by))
    return { id, name: str(s.name), environments: Array.isArray(s.environments) ? s.environments.map(str).filter(Boolean) : [], pauseName: str(s.pause_name) || 'PAUSE', pauseRole: str(s.pause_by), upgradeRole: str(s.upgrade_by), signoffs: old?.signoffs ?? [], playbookId: old?.playbookId ?? null }
  })
  for (const s of stages) for (const g of s.signoffs) names.add(g.role)
  names.delete('')
  return { ...now, approvedStatuses: Array.isArray(u.approved_statuses) && u.approved_statuses.length ? u.approved_statuses.map(str).filter(Boolean) : now.approvedStatuses, ticketRole: str(u.ticket_by), approvedRole: str(u.approved_by), stages, roles: [...names].map((name) => ({ name, userIds: now.roles.find((r) => r.name === name)?.userIds ?? [] })) }
}
