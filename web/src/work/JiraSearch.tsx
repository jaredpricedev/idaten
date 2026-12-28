// Jira search as a table you can work in: edit in place, select rows, change many at once.
import { Search, Star } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useSearch } from 'wouter'
import { useShallow } from 'zustand/react/shallow'
import type { JiraIssue, JiraIssueDetail } from '@/api/types'
import { openPanel, usePanel } from '@/state/panel'
import { stamp } from '@/lib/time'
import { Button, Empty, Input, toast } from '@/ui'
import { ErrorBox, Loading, Picker, errText, useLoad } from './common'
import { AssigneeControl, LinkJira, PriorityControl, StatusControl, TypeIcon, assigneeOptions } from './JiraControls'
import { fetchDetail, looksLikeJql, patchIssue, searchIssues, transitionIssue, useJira, useJiraStatus } from './jira'
import { TransitionDialog, type Ask } from './fields'
import { addFilter, useFilters } from './filters'

export function JiraSearch() {
  const st = useJiraStatus()
  const [, go] = useLocation(); const query = new URLSearchParams(useSearch()).get('q') ?? ''
  const [text, setText] = useState(query)
  useEffect(() => setText(query), [query])
  const jql = query || 'assignee = currentUser() AND statusCategory != Done ORDER BY updated DESC'
  const q = useLoad(st?.configured ? jql : null, () => searchIssues(looksLikeJql(jql) ? { jql, limit: 100 } : { q: jql, limit: 100 }))
  const filters = useFilters()
  const submit = () => { const t = text.trim(); if (t === query) void q.reload(); else go('/work/jira' + (t ? '?q=' + encodeURIComponent(t) : '')) }
  if (st && !st.configured) return <Empty title="Jira is not set up">An admin needs to point Muster at your Jira server.</Empty>
  return <div className="wk-wide">
    <form className="wk-searchbar" role="search" onSubmit={(e) => { e.preventDefault(); submit() }}>
      <Input aria-label="Search Jira with JQL or words" placeholder="JQL, or words to find" value={text} onChange={(e) => setText(e.target.value)} className={looksLikeJql(text) ? 'mono' : ''} />
      <Button type="submit" kind="primary"><Search size={14} aria-hidden />Search</Button>
      {query && <Button onClick={() => { addFilter(query); toast('Search saved. It is listed under My work.') }}><Star size={14} aria-hidden />Save</Button>}
    </form>
    {filters.length > 0 && <div className="wk-filters" role="group" aria-label="Saved searches">{filters.map((f) => <button key={f.id} type="button" className="wk-filter" aria-pressed={query === f.jql} onClick={() => go('/work/jira?q=' + encodeURIComponent(f.jql))}>{f.name}</button>)}</div>}
    {st && !st.linked ? <div className="wk-pad"><p>Link your Jira account to search.</p><LinkJira /></div>
      : <Loading q={q} lines={10}>{(list) => <IssueTable list={list} reload={q.reload} />}</Loading>}
  </div>
}

export function IssueTable({ list, reload }: { list: JiraIssue[]; reload: () => Promise<void> }) {
  const cache = useJira(useShallow((s) => list.map((i) => s.issues[i.key])))
  const rows = useMemo(() => list.map((i, n) => cache[n] ?? i), [list, cache])
  const [sel, setSel] = useState<Set<string>>(new Set()); const [at, setAt] = useState(0)
  const [open, setOpen] = useState<{ key: string; what: 's' | 'a' | 'p' } | null>(null)
  const [editing, setEditing] = useState<string | null>(null)
  const body = useRef<HTMLTableSectionElement>(null)
  const panel = usePanel((s) => s.panel)
  useEffect(() => setSel((s) => new Set([...s].filter((k) => list.some((i) => i.key === k)))), [list])
  const focus = (n: number) => { const i = Math.max(0, Math.min(rows.length - 1, n)); setAt(i); body.current?.querySelectorAll<HTMLElement>('tr')[i]?.focus() }
  const toggle = (k: string) => setSel((s) => { const n = new Set(s); if (!n.delete(k)) n.add(k); return n })
  const onKey = (e: React.KeyboardEvent, i: JiraIssue, n: number) => {
    if (e.target !== e.currentTarget || e.ctrlKey || e.metaKey || e.altKey) return
    if (e.key === 'j' || e.key === 'ArrowDown') focus(n + 1); else if (e.key === 'k' || e.key === 'ArrowUp') focus(n - 1)
    else if (e.key === 'x' || e.key === ' ') toggle(i.key); else if (e.key === 'Enter' || e.key === 'o') openPanel({ kind: 'jira', key: i.key })
    else if (e.key === 'e') setEditing(i.key); else if (e.key === 's' || e.key === 'a' || e.key === 'p') setOpen({ key: i.key, what: e.key }); else return
    e.preventDefault()
  }
  const control = (i: JiraIssue, what: 's' | 'a' | 'p') => ({ open: open?.key === i.key && open.what === what, onOpenChange: (o: boolean) => setOpen(o ? { key: i.key, what } : null) })
  if (!rows.length) return <Empty title="No issues match">Change the search, or check that your Jira account can see the project.</Empty>
  return <>
    <Bulk rows={rows.filter((r) => sel.has(r.key))} clear={() => setSel(new Set())} reload={reload} />
    <p className="wk-keys muted small">{rows.length} {rows.length === 1 ? 'issue' : 'issues'}. On a row: <kbd>j</kbd> <kbd>k</kbd> move, <kbd>x</kbd> select, <kbd>s</kbd> status, <kbd>a</kbd> assignee, <kbd>p</kbd> priority, <kbd>e</kbd> summary, <kbd>Enter</kbd> open.</p>
    <div className="wk-tablewrap"><table className="table wk-table">
      <thead><tr>
        <th className="c-check"><input type="checkbox" aria-label="Select all" checked={sel.size === rows.length} ref={(el) => { if (el) el.indeterminate = !!sel.size && sel.size < rows.length }} onChange={(e) => setSel(new Set(e.target.checked ? rows.map((r) => r.key) : []))} /></th>
        <th className="c-key">Key</th><th>Summary</th><th className="c-status">Status</th><th className="c-prio">Priority</th><th className="c-who">Assignee</th><th className="c-upd">Updated</th>
      </tr></thead>
      <tbody ref={body}>{rows.map((i, n) => <tr key={i.key} tabIndex={n === Math.min(at, rows.length - 1) ? 0 : -1} onFocus={(e) => { if (e.target === e.currentTarget) setAt(n) }} onKeyDown={(e) => onKey(e, i, n)} aria-selected={sel.has(i.key)} data-open={panel?.kind === 'jira' && panel.key === i.key || undefined}>
        <td className="c-check"><input type="checkbox" aria-label={'Select ' + i.key} checked={sel.has(i.key)} onChange={() => toggle(i.key)} /></td>
        <td className="c-key"><TypeIcon icon={i.typeIcon} type={i.type} /> <button type="button" className="wk-key" onClick={() => openPanel({ kind: 'jira', key: i.key })}>{i.key}</button></td>
        <td className="c-sum">{editing === i.key ? <Summary issue={i} done={() => { setEditing(null); focus(n) }} /> : <span onDoubleClick={() => setEditing(i.key)}>{i.summary}</span>}{i.stale && <span className="wk-stale"> Stale</span>}</td>
        <td className="c-status"><StatusControl issue={i} {...control(i, 's')} /></td>
        <td className="c-prio"><PriorityControl issue={i} {...control(i, 'p')} /></td>
        <td className="c-who"><AssigneeControl issue={i} {...control(i, 'a')} /></td>
        <td className="c-upd muted">{stamp(i.updated)}</td>
      </tr>)}</tbody>
    </table></div>
  </>
}

function Summary({ issue, done }: { issue: JiraIssue; done: () => void }) {
  const [v, set] = useState(issue.summary); const closed = useRef(false)
  const end = (save: boolean) => {
    if (closed.current) return; closed.current = true; done()
    if (save && v.trim() && v !== issue.summary) void patchIssue(issue.key, { summary: v.trim() }).catch((e) => toast(`${issue.key}: ${errText(e)}`, { error: true }))
  }
  return <Input autoFocus aria-label={'Summary of ' + issue.key} value={v} onChange={(e) => set(e.target.value)} onBlur={() => end(true)} onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); end(true) } else if (e.key === 'Escape') { e.preventDefault(); end(false) } }} />
}

/** Change every selected issue; report each one Jira refused, in Jira's words. */
function Bulk({ rows, clear, reload }: { rows: JiraIssue[]; clear: () => void; reload: () => Promise<void> }) {
  const st = useJira((s) => s.status)
  const [details, setDetails] = useState<JiraIssueDetail[]>(); const [busy, setBusy] = useState(''); const [problems, setProblems] = useState<string[]>([]); const [asks, setAsks] = useState<Ask[]>([]); const [loadError, setLoadError] = useState('')
  if (!rows.length && !problems.length && !asks.length) return null
  const run = async (label: string, list: JiraIssue[], f: (i: JiraIssue) => Promise<unknown>) => {
    setBusy(label); setProblems([]); const bad: string[] = []; let ok = 0
    for (let n = 0; n < list.length; n += 4) await Promise.all(list.slice(n, n + 4).map(async (i) => { try { await f(i); ok++ } catch (e) { bad.push(`${i.key}: ${errText(e)}`) } }))
    setBusy(''); setProblems(bad); if (ok) toast(`${ok} ${ok === 1 ? 'issue' : 'issues'}: ${label}`); if (!bad.length) clear(); void reload()
  }
  const statuses = [...new Map((details ?? []).flatMap((d) => d.transitions).map((t) => [t.to, t.toCategory])).entries()]
  const move = (to: string) => {
    const needFields: Ask[] = []
    void run('moved to ' + to, rows.filter((r) => r.status !== to), async (i) => {
      const t = details?.find((d) => d.key === i.key)?.transitions.find((x) => x.to === to)
      if (!t) throw new Error(`cannot go from ${i.status} to ${to}.`)
      if (t.requiredFields.length) { needFields.push({ issueKey: i.key, transition: t }); return }
      await transitionIssue(i.key, t)
    }).then(() => setAsks(needFields))
  }
  return <div className="wk-bulk" role="toolbar" aria-label="Change selected issues">
    {rows.length > 0 && <>
      <strong>{rows.length} selected</strong>
      <Picker label="Move to" loading={!details && !loadError} note={loadError || undefined}
        onOpen={() => { setDetails(undefined); setLoadError(''); Promise.all(rows.map((r) => fetchDetail(r.key))).then(setDetails, (e) => setLoadError(errText(e))) }}
        options={statuses.map(([to, cat]) => ({ id: to, label: to, icon: <span className={'wk-dot ' + cat} aria-hidden />, detail: `${details!.filter((d) => d.transitions.some((t) => t.to === to)).length} of ${details!.length}` }))}
        onPick={move} trigger={<Button small busy={busy.startsWith('moved')}>Move to</Button>} />
      <Picker label="Assign to" search options={assigneeOptions({ project: rows[0].project, assignee: '' }, st?.linked ? st : undefined)} onPick={(id, o) => void run('assigned', rows, (i) => patchIssue(i.key, { assignee: id }, o.label))} trigger={<Button small busy={busy === 'assigned'}>Assign to</Button>} />
      <Button small kind="quiet" onClick={() => { clear(); setProblems([]) }}>Clear selection</Button>
    </>}
    {problems.length > 0 && <ErrorBox error={problems.join('\n')}><Button small kind="quiet" onClick={() => setProblems([])}>Dismiss</Button></ErrorBox>}
    {asks[0] && <TransitionDialog key={asks[0].issueKey} ask={asks[0]} onClose={() => setAsks((a) => a.slice(1))} />}
  </div>
}
