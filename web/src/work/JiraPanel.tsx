// A whole issue beside the conversation.
import { X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link } from 'wouter'
import { api } from '@/api/client'
import type { ID, JiraIssue, JiraIssueDetail, Message } from '@/api/types'
import { openPanel } from '@/state/panel'
import { channelTitle, displayName, need, useStore } from '@/state/store'
import { stamp, full } from '@/lib/time'
import { Button, IconButton, Input, TextArea, toast } from '@/ui'
import { ErrorBox, Loading, Plain, errText, useLoad, useReloadOn } from './common'
import { AssigneeControl, LinkJira, OpenInJira, PriorityControl, StatusControl, TypeIcon } from './JiraControls'
import { patchIssue, trying, useJira, useJiraStatus, type IssuePatch } from './jira'

export function JiraPanel({ issueKey, onClose }: { issueKey: string; onClose?: () => void }) {
  const st = useJiraStatus()
  const q = useLoad(issueKey, () => api.get<JiraIssueDetail>('/jira/issues/' + encodeURIComponent(issueKey)))
  const live = useJira((s) => s.issues[issueKey])
  // Comments, links and transitions are not in the card cache; fetch them again when the issue changes.
  useReloadOn(['jira.updated'], q.reload, (d) => d.issue.key === issueKey)
  const stamped = live && `${live.status}|${live.assignee}|${live.priority}|${live.updated}`
  const seen = useRef(stamped)
  useEffect(() => { if (seen.current && stamped !== seen.current) void q.reload(); seen.current = stamped }, [stamped]) // eslint-disable-line react-hooks/exhaustive-deps
  const issue: JiraIssue | undefined = q.data && { ...q.data, ...(live ?? {}) }
  return <div className="wk-panel">
    <header className="view-head">
      {issue && <TypeIcon icon={issue.typeIcon} type={issue.type} />}
      <h2 className="mono grow">{issueKey}</h2>
      {issue && <OpenInJira url={issue.url} label="Open in Jira" />}
      <IconButton label="Close" onClick={onClose ?? (() => openPanel(null))}><X size={18} /></IconButton>
    </header>
    <div className="view-body scroll wk-panel-body">
      {st && !st.configured ? <p className="muted">Jira is not set up on this server.</p>
        : q.error?.code === 'jira_not_linked' || (q.error && st && !st.linked) ? <><p>Link your Jira account to read {issueKey}.</p><LinkJira /></>
        : <Loading q={q}>{(d) => issue && <Body d={d} issue={issue} reload={q.reload} linked={st?.linked !== false} />}</Loading>}
    </div>
  </div>
}

function Body({ d, issue, reload, linked }: { d: JiraIssueDetail; issue: JiraIssue; reload: () => Promise<void>; linked: boolean }) {
  const save = async (p: IssuePatch) => { await patchIssue(issue.key, p); await reload() }
  return <>
    {issue.stale && <p className="wk-stale">Jira is unreachable. This is the last known state.</p>}
    <Editable label="Summary" value={issue.summary} can={linked} save={(summary) => save({ summary })} required render={<h3 className="wk-summary">{issue.summary}</h3>} />
    <dl className="wk-facts">
      <dt>Status</dt><dd><StatusControl issue={issue} /></dd>
      <dt>Assignee</dt><dd><AssigneeControl issue={issue} /></dd>
      <dt>Priority</dt><dd><PriorityControl issue={issue} /></dd>
      <dt><label htmlFor="wk-due">Due</label></dt><dd>{linked ? <input id="wk-due" type="date" className="input wk-date" value={issue.dueDate ?? ''} onChange={(e) => void trying(save({ dueDate: e.target.value || null }))} /> : issue.dueDate ?? 'No date'}</dd>
      <dt>Labels</dt><dd><Labels labels={issue.labels} can={linked} save={(labels) => save({ labels })} /></dd>
      {issue.epicKey && <><dt>Epic</dt><dd><button type="button" className="wk-key" onClick={() => openPanel({ kind: 'jira', key: issue.epicKey })}>{issue.epicKey}</button> {issue.epicName}</dd></>}
      {issue.fixVersions.length > 0 && <><dt>Fix version</dt><dd>{issue.fixVersions.join(', ')}</dd></>}
      <dt>Reporter</dt><dd>{issue.reporterDisplay || 'Unknown'}</dd>
    </dl>
    <section><h4>Description</h4>
      <Editable label="Description" value={issue.description} can={linked} multiline save={(description) => save({ description })}
        render={issue.description ? <Plain text={issue.description} /> : <p className="muted">No description.</p>} />
    </section>
    {d.subtasks.length > 0 && <Refs title="Subtasks" list={d.subtasks} />}
    {d.links.length > 0 && <Refs title="Links" list={d.links} />}
    <Discussed list={d.messages} />
    <section><h4>Comments</h4>
      {d.comments.length === 0 && <p className="muted">No comments yet.</p>}
      <ol className="wk-comments">{d.comments.map((c) => <li key={c.id}><div className="wk-by"><strong>{c.author}</strong><time dateTime={c.created} title={full(c.created)}>{stamp(c.created)}</time></div><Plain text={c.body} /></li>)}</ol>
      {linked && <Composer issueKey={issue.key} done={reload} />}
    </section>
  </>
}

/** Text that turns into a field when you choose to edit it. */
function Editable({ label, value, can, save, render, multiline, required }: { label: string; value: string; can: boolean; save: (v: string) => Promise<void>; render: React.ReactNode; multiline?: boolean; required?: boolean }) {
  const [draft, setDraft] = useState<string | null>(null); const [busy, setBusy] = useState(false); const [error, setError] = useState('')
  const button = useRef<HTMLButtonElement>(null)
  const close = () => { setDraft(null); setError(''); setTimeout(() => button.current?.focus()) }
  const go = async () => {
    if (draft === null || (required && !draft.trim())) return
    if (draft === value) return close()
    setBusy(true); setError('')
    try { await save(draft); close() } catch (e) { setError(errText(e)) } finally { setBusy(false) }
  }
  if (draft === null) return <div className="wk-editable">{render}{can && <button ref={button} type="button" className="wk-edit" onClick={() => setDraft(value)} aria-label={'Edit ' + label.toLowerCase()}>Edit</button>}</div>
  const keys = (e: React.KeyboardEvent) => { if (e.key === 'Escape') { e.stopPropagation(); close() } else if (e.key === 'Enter' && (!multiline || e.ctrlKey || e.metaKey)) { e.preventDefault(); void go() } }
  return <div className="col wk-gap">
    {multiline ? <TextArea aria-label={label} rows={8} autoFocus value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={keys} />
      : <Input aria-label={label} autoFocus value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={keys} />}
    {error && <div className="wk-bad" role="alert">{error}</div>}
    <div className="row"><Button small kind="primary" busy={busy} onClick={go}>Save</Button><Button small onClick={close}>Cancel</Button></div>
  </div>
}

function Labels({ labels, can, save }: { labels: string[]; can: boolean; save: (l: string[]) => Promise<void> }) {
  const [add, setAdd] = useState('')
  return <div className="wk-labels">
    {labels.map((l) => <span key={l} className="wk-label">{l}{can && <button type="button" aria-label={'Remove label ' + l} onClick={() => void trying(save(labels.filter((x) => x !== l)))}><X size={12} aria-hidden /></button>}</span>)}
    {can ? <form onSubmit={(e) => { e.preventDefault(); const more = add.split(/[,\s]+/).filter((x) => x && !labels.includes(x)); if (more.length) void trying(save([...labels, ...more]).then(() => setAdd(''))) }}><input className="input wk-addlabel" aria-label="Add label" placeholder="Add label" value={add} onChange={(e) => setAdd(e.target.value)} /></form>
      : !labels.length && 'None'}
  </div>
}

function Refs({ title, list }: { title: string; list: { type?: string; key: string; summary: string; status: string }[] }) {
  return <section><h4>{title}</h4><ul className="wk-refs">{list.map((r) => <li key={(r.type ?? '') + r.key}>
    {r.type && <span className="muted">{r.type}</span>}<button type="button" className="wk-key" onClick={() => openPanel({ kind: 'jira', key: r.key })}>{r.key}</button><span className="grow truncate">{r.summary}</span><span className="muted">{r.status}</span></li>)}</ul></section>
}

function Discussed({ list }: { list: JiraIssueDetail['messages'] }) {
  const ids = [...new Set(list.map((m) => m.messageId))].slice(0, 15)
  const q = useLoad(ids.length ? ids.join() : null, async () => (await Promise.all(ids.map((id) => api.get<Message>('/messages/' + id).catch(() => null)))).filter(Boolean) as Message[])
  useEffect(() => need((q.data ?? []).map((m) => m.userId)), [q.data])
  if (!ids.length) return null
  return <section><h4>Discussed in</h4><ul className="wk-discussed">{(q.data ?? []).map((m) => <Discussion key={m.id} m={m} />)}</ul></section>
}
function Discussion({ m }: { m: Message }) {
  const channel = useStore((s) => { const c = s.channels[m.channelId]; return c ? channelTitle(c, s) : 'a channel' })
  const who = useStore((s) => displayName(s.users[m.userId]))
  return <li><Link href={`/m/${m.id}`} onClick={() => { if (matchMedia('(max-width: 1100px)').matches) openPanel(null) }}>
    <span className="wk-by"><strong>{who}</strong><span className="muted">in {channel}</span><time className="muted" dateTime={m.createdAt}>{stamp(m.createdAt)}</time></span>
    <span className="truncate">{m.body.replace(/\s+/g, ' ').slice(0, 160)}</span></Link></li>
}

function Composer({ issueKey, done }: { issueKey: string; done: () => Promise<void> }) {
  const [body, setBody] = useState(''); const [busy, setBusy] = useState(false); const [error, setError] = useState<unknown>()
  const send = async () => {
    if (!body.trim() || busy) return
    setBusy(true); setError(undefined)
    try { await api.post(`/jira/issues/${issueKey}/comments`, { body }); setBody(''); await done(); toast('Comment added to ' + issueKey) } catch (e) { setError(e) } finally { setBusy(false) }
  }
  return <form className="col wk-gap" onSubmit={(e) => { e.preventDefault(); void send() }}>
    <TextArea aria-label="Comment" placeholder="Add a comment" rows={3} value={body} onChange={(e) => setBody(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void send() } }} />
    {!!error && <ErrorBox error={error} />}
    <div className="row"><Button type="submit" small busy={busy} disabled={!body.trim()}>Comment</Button><span className="muted small"><kbd>Ctrl</kbd> <kbd>Enter</kbd></span></div>
  </form>
}
export type { ID }
