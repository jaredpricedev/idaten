// One page for the status report: what we are working on, what we finished, what is next.
import { Copy, Printer } from 'lucide-react'
import { useState } from 'react'
import type { Failure } from '@/api/client'
import { Link } from 'wouter'
import type { Card, ID, JiraIssue, Board, Run, Team } from '@/api/types'
import { openPanel } from '@/state/panel'
import { displayName, need, useStore } from '@/state/store'
import { Button, Input, Skeleton, toast } from '@/ui'
import { ErrorBox, copy, isoDay, shortDay, useLoad, useReloadOn, type Loaded } from './common'
import { localCards, teamBoards, teamRuns } from './data'
import { LinkJira } from './JiraControls'
import { searchIssues, useJiraStatus } from './jira'

interface Item { id: string; key?: string; title: string; who: string; note: string; href?: string; issue?: boolean }
type Section = 'working' | 'completed' | 'planned'
const TITLES: Record<Section, string> = { working: 'Working on', completed: 'Completed this week', planned: 'Planned' }

/** Monday 00:00 of the week `back` weeks ago. */
export function weekStart(back = 0) { const d = new Date(); d.setHours(0, 0, 0, 0); d.setDate(d.getDate() - ((d.getDay() + 6) % 7) - back * 7); return d }
const unordered = (jql: string) => jql.replace(/\s+ORDER\s+BY\s+.*$/i, '').trim()
/** Unbalanced brackets would let the scope escape its own group and change the meaning of the whole search. */
const balanced = (q: string) => { let d = 0; for (const c of q.replace(/"[^"]*"/g, '')) { if (c === '(') d++; if (c === ')' && --d < 0) return false } return d === 0 }
const scoped = (scope: string, rest: string) => (scope ? `(${scope}) AND ${rest}` : rest)

/** Finished issues by resolution date; a server without that field (or a workflow that sets none) is asked by last update. */
async function done(scope: string, from: string, to: string) {
  const q = (field: string) => searchIssues({ jql: scoped(scope, `statusCategory = Done AND ${field} >= "${from}"${to ? ` AND ${field} < "${to}"` : ''} ORDER BY updated DESC`), limit: 100 })
  try { const r = await q('resolved'); return r.length ? r : await q('updated') } catch (e) { if ((e as Failure).status !== 422) throw e; return q('updated') }
}

export function Week({ team }: { team: Team }) {
  const st = useJiraStatus()
  const [back, setBack] = useState(0)
  const boards = useLoad('week-boards' + team.id, async () => { const all = await teamBoards(team.id); return { all, local: await localCards(all) } })
  const runs = useLoad('week-runs' + team.id, () => teamRuns(team.id))
  useReloadOn(['card.changed', 'card.deleted', 'board.changed'], boards.reload)
  useReloadOn(['run.updated'], runs.reload)
  // Which Jira issues are the team's: the searches behind its Jira boards, unless someone set it here.
  const storeKey = 'muster.work.scope.' + team.id
  const [own, setOwn] = useState(() => localStorage.getItem(storeKey))
  const searches = (boards.data?.all ?? []).filter((b) => b.kind === 'jira' && b.jql).map((b) => unordered(b.jql))
  const fromBoards = searches.length > 1 ? searches.map((s) => `(${s})`).join(' OR ') : searches[0] ?? ''
  const scope = own ?? fromBoards
  const start = weekStart(back), end = new Date(start); end.setDate(end.getDate() + 7)
  const jiraKey = st?.linked && boards.data ? `${scope}|${isoDay(start)}` : null
  const jira = useLoad(jiraKey, async () => {
    const [working, completed, planned] = await Promise.all([
      searchIssues({ jql: scoped(scope, 'statusCategory = "In Progress" ORDER BY priority DESC, updated DESC'), limit: 100 }),
      done(scope, isoDay(start), back ? isoDay(end) : ''),
      searchIssues({ jql: scoped(scope, 'statusCategory = "To Do" ORDER BY priority DESC, duedate ASC'), limit: 25 }),
    ])
    // The columns go into a status report, so each issue is checked, not just trusted to the query.
    const only = (l: JiraIssue[], c: JiraIssue['statusCategory']) => l.filter((i) => i.statusCategory === c)
    return { working: only(working, 'in_progress'), completed: only(completed, 'done'), planned: only(planned, 'todo') }
  })
  useStore((s) => s.users)
  const name = (id: ID | null) => { if (!id) return ''; const u = useStore.getState().users[id]; if (!u) { need([id]); return '' } return displayName(u) }

  const issue = (i: JiraIssue): Item => ({ id: i.key, key: i.key, title: i.summary, who: i.assigneeDisplay, note: i.dueDate && i.statusCategory !== 'done' ? `${i.status}, due ${shortDay(i.dueDate)}` : i.status, issue: true })
  const card = (b: Board, c: Card): Item => ({ id: c.id, key: c.jiraKey ?? undefined, title: c.title, who: name(c.assigneeId), note: `${b.columns.find((x) => x.id === c.columnId)?.name ?? ''} on ${b.name}${c.dueOn && !c.doneAt ? ', due ' + shortDay(c.dueOn) : ''}`, href: `/work/boards/${b.id}?card=${c.id}` })
  const run = (r: Run): Item => ({ id: r.id, title: r.name, who: name(r.ownerId), note: r.taskCounts.total ? `Run, ${r.taskCounts.done} of ${r.taskCounts.total} tasks done` : 'Run', href: '/work/runs/' + r.id })
  const inWeek = (t: string | null) => !!t && new Date(t) >= start && new Date(t) < end
  // Cards of Jira boards are the issues themselves, which the Jira lists already hold.
  const local = (boards.data?.local ?? []).flatMap((b) => b.cards.map((c) => ({ b: b.board, c })))
  const items: Record<Section, Item[]> = {
    working: [...(jira.data?.working ?? []).map(issue), ...local.filter(({ b, c }) => !c.doneAt && b.columns.findIndex((x) => x.id === c.columnId) > 0).map(({ b, c }) => card(b, c)), ...(runs.data ?? []).filter((r) => r.status === 'active').map(run)],
    completed: [...(jira.data?.completed ?? []).map(issue), ...local.filter(({ c }) => inWeek(c.doneAt)).map(({ b, c }) => card(b, c)), ...(runs.data ?? []).filter((r) => inWeek(r.finishedAt)).map(run)],
    planned: [...(jira.data?.planned ?? []).map(issue), ...local.filter(({ b, c }) => !c.doneAt && b.columns.findIndex((x) => x.id === c.columnId) === 0).map(({ b, c }) => card(b, c))],
  }
  const loading = boards.data === undefined || runs.data === undefined || (!!jiraKey && jira.data === undefined && !jira.error)
  const heading = `${team.name}, week of ${start.toLocaleDateString([], { month: 'long', day: 'numeric', year: 'numeric' })}`
  const title = (s: Section) => (s === 'completed' && back ? 'Completed that week' : TITLES[s])
  const markdown = () => [`# ${heading}`, ...(Object.keys(TITLES) as Section[]).flatMap((s) => ['', `## ${title(s)}`, ...(items[s].length ? items[s].map((i) => `- ${i.key ? i.key + ' ' : ''}${i.title}${i.who || i.note ? ` (${[i.who, i.note].filter(Boolean).join(', ')})` : ''}`) : ['- Nothing'])])].join('\n') + '\n'

  return <div className="wk-week">
    <div className="wk-weekhead">
      <h2>{heading}</h2>
      <span className="row wk-noprint">
        <div className="wk-filters" role="group" aria-label="Which week">{['This week', 'Last week'].map((l, n) => <button key={l} type="button" className="wk-filter" aria-pressed={back === n} onClick={() => setBack(n)}>{l}</button>)}</div>
        <Button small onClick={() => void copy(markdown(), 'Copied as Markdown')} disabled={loading}><Copy size={14} aria-hidden />Copy as Markdown</Button>
        <Button small onClick={() => print()} disabled={loading}><Printer size={14} aria-hidden />Print</Button>
      </span>
    </div>
    {st?.configured && !st.linked && <p className="wk-noprint">Jira issues are missing from this page. <LinkJira /></p>}
    {st?.linked && <form className="wk-scope wk-noprint" onSubmit={(e) => { e.preventDefault(); const v = (new FormData(e.currentTarget).get('scope') as string).trim(); if (!balanced(v)) { toast('The search has an unmatched bracket. Fix it and apply again.', { error: true }); return } if (v === fromBoards) { localStorage.removeItem(storeKey); setOwn(null) } else { localStorage.setItem(storeKey, v); setOwn(v) } }}>
      <label htmlFor="wk-scope">Jira issues in</label><Input id="wk-scope" name="scope" key={scope} className="mono" defaultValue={scope} placeholder="Everything I can see. Narrow it with JQL, such as project = PLAT" /><Button type="submit" small>Apply</Button>
      {own !== null && fromBoards && <Button small kind="quiet" onClick={() => { localStorage.removeItem(storeKey); setOwn(null) }}>Use the boards' search</Button>}
    </form>}
    {([jira, boards, runs] as Loaded<unknown>[]).map((q, n) => q.error && <ErrorBox key={n} error={q.error} retry={q.reload} />)}
    {loading ? <Skeleton lines={8} /> : <div className="wk-weekcols">{(Object.keys(TITLES) as Section[]).map((s) => <section key={s} aria-labelledby={'wk-' + s}>
      <h3 id={'wk-' + s}>{title(s)} <span className="muted num">{items[s].length}</span></h3>
      {items[s].length ? <ul>{items[s].map((i) => <li key={i.id}>
        <div>{i.issue ? <button type="button" className="wk-textbtn" onClick={() => openPanel({ kind: 'jira', key: i.key! })}><span className="wk-key">{i.key}</span> {i.title}</button> : <Link href={i.href!}>{i.key && <span className="wk-key">{i.key} </span>}{i.title}</Link>}</div>
        <div className="muted small wk-weekmeta">{i.who && <span>{i.who}</span>}<span>{i.note}</span></div>
      </li>)}</ul> : <p className="muted">{s === 'working' ? 'Nothing is in progress.' : s === 'completed' ? (back ? 'Nothing was finished that week.' : 'Nothing is finished yet.') : 'Nothing is waiting to start.'}</p>}
    </section>)}</div>}
  </div>
}
