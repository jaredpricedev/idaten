// What runs where, as plain functions: the order of environments, how rows differ, filters and the history in words.
import type { ID, RunningEvent, RunningState, RunningVersion, UpgradeStage } from '@/api/types'

export const STATE: Record<RunningState, string> = { healthy: 'Healthy', progressing: 'Progressing', failing: 'Failing', unknown: 'Unknown' }
export const STATES = Object.keys(STATE) as RunningState[]

export const key = (r: Pick<RunningVersion, 'environment' | 'app'>) => `${r.environment}\n${r.app}`
export const shortDigest = (d: string) => d.slice(7, 19)
const byName = (a: string, b: string) => a.localeCompare(b, undefined, { numeric: true, sensitivity: 'base' })

/** The environments that report, in the order of the upgrade stages, then the rest by name. */
export function environments(items: RunningVersion[], stages: Pick<UpgradeStage, 'name' | 'environments'>[]): { name: string; stage: string }[] {
  const have = new Set(items.map((r) => r.environment)), out: { name: string; stage: string }[] = []
  for (const s of stages) for (const e of s.environments) if (have.delete(e)) out.push({ name: e, stage: s.name })
  return [...out, ...[...have].sort(byName).map((name) => ({ name, stage: '' }))]
}

/** Numbers decide, part by part: v18.10.0 is newer than 18.9.3, and a release is newer than its candidate. */
export function newer(a: string, b: string): number {
  const cut = (v: string) => { const [, n = '', rest = ''] = /^[vV]?([\d.]*)(.*)$/.exec(v) ?? []; return { n: n.split('.').filter(Boolean).map(Number), rest } }
  const x = cut(a), y = cut(b)
  for (let i = 0; i < Math.max(x.n.length, y.n.length); i++) { const d = (x.n[i] ?? 0) - (y.n[i] ?? 0); if (d) return d }
  const pre = (s: string) => /^[-+_.]*(rc|alpha|beta|pre|dev|snapshot)/i.test(s)
  return pre(x.rest) !== pre(y.rest) ? (pre(x.rest) ? -1 : 1) : byName(x.rest, y.rest)
}
const set = (l: string[]) => [...l].sort().join(' ')
const top = (l: string[]) => [...l].sort(newer).at(-1) ?? ''

export interface Spread {
  /** how many different versions run, when the environments of one app do not all run the same; 1 when they do */
  versions: number
  /** environments that do not run the newest, or still run an older one beside it */
  behind: Set<string>
  /** environments that run another image than most under the same version tag (all of them, when there is no most) */
  images: Set<string>
}
export function spread(row: RunningVersion[]): Spread {
  const groups = new Map<string, RunningVersion[]>()
  for (const r of row) { const k = set(r.versions); groups.set(k, [...(groups.get(k) ?? []), r]) }
  // The newest has the highest version, and of those the fewest old ones beside it.
  const newest = [...groups.values()].map((g) => g[0].versions).sort((a, b) => newer(top(a), top(b)) || b.length - a.length).at(-1)
  const behind = new Set<string>(), images = new Set<string>()
  for (const [k, g] of groups) {
    if (newest && k !== set(newest)) g.forEach((r) => behind.add(r.environment))
    const known = g.filter((r) => r.digests.length), count = new Map<string, number>()
    for (const r of known) count.set(set(r.digests), (count.get(set(r.digests)) ?? 0) + 1)
    if (count.size < 2) continue
    const most = Math.max(...count.values()), usual = [...count].filter(([, n]) => n === most)
    known.filter((r) => usual.length > 1 || set(r.digests) !== usual[0][0]).forEach((r) => images.add(r.environment))
  }
  return { versions: groups.size > 1 ? new Set(row.flatMap((r) => r.versions)).size : 1, behind, images }
}

export interface Filters { owner: string /* '' | me | none | id */; state: RunningState | ''; q: string; differ: boolean }
export function readFilters(search: string): Filters {
  const p = new URLSearchParams(search), state = p.get('state') as RunningState
  return { owner: p.get('owner') ?? '', state: STATES.includes(state) ? state : '', q: p.get('q') ?? '', differ: p.get('differ') === '1' }
}
/** The address for these filters; other things in it, such as the team, stay. */
export function writeFilters(search: string, f: Filters): string {
  const p = new URLSearchParams(search)
  for (const [k, v] of [['owner', f.owner], ['state', f.state], ['q', f.q], ['differ', f.differ ? '1' : '']]) if (v) p.set(k, v); else p.delete(k)
  const s = p.toString(); return s ? '?' + s : ''
}
export function matches(r: RunningVersion, f: Filters, me: ID, ownerName: string): boolean {
  if (f.owner === 'none' ? r.ownerId : f.owner && r.ownerId !== (f.owner === 'me' ? me : f.owner)) return false
  if (f.state && r.state !== f.state) return false
  const q = f.q.trim().toLowerCase()
  return !q || [r.app, r.environment, ...r.versions, ...r.digests, ownerName].join('\n').toLowerCase().includes(q)
}

export interface Row { app: string; cells: Map<string, RunningVersion>; spread: Spread; hit: Set<string> }
/** One row per app. A row stays when any of its environments matches; the ones that do not are kept, to compare with. */
export function rows(items: RunningVersion[], f: Filters, me: ID, name: (id: ID | null) => string): Row[] {
  const apps = new Map<string, RunningVersion[]>()
  for (const r of items) apps.set(r.app, [...(apps.get(r.app) ?? []), r])
  return [...apps].sort(([a], [b]) => byName(a, b)).map(([app, l]) => ({ app, cells: new Map(l.map((r) => [r.environment, r])), spread: spread(l), hit: new Set(l.filter((r) => matches(r, f, me, name(r.ownerId))).map((r) => r.environment)) }))
    .filter((r) => r.hit.size && (!f.differ || r.spread.behind.size || r.spread.images.size))
}

/** The width of the column of app names, as in running.css. */
export const APP_COLUMN = 164
/** When the environments do not all fit, each column gets the width that makes a whole number of them fit beside the
 * names, so that none is cut in half at either end. 0 when they all fit and may share the room. */
export function column(room: number, envs: number): number {
  const free = room - APP_COLUMN
  return envs * 176 <= free ? 0 : Math.floor(free / Math.max(1, Math.floor(free / 158)))
}

export const versionText = (v: string[]) => v.join(' and ')
/** A history row as a sentence. `older` is the row before it, to tell a new version from a new image of the same one. */
export function historyText(e: RunningEvent, older: RunningEvent | undefined, name: (id: ID | null) => string): string {
  const who = e.userId ? name(e.userId) : 'A report'
  const now = e.state === 'unknown' ? '' : `, ${STATE[e.state].toLowerCase()}`
  if (e.what === 'version') return older && set(older.versions) === set(e.versions) ? `${who} reported a new image of ${versionText(e.versions)}${now}` : `${who} reported version ${versionText(e.versions)}${now}`
  if (e.what === 'state') return e.state === 'unknown' ? `${who} reported the state as unknown` : `${who} reported it ${STATE[e.state].toLowerCase()}`
  if (e.what === 'decision') return e.decisionId ? `${who} set the decision` : `${who} changed the decision`
  return !e.ownerId ? `${who} left it with no owner` : e.ownerId === e.userId ? `${who} took it` : `${who} handed it to ${name(e.ownerId)}`
}

/** The id in the address of a message: /m/{id}, a channel address with ?m={id}, or the id alone. */
export function messageId(text: string): string | null {
  const id = '([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})'
  return (new RegExp(`(?:^|/m/|[?&]m=)${id}(?=$|[?&#/])`, 'i').exec(text.trim())?.[1] ?? null)?.toLowerCase() ?? null
}

export const reportCommand = (origin: string, team: ID, env: string) =>
  `curl -X PUT ${origin}/api/v1/teams/${team}/running \\\n  -H "Authorization: Bearer $IDATEN_TOKEN" -H 'Content-Type: application/json' \\\n  -d '{"items":[{"environment":"${env}","app":"GitLab","version":"18.5.0",\n       "digest":"sha256:'"$DIGEST"'","state":"healthy"}]}'`
