// Everything with my name on it, in one dense list.
import { Trash2 } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useLocation } from 'wouter'
import { useShallow } from 'zustand/react/shallow'
import type { CatchUpItem, JiraIssue, MyWork as Mine, RunTask } from '@/api/types'
import { api } from '@/api/client'
import { openPanel } from '@/state/panel'
import { refreshCatchUp, useStore } from '@/state/store'
import { full, stamp } from '@/lib/time'
import { Button, Empty, IconButton, Skeleton } from '@/ui'
import { ErrorBox, Loading, overdue, shortDay, useLoad, useReloadOn } from './common'
import { removeFilter, useFilters, type Filter } from './filters'
import { AssigneeControl, LinkJira, PriorityControl, StatusControl, TypeIcon } from './JiraControls'
import { searchIssues, useJira, useJiraStatus } from './jira'
import { setTaskState } from './runs'

const MINE: Filter = { id: 'mine', name: 'Assigned to me', jql: 'assignee = currentUser() AND statusCategory != Done ORDER BY priority DESC, updated DESC' }

export function MyWork() {
  const st = useJiraStatus()
  const saved = useFilters(); const [pick, setPick] = useState('mine')
  const filter = [MINE, ...saved].find((f) => f.id === pick) ?? MINE
  const issues = useLoad(st?.linked ? filter.jql : null, () => searchIssues({ jql: filter.jql, limit: 100 }))
  const mine = useLoad('mine', () => api.get<Mine>('/me/work'))
  useReloadOn(['card.changed', 'card.deleted', 'board.changed', 'run.task', 'run.updated'], mine.reload)
  // Upgrade steps come from Catch up, which the store keeps current.
  const waiting = useStore((s) => s.catchUp); const steps = waiting?.items.filter((i): i is Step => i.type === 'upgrade') ?? []
  useEffect(() => { if (!waiting) void refreshCatchUp().catch(() => {}) }, [waiting])
  const l = mine.data, none = !!l && !l.tasks.length && !l.cards.length && !steps.length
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
    {(!none || !!issues.data?.length) && <p className="wk-keys muted small"><kbd>j</kbd> <kbd>k</kbd> move, <kbd>Enter</kbd> open.</p>}
    {steps.length > 0 && <section aria-labelledby="wk-steps-h">
      <h2 id="wk-steps-h">Upgrade steps</h2>
      <ul>{steps.map((i) => <StepRow key={i.upgradeId + i.stepId} i={i} />)}</ul>
    </section>}
    <Loading q={mine} lines={4}>{(l) => <>
      {l.tasks.length > 0 && <section aria-labelledby="wk-tasks-h">
        <h2 id="wk-tasks-h">Run tasks</h2>
        <ul>{l.tasks.map((t) => <TaskRow key={t.task.id} task={t.task} runId={t.runId} runName={t.runName} done={mine.reload} />)}</ul>
      </section>}
      {l.cards.length > 0 && <section aria-labelledby="wk-cards-h">
        <h2 id="wk-cards-h">Board cards</h2>
        <ul>{l.cards.map(({ card, boardName, column }) => <CardRow key={card.id} href={`/work/boards/${card.boardId}?card=${card.id}`} title={card.title} where={column} board={boardName} due={card.dueOn} jiraKey={card.jiraKey} />)}</ul>
      </section>}
      {none && <Empty title="Nothing has your name on it">Run tasks, board cards and upgrade steps assigned to you are listed here.</Empty>}
    </>}</Loading>
    {st?.configured && <section aria-labelledby="wk-jira-h">
      <h2 id="wk-jira-h">Jira</h2>
      {!st.linked ? <div className="wk-none"><LinkJira text="Link your Jira account to see your issues" /></div>
        : <>
          <div className="wk-filters" role="group" aria-label="Which issues">{[MINE, ...saved].map((f) => <span key={f.id} className="wk-filterwrap"><button type="button" className="wk-filter" aria-pressed={f.id === filter.id} title={f.jql} onClick={() => setPick(f.id)}>{f.name}</button>
            {f.own && f.id === filter.id && <IconButton small label="Remove saved search" onClick={() => { removeFilter(f.id); setPick('mine') }}><Trash2 size={14} /></IconButton>}</span>)}</div>
          {issues.error ? <ErrorBox error={issues.error} retry={issues.reload} /> : issues.data ? <IssueGroups list={issues.data} empty={filter.id === 'mine' ? 'No open issues are assigned to you.' : 'No issues match this search.'} /> : issues.slow && <Skeleton lines={6} />}
        </>}
    </section>}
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
type Step = Extract<CatchUpItem, { type: 'upgrade' }>
function StepRow({ i }: { i: Step }) {
  const [, go] = useLocation()
  return <Row flagged>
    <button type="button" data-row className="wk-rowmain" onClick={() => go('/work/upgrades/' + i.upgradeId)}><span className="truncate"><b>{i.app}</b> {i.label}</span></button>
    <span className="wk-rowend"><span className="muted" title={full(i.at)}>waiting since {stamp(i.at)}</span></span>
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
