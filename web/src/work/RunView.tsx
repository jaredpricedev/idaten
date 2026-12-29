// A run: status, checklists, updates, timeline, retrospective. The full page, the side panel and the card share parts.
import { ArrowDown, ArrowUp, Check, ChevronLeft, Copy, MoreHorizontal, Play, Plus, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useLocation } from 'wouter'
import { api } from '@/api/client'
import type { ID, Run, RunDetail, RunTask } from '@/api/types'
import { Confirm } from './UpgradeRun'
import { stepName } from './upgrades'
import './upgrades.css'
import { openPanel } from '@/state/panel'
import { on } from '@/state/socket'
import { displayName, need, useStore } from '@/state/store'
import { Markdown } from '@/lib/markdown'
import { ago, full, stamp } from '@/lib/time'
import { Button, Empty, Flag, IconButton, Input, Menu, Pill, Select, TextArea, ask, cx, toast } from '@/ui'
import { Loading, Person, copy, errText, failed, toLocalInput, useLoad, useNow, useReloadOn, type Loaded } from './common'
import { runDetail, teamRuns } from './data'
import { patchTask, setTaskState } from './runs'
import { OpenInJira } from './JiraControls'
import { useJiraStatus } from './jira'

export function useRun(id: ID): Loaded<RunDetail> {
  const q = useLoad(id, () => runDetail(id))
  const up = useRef<ID | undefined>(undefined); up.current = q.data?.upgrade?.id
  useEffect(() => {
    const a = on('run.updated', (d: { run: Run }) => { if (d.run.id === id) { q.set((o) => ({ ...o, ...d.run })); void q.reload() } }) // the timeline changed too
    const b = on('run.task', (d: { runId: ID; task: RunTask }) => { if (d.runId === id) q.set((o) => ({ ...o, tasks: o.tasks.some((t) => t.id === d.task.id) ? o.tasks.map((t) => (t.id === d.task.id ? d.task : t)) : [...o.tasks, d.task] })) })
    const c = on('upgrade.changed', (d: { upgradeId: ID | null }) => { if (d.upgradeId && d.upgradeId === up.current) void q.reload() })
    return () => { a(); b(); c() }
  }, [id, q.set, q.reload])
  useEffect(() => { if (q.data) need([q.data.ownerId, ...q.data.tasks.map((t) => t.assigneeId), ...q.data.timeline.map((e) => e.actorId)]) }, [q.data])
  return q
}

export function Runs({ teamId }: { teamId: ID }) {
  const [status, setStatus] = useState<'active' | 'finished'>('active')
  const q = useLoad(teamId + status, () => teamRuns(teamId, status))
  useReloadOn(['run.updated'], q.reload)
  const [, go] = useLocation()
  useEffect(() => need((q.data ?? []).map((r) => r.ownerId)), [q.data])
  return <div className="wk-list">
    <div className="wk-filters" role="group" aria-label="Which runs">{(['active', 'finished'] as const).map((s) => <button key={s} type="button" className="wk-filter" aria-pressed={s === status} onClick={() => setStatus(s)}>{s === 'active' ? 'Active' : 'Finished'}</button>)}</div>
    <Loading q={q}>{(list) => !list.length ? <Empty title={status === 'active' ? 'Nothing is running' : 'No finished runs'} action={<Button kind="primary" onClick={() => go('/work/playbooks')}>Start from a playbook</Button>}>A run is one time through a playbook.</Empty>
      : <ul className="wk-plainlist">{list.map((r) => <li key={r.id} className="wk-row">
        <Link className="wk-rowmain" href={'/work/runs/' + r.id}><strong className="truncate">{r.name}</strong>{r.severity && <Pill>{r.severity}</Pill>}</Link>
        <span className="wk-rowend"><Progress counts={r.taskCounts} /><Person id={r.ownerId} teamId={teamId} />{r.status === 'active' ? <UpdateDue run={r} /> : r.finishedAt && <span className="muted">finished {stamp(r.finishedAt)}</span>}</span>
      </li>)}</ul>}</Loading>
  </div>
}

export function Progress({ counts }: { counts: Run['taskCounts'] }) {
  if (!counts.total) return <span className="muted">No tasks</span>
  return <span className="wk-progress"><progress max={counts.total || 1} value={counts.done} aria-label={`${counts.done} of ${counts.total} tasks done`} /><span className="num muted">{counts.done}/{counts.total}</span>{counts.overdue > 0 && <span className="wk-bad num">{counts.overdue} overdue</span>}</span>
}
function UpdateDue({ run }: { run: Run }) {
  const now = useNow(15000); const mine = useStore((s) => s.me?.id === run.ownerId)
  if (!run.nextUpdateAt) return null
  const late = +new Date(run.nextUpdateAt) < now
  return <span className={cx('wk-due', late && 'late')} title={full(run.nextUpdateAt)}>{late && mine && <Flag label="Update overdue" />}Update {late ? 'was due' : 'due'} {ago(run.nextUpdateAt)}</span>
}

function useActions(run: RunDetail, q: Loaded<RunDetail>) {
  const patch = async (p: Partial<Pick<Run, 'name' | 'summary' | 'ownerId' | 'severity' | 'retrospective' | 'updateEveryMinutes'>>) => {
    const old = q.data!; q.set((o) => ({ ...o, ...p }))
    try { await api.patch('/runs/' + run.id, p); await q.reload() } catch (e) { q.set(old); failed(e); throw e }
  }
  const finish = async () => {
    const open = run.taskCounts.total - run.taskCounts.done
    if (!await ask({ title: 'Finish this run?', body: open ? `${open} ${open === 1 ? 'task is' : 'tasks are'} not done. You can restore the run later.` : 'You can restore it later.', action: 'Finish run' })) return
    try { await api.post(`/runs/${run.id}/finish`); await q.reload() } catch (e) { failed(e) }
  }
  const restore = async () => { try { await api.post(`/runs/${run.id}/restore`); await q.reload() } catch (e) { failed(e) } }
  return { patch, finish, restore }
}

export function RunPage({ runId }: { runId: ID }) {
  const q = useRun(runId)
  return <Loading q={q}>{(run) => <Full run={run} q={q} />}</Loading>
}

function Full({ run, q }: { run: RunDetail; q: Loaded<RunDetail> }) {
  const { patch, finish, restore } = useActions(run, q)
  const [, go] = useLocation()
  const [name, setName] = useState<string | null>(null)
  const jira = useJiraStatus()
  const done = run.status === 'finished'
  return <div className="wk-run">
    <Link href="/work/runs" className="wk-back"><ChevronLeft size={16} aria-hidden />Runs</Link>
    <div className="wk-runhead">
      {name === null ? <h2><button type="button" className="wk-titlebtn" title="Rename" onClick={() => setName(run.name)}>{run.name}</button></h2>
        : <Input autoFocus aria-label="Run name" value={name} onChange={(e) => setName(e.target.value)} onBlur={() => { const n = name.trim(); setName(null); if (n && n !== run.name) void patch({ name: n }).catch(() => {}) }} onKeyDown={(e) => { if (e.key === 'Enter') e.currentTarget.blur(); if (e.key === 'Escape') setName(null) }} />}
      <span className="row">{run.channelId && <Button small onClick={() => { go('/c/' + run.channelId); openPanel({ kind: 'run', runId: run.id }) }}>Open channel</Button>}
        {done ? <Button small onClick={restore}>Restore</Button> : <Button small kind="primary" onClick={finish}><Check size={14} aria-hidden />Finish run</Button>}</span>
    </div>
    <dl className="wk-facts wk-facts-wide">
      <dt>Status</dt><dd>{done ? <>Finished {run.finishedAt && stamp(run.finishedAt)}</> : 'Active'}, started {stamp(run.startedAt)}</dd>
      <dt>Owner</dt><dd><Person id={run.ownerId} teamId={run.teamId} label="Owner" onPick={done ? undefined : (ownerId) => void patch({ ownerId }).catch(() => {})} /></dd>
      {(run.severities.length > 0 || run.severity) && <><dt>Severity</dt><dd>{done ? run.severity : <Select aria-label="Severity" value={run.severity} onChange={(e) => void patch({ severity: e.target.value }).catch(() => {})}>{[...new Set([...run.severities, run.severity].filter(Boolean))].map((s) => <option key={s}>{s}</option>)}</Select>}</dd></>}
      <dt>Progress</dt><dd><Progress counts={run.taskCounts} /></dd>
      {run.upgrade && <><dt>Upgrade</dt><dd><ForUpgrade run={run} /></dd></>}
      {run.jiraKey && <><dt>Jira</dt><dd><button type="button" className="wk-key" onClick={() => openPanel({ kind: 'jira', key: run.jiraKey! })}>{run.jiraKey}</button> {jira?.url && <OpenInJira url={`${jira.url}/browse/${run.jiraKey}`} />}</dd></>}
    </dl>
    <MarkAfter run={run} q={q} />
    <Summary run={run} save={(summary) => patch({ summary })} />
    <div className="wk-runcols">
      <div className="col wk-sect">
        <Checklists run={run} q={q} />
      </div>
      <div className="col wk-sect">
        {!done && <section><h3>Status update</h3><Update run={run} q={q} patch={patch} /></section>}
        <Retro run={run} save={(retrospective) => patch({ retrospective })} />
        <Timeline run={run} q={q} />
      </div>
    </div>
  </div>
}

function ForUpgrade({ run }: { run: RunDetail }) {
  const u = run.upgrade!
  return <Link href={'/work/upgrades/' + u.id} onClick={() => openPanel(null)}>{u.app} {u.version}, step {u.label}</Link>
}
function MarkAfter({ run, q }: { run: RunDetail; q: Loaded<RunDetail> }) {
  const [busy, setBusy] = useState(false); const u = run.upgrade
  if (!u?.offer) return null
  const confirm = async () => { setBusy(true); try { await api.post(`/upgrades/${u.id}/events`, { action: 'done', step: u.stepId, run: run.id }); toast(`Marked ${stepName(u.label, u.stepId)} done.`) } catch (e) { failed(e) } finally { setBusy(false); await q.reload() } }
  return <Confirm label={stepName(u.label, u.stepId)} open={run.taskCounts.total - run.taskCounts.done} busy={busy} confirm={() => void confirm()} />
}

function Summary({ run, save }: { run: RunDetail; save: (s: string) => Promise<void> }) {
  const [draft, set] = useState<string | null>(null)
  if (draft === null) return <div className="wk-editable">{run.summary ? <Markdown text={run.summary} /> : <span className="muted">No summary.</span>}<button type="button" className="wk-edit" onClick={() => set(run.summary)} aria-label="Edit summary">Edit</button></div>
  return <div className="col wk-gap"><TextArea aria-label="Summary" rows={3} autoFocus value={draft} onChange={(e) => set(e.target.value)} />
    <div className="row"><Button small kind="primary" onClick={() => void save(draft).then(() => set(null), () => {})}>Save</Button><Button small onClick={() => set(null)}>Cancel</Button></div></div>
}

function Update({ run, q, patch }: { run: RunDetail; q: Loaded<RunDetail>; patch?: (p: { updateEveryMinutes: number | null }) => Promise<void> }) {
  const [text, setText] = useState(''); const [next, setNext] = useState<string>(''); const [busy, setBusy] = useState(false); const [error, setError] = useState('')
  const post = async () => {
    if (!text.trim() || busy) return
    setBusy(true); setError('')
    try { await api.post(`/runs/${run.id}/updates`, { text, nextInMinutes: next === '' ? undefined : Number(next) }); setText(''); setNext(''); await q.reload(); toast('Update posted') } catch (e) { setError(errText(e)) } finally { setBusy(false) }
  }
  const every = run.updateEveryMinutes
  return <form className="col wk-gap" onSubmit={(e) => { e.preventDefault(); void post() }}>
    <UpdateDue run={run} />
    <TextArea aria-label="Status update" placeholder="What changed, what happens next" rows={3} value={text} onChange={(e) => setText(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void post() } }} />
    {error && <p className="wk-bad" role="alert">{error}</p>}
    <div className="row wk-wrap"><Button type="submit" small kind="primary" busy={busy} disabled={!text.trim()}>Post update</Button>
      <label className="row small">Next due<Select value={next} onChange={(e) => setNext(e.target.value)}><option value="">{every ? `in ${every} min` : 'no timer'}</option>{[15, 30, 60, 120, 240, 1440].filter((n) => n !== every).map((n) => <option key={n} value={n}>in {n < 60 ? n + ' min' : n / 60 + ' h'}</option>)}{every ? <option value="0">no timer</option> : null}</Select></label>
      {patch && every ? <Button small kind="quiet" onClick={() => void patch({ updateEveryMinutes: null }).catch(() => {})}>Stop reminders</Button> : null}</div>
  </form>
}

export function Checklists({ run, q, compact }: { run: RunDetail; q: Loaded<RunDetail>; compact?: boolean }) {
  const names = [...new Set([...run.tasks].sort((a, b) => a.position - b.position).map((t) => t.checklist))]
  const [adding, setAdding] = useState<string | null>(null); const [title, setTitle] = useState('')
  const done = run.status === 'finished'
  const add = async (checklist: string) => {
    if (!title.trim()) return setAdding(null)
    try { await api.post(`/runs/${run.id}/tasks`, { checklist, title: title.trim() }); setTitle(''); await q.reload() } catch (e) { failed(e) }
  }
  const change = async (t: RunTask, p: Parameters<typeof patchTask>[1]) => {
    const old = q.data!; q.set((o) => ({ ...o, tasks: o.tasks.map((x) => (x.id === t.id ? { ...x, ...p } : x)) }))
    try { await patchTask(t.id, p); await q.reload() } catch (e) { q.set(old); failed(e) }
  }
  return <>{(names.length ? names : ['Tasks']).map((name) => {
    const tasks = run.tasks.filter((t) => t.checklist === name).sort((a, b) => a.position - b.position)
    const closed = tasks.filter((t) => t.state === 'done' || t.state === 'skipped').length
    return <section key={name} aria-label={name}>
      <h3>{name} <span className="muted num">{closed}/{tasks.length}</span></h3>
      <ol className="wk-tasks">{tasks.map((t, i) => <TaskItem key={t.id} task={t} run={run} compact={compact} change={(p) => change(t, p)}
        reorder={async (d) => { const o = tasks[i + d]; if (!o) return; try { await patchTask(t.id, { position: o.position }); await q.reload() } catch (e) { failed(e) } }} first={i === 0} last={i === tasks.length - 1}
        remove={async () => { if (!await ask({ title: 'Delete this task?', body: t.title, action: 'Delete task', danger: true })) return; try { await api.del('/run-tasks/' + t.id); await q.reload() } catch (e) { failed(e) } }} />)}</ol>
      {!done && (adding === name ? <form onSubmit={(e) => { e.preventDefault(); void add(name) }}><Input autoFocus aria-label={'New task in ' + name} placeholder="Title, then Enter" value={title} onChange={(e) => setTitle(e.target.value)} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); setAdding(null) } }} onBlur={() => !title.trim() && setAdding(null)} /></form>
        : <Button kind="quiet" small onClick={() => { setAdding(name); setTitle('') }}><Plus size={14} aria-hidden />Add task</Button>)}
    </section>
  })}</>
}

function TaskItem({ task: t, run, change, reorder, remove, first, last, compact }: { task: RunTask; run: RunDetail; change: (p: Parameters<typeof patchTask>[1]) => Promise<void>; reorder: (d: number) => void; remove: () => void; first: boolean; last: boolean; compact?: boolean }) {
  const done = t.state === 'done' || t.state === 'skipped'; const locked = run.status === 'finished'
  const mine = useStore((s) => s.me?.id === t.assigneeId)
  const late = !done && !locked && !!t.dueAt && +new Date(t.dueAt) < Date.now()
  const [out, setOut] = useState(''); const [running, setRunning] = useState(false); const [editDue, setEditDue] = useState(false)
  const runIt = async () => {
    setRunning(true); setOut('')
    try {
      const r = await api.post<{ ephemeral?: string; open?: string }>(`/channels/${run.channelId}/commands`, { text: t.command })
      setOut(r?.ephemeral ?? 'Sent to the channel.')
    } catch (e) { setOut(errText(e)) } finally { setRunning(false) }
  }
  return <li className={cx('wk-task', done && 'done', late && mine && 'needs')}>
    <input type="checkbox" checked={t.state === 'done'} disabled={locked} aria-label={(t.state === 'done' ? 'Reopen: ' : 'Mark done: ') + t.title} onChange={(e) => void change({ state: e.target.checked ? 'done' : 'open' })} />
    <div className="grow">
      <div className="wk-taskline"><span className="wk-tasktitle">{t.title}</span>
        {t.state === 'in_progress' && <Pill tone="in_progress">In progress</Pill>}{t.state === 'skipped' && <Pill>Skipped</Pill>}
        {!locked && <Menu align="end" trigger={<button type="button" className="icon-btn sm" aria-label={'Actions for ' + t.title}><MoreHorizontal size={14} /></button>} items={[
          { label: 'In progress', checked: t.state === 'in_progress', onSelect: () => void change({ state: 'in_progress' }) }, { label: 'Skip', checked: t.state === 'skipped', onSelect: () => void change({ state: 'skipped' }) }, { label: 'Open', checked: t.state === 'open', onSelect: () => void change({ state: 'open' }) },
          'sep', { label: t.dueAt ? 'Change due time' : 'Set due time', onSelect: () => setEditDue(true) }, { label: 'Move up', icon: <ArrowUp size={14} />, disabled: first, onSelect: () => reorder(-1) }, { label: 'Move down', icon: <ArrowDown size={14} />, disabled: last, onSelect: () => reorder(1) },
          'sep', { label: 'Delete task', danger: true, onSelect: remove }]} />}
      </div>
      {t.description && !compact && <Markdown text={t.description} className="wk-taskdesc" />}
      {t.command && <div className="wk-command"><code>{t.command}</code><IconButton small label="Copy command" onClick={() => void copy(t.command, 'Command copied')}><Copy size={14} /></IconButton>
        {t.command.startsWith('/') && !locked && <Button small busy={running} onClick={runIt}><Play size={12} aria-hidden />Run</Button>}</div>}
      {out && <div className="wk-note" role="status">{out}</div>}
      <div className="wk-taskmeta">
        {(t.assigneeId || !t.changedBy || (t.state !== 'done' && t.state !== 'skipped')) && <Person id={t.assigneeId} teamId={run.teamId} onPick={locked ? undefined : (assigneeId) => void change({ assigneeId })} />}
        {editDue ? <span className="row"><input type="datetime-local" autoFocus className="input wk-date" aria-label={'Due time of ' + t.title} defaultValue={toLocalInput(t.dueAt)} onKeyDown={(e) => { if (e.key === 'Enter') e.currentTarget.blur(); if (e.key === 'Escape') { e.stopPropagation(); setEditDue(false) } }} onBlur={(e) => { setEditDue(false); const v = e.target.value ? new Date(e.target.value).toISOString() : null; if (v !== t.dueAt) void change({ dueAt: v }) }} /></span>
          : t.dueAt && !done && <button type="button" className={cx('wk-chip wk-due', late && 'late')} disabled={locked} onClick={() => setEditDue(true)} title={full(t.dueAt)}>{late && mine && <Flag label="Overdue" />}{late ? 'Overdue, due' : 'Due'} {ago(t.dueAt)}</button>}
        {t.state !== 'open' && t.changedBy && t.changedAt && <By id={t.changedBy} at={t.changedAt} />}
      </div>
    </div>
  </li>
}
function By({ id, at }: { id: ID; at: string }) { const u = useStore((s) => s.users[id]); useEffect(() => need([id]), [id]); return <span className="muted small">{displayName(u)}, {stamp(at)}</span> }

function Retro({ run, save }: { run: RunDetail; save: (s: string) => Promise<void> }) {
  const done = run.status === 'finished'
  const [draft, set] = useState<string | null>(null)
  if (!done && !run.retrospective) return null
  const value = draft ?? run.retrospective
  return <section><h3>Retrospective</h3>
    {draft === null ? <div className="col wk-gap">{run.retrospective ? <Markdown text={run.retrospective} /> : <p className="muted">Not written yet.</p>}<div><Button small onClick={() => set(run.retrospective)}>{run.retrospective ? 'Edit retrospective' : 'Write it'}</Button></div></div>
      : <div className="col wk-gap"><TextArea aria-label="Retrospective" rows={10} autoFocus value={value} onChange={(e) => set(e.target.value)} />
        <div className="row"><Button small kind="primary" onClick={() => void save(value).then(() => set(null), () => {})}>Save</Button><Button small onClick={() => set(null)}>Cancel</Button></div></div>}
  </section>
}

function Timeline({ run, q }: { run: RunDetail; q: Loaded<RunDetail> }) {
  const [note, setNote] = useState('')
  const users = useStore((s) => s.users)
  const add = async () => { if (!note.trim()) return; try { await api.post(`/runs/${run.id}/timeline`, { text: note.trim() }); setNote(''); await q.reload() } catch (e) { failed(e) } }
  return <section><h3>Timeline</h3>
    <form onSubmit={(e) => { e.preventDefault(); void add() }}><Input aria-label="Add a note to the timeline" placeholder="Add a note, then Enter" value={note} onChange={(e) => setNote(e.target.value)} /></form>
    <ol className="wk-timeline">{[...run.timeline].reverse().map((e) => <li key={e.id}>
      <time dateTime={e.at} title={full(e.at)} className="muted num">{stamp(e.at)}</time>
      <div>{e.actorId && <strong>{displayName(users[e.actorId])} </strong>}{e.kind === 'update' ? <><span className="muted">posted an update</span><Markdown text={e.text} /></> : e.kind === 'message' ? <Link href={'/m/' + e.messageId}>added a message</Link> : <span>{e.kind === 'note' ? e.text : e.text.charAt(0).toLowerCase() + e.text.slice(1)}</span>}</div>
    </li>)}</ol>
  </section>
}

/** Beside the run's channel. */
export function RunPanel({ runId }: { runId: ID }) {
  const q = useRun(runId)
  return <div className="wk-panel">
    <header className="view-head"><h2 className="grow truncate">{q.data?.name ?? 'Run'}</h2><Link href={'/work/runs/' + runId} onClick={() => openPanel(null)} className="small">Full page</Link><IconButton label="Close" onClick={() => openPanel(null)}><X size={18} /></IconButton></header>
    <div className="view-body scroll wk-panel-body"><Loading q={q}>{(run) => <Compact run={run} q={q} />}</Loading></div>
  </div>
}
function Compact({ run, q }: { run: RunDetail; q: Loaded<RunDetail> }) {
  const { finish, restore } = useActions(run, q)
  return <>
    <div className="row wk-wrap">{run.severity && <Pill>{run.severity}</Pill>}<Progress counts={run.taskCounts} /><Person id={run.ownerId} teamId={run.teamId} /></div>
    {run.upgrade && <div className="small">Upgrade: <ForUpgrade run={run} /></div>}
    <MarkAfter run={run} q={q} />
    {run.status === 'active' ? <Update run={run} q={q} /> : <p className="muted">Finished {run.finishedAt && stamp(run.finishedAt)}</p>}
    <Checklists run={run} q={q} compact />
    <div>{run.status === 'finished' ? <Button small onClick={restore}>Restore run</Button> : <Button small onClick={finish}>Finish run</Button>}</div>
  </>
}

export function RunCard({ runId }: { runId: ID }) {
  const q = useLoad(runId, () => runDetail(runId))
  useReloadOn(['run.updated'], q.reload, (d) => d.run.id === runId)
  useReloadOn(['run.task'], q.reload, (d) => d.runId === runId)
  useEffect(() => need([q.data?.ownerId]), [q.data?.ownerId])
  const r = q.data
  if (!r) return q.error && q.error.status !== 404 && q.error.status !== 403 ? <div className="wk-note">{q.error.message} <Button small kind="quiet" onClick={q.reload}>Try again</Button></div> : null
  return <div className="wk-card" role="group" aria-label={'Run ' + r.name}>
    <div className="wk-card-head"><button type="button" className="wk-card-title" onClick={() => openPanel({ kind: 'run', runId })}><strong>{r.name}</strong></button>{r.severity && <Pill>{r.severity}</Pill>}<Pill tone={r.status === 'finished' ? 'done' : 'in_progress'}>{r.status === 'finished' ? 'Finished' : 'Active'}</Pill></div>
    <div className="wk-card-meta"><Progress counts={r.taskCounts} /><Person id={r.ownerId} teamId={r.teamId} />{r.status === 'active' && <UpdateDue run={r} />}<Button small onClick={() => openPanel({ kind: 'run', runId })}>Open run</Button></div>
  </div>
}
