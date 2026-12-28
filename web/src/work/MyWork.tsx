// Everything with my name on it, in one dense list.
import { Trash2 } from 'lucide-react'
import { useRef, useState, type ReactNode } from 'react'
import { useLocation } from 'wouter'
import { useShallow } from 'zustand/react/shallow'
import type { JiraIssue, RunTask } from '@/api/types'
import { openPanel } from '@/state/panel'
import { useStore } from '@/state/store'
import { full, stamp } from '@/lib/time'
import { Button, IconButton, Skeleton } from '@/ui'
import { ErrorBox, Loading, overdue, shortDay, useLoad, useReloadOn, useTeam } from './common'
import { boardWithCards, runDetail, teamBoards, teamRuns } from './data'
import { removeFilter, useFilters, type Filter } from './filters'
import { AssigneeControl, LinkJira, PriorityControl, StatusControl, TypeIcon } from './JiraControls'
import { searchIssues, useJira, useJiraStatus } from './jira'
import { setTaskState } from './runs'

const MINE: Filter = { id: 'mine', name: 'Assigned to me', jql: 'assignee = currentUser() AND statusCategory != Done ORDER BY priority DESC, updated DESC' }

export function MyWork() {
  const [, , teams] = useTeam(); const ids = teams.map((t) => t.id)
  const me = useStore((s) => s.me!.id)
  const st = useJiraStatus()
  const saved = useFilters(); const [pick, setPick] = useState('mine')
  const filter = [MINE, ...saved].find((f) => f.id === pick) ?? MINE
  const issues = useLoad(st?.linked ? filter.jql : null, () => searchIssues({ jql: filter.jql, limit: 100 }))
  const cards = useLoad('cards' + ids.join(), async () => {
    const boards = (await Promise.all(ids.map(teamBoards))).flat()
    const full = await Promise.all(boards.map((b) => boardWithCards(b.id)))
    return full.filter((b) => b.board.kind === 'local').flatMap((b) => b.cards.filter((c) => c.assigneeId === me && !c.doneAt).map((c) => ({ card: c, board: b.board })))
  })
  const tasks = useLoad('tasks' + ids.join(), async () => {
    const runs = (await Promise.all(ids.map((id) => teamRuns(id, 'active')))).flat()
    const full = await Promise.all(runs.map((r) => runDetail(r.id)))
    return full.flatMap((r) => r.tasks.filter((t) => t.assigneeId === me && (t.state === 'open' || t.state === 'in_progress')).map((task) => ({ task, run: r })))
  })
  useReloadOn(['card.changed', 'card.deleted', 'board.changed'], cards.reload)
  useReloadOn(['run.task', 'run.updated'], tasks.reload)
  const list = useRef<HTMLDivElement>(null)
  // One list: j and k (or arrows) walk every row, Enter opens it.
  const onKey = (e: React.KeyboardEvent) => {
    const t = e.target as HTMLElement
    if (!t.matches('[data-row]') || e.ctrlKey || e.metaKey || e.altKey) return
    const d = e.key === 'j' || e.key === 'ArrowDown' ? 1 : e.key === 'k' || e.key === 'ArrowUp' ? -1 : 0
    if (!d) return
    e.preventDefault()
    const rows = [...list.current!.querySelectorAll<HTMLElement>('[data-row]')]
    rows[Math.max(0, Math.min(rows.length - 1, rows.indexOf(t) + d))]?.focus()
  }
  return <div className="wk-list" ref={list} onKeyDown={onKey}>
    <p className="wk-keys muted small"><kbd>j</kbd> <kbd>k</kbd> move, <kbd>Enter</kbd> open.</p>
    <section aria-labelledby="wk-tasks-h">
      <h2 id="wk-tasks-h">Run tasks</h2>
      <Loading q={tasks} lines={2}>{(l) => l.length ? <ul>{l.sort((a, b) => (a.task.dueAt ?? '9').localeCompare(b.task.dueAt ?? '9')).map(({ task, run }) => <TaskRow key={task.id} task={task} runId={run.id} runName={run.name} done={tasks.reload} />)}</ul>
        : <p className="muted wk-none">No run tasks are waiting on you.</p>}</Loading>
    </section>
    <section aria-labelledby="wk-cards-h">
      <h2 id="wk-cards-h">Board cards</h2>
      <Loading q={cards} lines={2}>{(l) => l.length ? <ul>{l.sort((a, b) => (a.card.dueOn ?? '9').localeCompare(b.card.dueOn ?? '9')).map(({ card, board }) => <CardRow key={card.id} href={`/work/boards/${board.id}?card=${card.id}`} title={card.title} where={board.columns.find((c) => c.id === card.columnId)?.name ?? ''} board={board.name} due={card.dueOn} jiraKey={card.jiraKey} />)}</ul>
        : <p className="muted wk-none">No open cards are assigned to you.</p>}</Loading>
    </section>
    <section aria-labelledby="wk-jira-h">
      <h2 id="wk-jira-h">Jira</h2>
      {st && !st.configured ? <p className="muted wk-none">Jira is not set up on this server.</p>
        : st && !st.linked ? <div className="wk-none"><LinkJira text="Link your Jira account to see your issues" /></div>
        : <>
          <div className="wk-filters" role="group" aria-label="Which issues">{[MINE, ...saved].map((f) => <span key={f.id} className="wk-filterwrap"><button type="button" className="wk-filter" aria-pressed={f.id === filter.id} title={f.jql} onClick={() => setPick(f.id)}>{f.name}</button>
            {f.own && f.id === filter.id && <IconButton small label="Remove saved search" onClick={() => { removeFilter(f.id); setPick('mine') }}><Trash2 size={14} /></IconButton>}</span>)}</div>
          {issues.error ? <ErrorBox error={issues.error} retry={issues.reload} /> : issues.data ? <IssueGroups list={issues.data} empty={filter.id === 'mine' ? 'No open issues are assigned to you.' : 'No issues match this search.'} /> : issues.slow && <Skeleton lines={6} />}
        </>}
    </section>
  </div>
}

function IssueGroups({ list, empty }: { list: JiraIssue[]; empty: string }) {
  const [, go] = useLocation()
  const rows = useJira(useShallow((s) => list.map((i) => s.issues[i.key] ?? i)))
  const rank = { in_progress: 0, todo: 1, done: 2 }
  const groups = new Map<string, JiraIssue[]>()
  for (const i of [...rows].sort((a, b) => rank[a.statusCategory] - rank[b.statusCategory] || a.status.localeCompare(b.status))) groups.set(i.status, [...(groups.get(i.status) ?? []), i])
  if (!rows.length) return <div className="wk-none"><p className="muted">{empty}</p><Button small onClick={() => go('/work/jira')}>Search Jira</Button></div>
  return <>{[...groups].map(([status, l]) => <div key={status}><h3>{status} <span className="muted num">{l.length}</span></h3><ul>{l.map((i) => <li key={i.key} className="wk-row">
    <TypeIcon icon={i.typeIcon} type={i.type} />
    <button type="button" data-row className="wk-rowmain" onClick={() => openPanel({ kind: 'jira', key: i.key })}><span className="wk-key">{i.key}</span><span className="truncate">{i.summary}</span></button>
    <span className="wk-rowend">{i.dueDate && <Due day={i.dueDate} />}<PriorityControl issue={i} compact /><StatusControl issue={i} /><AssigneeControl issue={i} /></span>
  </li>)}</ul></div>)}</>
}

const Due = ({ day }: { day: string }) => <span className={'wk-due' + (overdue(day) ? ' late' : '')}>{overdue(day) ? 'Overdue ' : 'Due '}{shortDay(day)}</span>

function Row({ flagged, children }: { flagged: boolean; children: ReactNode }) { return <li className={'wk-row' + (flagged ? ' needs' : '')}>{children}</li> }
function CardRow({ href, title, where, board, due, jiraKey }: { href: string; title: string; where: string; board: string; due: string | null; jiraKey: string | null }) {
  const [, go] = useLocation()
  return <Row flagged={overdue(due)}>
    <button type="button" data-row className="wk-rowmain" onClick={() => go(href)}>{jiraKey && <span className="wk-key">{jiraKey}</span>}<span className="truncate">{title}</span></button>
    <span className="wk-rowend">{due && <Due day={due} />}<span className="muted">{where}</span><span className="muted truncate wk-wherename">{board}</span></span>
  </Row>
}
function TaskRow({ task, runId, runName, done }: { task: RunTask; runId: string; runName: string; done: () => Promise<void> }) {
  const [, go] = useLocation()
  const late = !!task.dueAt && new Date(task.dueAt) < new Date()
  return <Row flagged={late}>
    <input type="checkbox" aria-label={'Mark done: ' + task.title} checked={false} onChange={() => void setTaskState(task.id, 'done').then(done)} />
    <button type="button" data-row className="wk-rowmain" onClick={() => go('/work/runs/' + runId)}><span className="truncate">{task.title}</span></button>
    <span className="wk-rowend">{task.dueAt && <span className={'wk-due' + (late ? ' late' : '')} title={full(task.dueAt)}>{late ? 'Overdue ' : 'Due '}{stamp(task.dueAt)}</span>}<span className="muted truncate wk-wherename">{runName}</span></span>
  </Row>
}
