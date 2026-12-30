// The shapes the server sends, and what the screens say about them in words. No React here, so the tests can read it.
export interface Stage { id: string; name: string; environments: string[]; pauseName: string; pauseRole: string; upgradeRole: string; signoffs: { id: string; name: string; role: string }[] }
export interface Flow { approvedStatuses: string[]; ticketRole: string; approvedRole: string; stages: Stage[]; roles: { name: string; userIds: string[] }[]; channelId: string; version: number }
export interface Mark { userId: string; at: string; text: string; for: string; from: string | null; to: string | null }
export interface Step { id: string; kind: 'ticket' | 'approved' | 'signoff' | 'pause' | 'upgraded'; label: string; role: string; stageId: string; version: string; state: 'done' | 'now' | 'blocked' | 'unsure' | 'later'; mark: Mark | null; seen: Mark | null; liftedAt: string | null; differs: string; detail: string }
export interface UpgradeEvent { id: number; action: 'start' | 'path' | 'done' | 'saw' | 'undo' | 'lift' | 'blocked' | 'unblocked' | 'ticket' | 'finish' | 'cancel' | 'reopen'; step: string; text: string; data: { versions?: string[]; ticket?: string; from?: string; to?: string; for?: string }; userId: string; at: string }
export interface Upgrade { id: string; teamId: string; app: string; fromVersion: string; versions: string[]; ticket: { key: string; title: string; status: string; category: string } | null; stageTickets: Record<string, string>; steps: Step[]; currentId: string; blocked: Mark | null; liftable: string[]; since: string; startsAt: string | null; endsAt: string | null; ended: Mark | null; how: '' | 'finish' | 'cancel'; creatorId: string; createdAt: string; messageId: string; events?: UpgradeEvent[] }
export interface Pause { id: string; stageId: string; text: string; from: string; to: string | null; userId: string; upgradeId: string; liftedAt: string | null }
export interface Running { environment: string; app: string; versions: string[]; reportedAt: string; reporterId: string }
export interface Board { flow: Flow; upgrades: Upgrade[]; pauses: Pause[]; running: Running[]; admin: boolean }

export const SYMBOL: Record<Step['state'], string> = { done: '✓', now: '●', blocked: '▲', unsure: '?', later: '' }
export const WORD: Record<Step['state'], string> = { done: 'Done', now: 'Next', blocked: 'Waiting', unsure: 'Nobody confirmed it', later: 'Not yet' }
export const target = (u: Pick<Upgrade, 'versions'>) => u.versions[u.versions.length - 1] ?? ''
export function when(t: string, now = Date.now()): string {
  const d = new Date(t), n = new Date(now)
  const time = d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
  if (d.toDateString() === n.toDateString()) return time
  return `${d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === n.getFullYear() ? undefined : 'numeric' })} ${time}`
}
export const span = (from: string | null, to: string | null) => (from && to ? `${when(from)} to ${when(to)}` : to ? `until ${when(to)}` : from ? `from ${when(from)}` : '')
export const elapsed = (t: string, now: number) => { const m = Math.max(1, Math.round((now - +new Date(t)) / 60000)); return m < 90 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days` }
export const holders = (f: Flow, role: string): string[] => (role ? (f.roles.find((r) => r.name === role)?.userIds ?? []) : [])
export const isMine = (u: Upgrade, f: Flow, me: string, now: number) => {
  const has = (id: string) => holders(f, u.steps.find((s) => s.id === id)?.role ?? '').includes(me)
  return !u.ended && ((!u.blocked && !(u.startsAt && +new Date(u.startsAt) > now) && has(u.currentId)) || u.liftable.some(has))
}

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

const SAID: Record<UpgradeEvent['action'], string> = { start: 'started tracking it', done: 'marked done', saw: 'read it as done', undo: 'took back', lift: 'lifted', blocked: 'said it waits', unblocked: 'said it no longer waits', ticket: 'linked', path: 'changed the path to', finish: 'finished it', cancel: 'stopped tracking it', reopen: 'opened it again' }
export function historyLine(e: UpgradeEvent, u: Upgrade): string {
  const step = u.steps.find((s) => s.id === e.step)?.label ?? ''
  const what = e.action === 'ticket' ? (e.data.ticket ? `linked ${e.step.startsWith('ticket:') ? `the ${e.step.slice(7)} ticket ` : ''}${ticketName(e.data.ticket)}` : 'removed a ticket')
    : e.action === 'path' ? `${SAID.path} ${(e.data.versions ?? []).join(', ')}` : ['done', 'saw', 'undo', 'lift'].includes(e.action) ? `${SAID[e.action]}: ${step || e.step}` : SAID[e.action]
  return [what + (e.data.for ? ` for the ${e.data.for}` : ''), span(e.data.from ?? null, e.data.to ?? null), e.text].filter(Boolean).join('. ')
}
/** What to call a ticket: its key, also when it is an address in another Jira. */
export const ticketName = (t: string) => (t.includes(':') ? (/\/browse\/([A-Z][A-Z0-9_]+-\d+)/.exec(t)?.[1] ?? 'Ticket') : t)

/** Plain text for an email or a status report. */
export function brief(u: Upgrade, now: number, href: string): string {
  const cur = u.steps.find((s) => s.id === u.currentId), gaps = unconfirmed(u), wait = waiting(u, now)
  return [
    `${u.app} ${target(u)}${u.fromVersion ? `, from ${u.fromVersion}` : ''}${u.ticket ? ` (${ticketName(u.ticket.key)})` : ''}`,
    ...u.steps.map((s) => `${s.state === 'done' ? '[x]' : s.state === 'unsure' ? '[?]' : '[ ]'} ${s.label}`),
    cur ? `Next: ${cur.label}${cur.role ? `, ${cur.role}` : ''}${wait ? `, ${wait}` : ''}` : 'Every step is past.',
    u.blocked ? `Waiting for: ${u.blocked.text}` : '', gaps.length ? `Not confirmed: ${gaps.map((s) => s.label).join(', ')}` : '', href,
  ].filter(Boolean).join('\n')
}
export const runningFor = (u: Upgrade, st: Stage, all: Running[]) => st.environments.map((e) => ({ env: e, r: all.find((x) => x.environment === e && x.app.toLowerCase() === u.app.toLowerCase()) }))

// ───── pauses
export const pauseEnd = (p: Pause) => Math.min(p.liftedAt ? +new Date(p.liftedAt) : Infinity, p.to ? +new Date(p.to) : Infinity)
export const isOn = (p: Pause, now: number) => +new Date(p.from) <= now && pauseEnd(p) > now
export const overlaps = (p: Pause, all: Pause[], now: number) => all.filter((o) => o.id !== p.id && o.stageId === p.stageId && pauseEnd(o) > now && pauseEnd(p) > now && +new Date(o.from) < pauseEnd(p) && +new Date(p.from) < pauseEnd(o))

/** An id that stays put when the name changes later. */
export function slug(name: string, taken: string[]): string { const b = name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 32) || 'stage'; let s = b; for (let i = 2; taken.includes(s); i++) s = `${b}-${i}`; return s }

/** The `upgrades` block of QUIRK's config/quirk.json, or the whole file. People are not in it, so roles come over empty. */
export function fromQuirk(text: string, now: Flow): Flow {
  let j: any; try { j = JSON.parse(text) } catch { throw new Error('That is not valid JSON. Paste config/quirk.json, or its "upgrades" block.') }
  const u = j?.upgrades ?? j; if (!Array.isArray(u?.stages) || !u.stages.length) throw new Error('There are no upgrade stages in that. Paste config/quirk.json, or its "upgrades" block.')
  const str = (v: unknown) => (typeof v === 'string' ? v.trim() : ''); const ids: string[] = []; const names = new Set<string>([str(u.ticket_by), str(u.approved_by)])
  const stages: Stage[] = u.stages.map((s: any) => {
    const old = now.stages.find((x) => x.name === str(s.name)); const id = old && !ids.includes(old.id) ? old.id : slug(str(s.name), [...ids, ...now.stages.map((x) => x.id)]); ids.push(id); names.add(str(s.pause_by)); names.add(str(s.upgrade_by))
    return { id, name: str(s.name), environments: Array.isArray(s.environments) ? s.environments.map(str).filter(Boolean) : [], pauseName: str(s.pause_name) || 'PAUSE', pauseRole: str(s.pause_by), upgradeRole: str(s.upgrade_by), signoffs: old?.signoffs ?? [] }
  })
  for (const s of stages) for (const g of s.signoffs) names.add(g.role)
  names.delete('')
  return { ...now, approvedStatuses: Array.isArray(u.approved_statuses) && u.approved_statuses.length ? u.approved_statuses.map(str).filter(Boolean) : now.approvedStatuses, ticketRole: str(u.ticket_by), approvedRole: str(u.approved_by), stages, roles: [...names].map((name) => ({ name, userIds: now.roles.find((r) => r.name === name)?.userIds ?? [] })) }
}

// ───── what people type and post
/** The first Jira key in a message, written bare or as a /browse/ link. */
export const findKey = (text: string): string => /(?:\/browse\/|(?<![\w/.-])(?!(?:UTF|SHA|ISO|AES|RFC|FIPS|IL)-))([A-Z][A-Z0-9_]{1,30}-[1-9]\d{0,8})(?![\w-])/.exec(text)?.[1] ?? ''

/** The commands the panel answers itself. Anything else goes to the server. */
export function readCommand(message: string): { tab: 'upgrades' | 'tickets'; ticket: string } | null {
  const m = /^\/(upgrade|ticket)(?:\s+(\S+))?\s*$/i.exec(message.trim())
  if (!m) return null
  const arg = (m[2] ?? '').toUpperCase()
  if (m[1].toLowerCase() === 'upgrade') return arg ? null : { tab: 'upgrades', ticket: '' }
  return !arg || /^[A-Z][A-Z0-9_]{1,30}-[1-9]\d{0,8}$/.test(arg) ? { tab: 'tickets', ticket: arg } : null
}
