// Status, assignee and priority as they appear on a card, a row and the issue panel: click, choose, done.
import { ArrowDown, ArrowUp, Bug, CheckSquare, ChevronsDown, ChevronsUp, Equal, ExternalLink, Layers, Bookmark, CornerDownRight, CircleDot, Link2 } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { api } from '@/api/client'
import { useStore } from '@/state/store'
import type { JiraIssue, JiraIssueDetail } from '@/api/types'
import { Button, Dialog, Field, Input, cx, toast } from '@/ui'
import { ErrorBox, Picker, type Option } from './common'
import { TransitionDialog, type Ask } from './fields'
import { PRIORITIES, fetchDetail, jiraUsers, loadStatus, patchIssue, requestCards, transitionIssue, trying, useJira, useJiraStatus } from './jira'

export function TypeIcon({ icon, type }: { icon: string; type: string }) {
  const I = icon === 'bug' ? Bug : icon === 'story' ? Bookmark : icon === 'task' ? CheckSquare : icon === 'epic' ? Layers : icon === 'subtask' ? CornerDownRight : CircleDot
  return <span className={'wk-type ' + icon} title={type}><I size={14} aria-hidden /><span className="sr">{type}</span></span>
}
export function PriorityIcon({ p }: { p: string }) {
  const I = p === 'Highest' || p === 'Blocker' || p === 'Critical' ? ChevronsUp : p === 'High' || p === 'Major' ? ArrowUp : p === 'Low' || p === 'Minor' ? ArrowDown : p === 'Lowest' || p === 'Trivial' ? ChevronsDown : Equal
  return <I size={14} className={'wk-prio ' + (I === ChevronsUp || I === ArrowUp ? 'high' : '')} aria-hidden />
}
export const statusClass = (c: string) => 'wk-status ' + c

export function StatusControl({ issue, open, onOpenChange }: { issue: JiraIssue; open?: boolean; onOpenChange?: (o: boolean) => void }) {
  const linked = useJiraStatus()?.linked
  const [detail, setDetail] = useState<JiraIssueDetail>(); const [error, setError] = useState(''); const [ask, setAsk] = useState<Ask>()
  const face = <><span className="wk-dot" aria-hidden /><span className="truncate">{issue.status}</span></>
  if (linked === false) return <span className={statusClass(issue.statusCategory)}>{face}</span>
  const load = async () => { setDetail(undefined); setError(''); try { setDetail(await fetchDetail(issue.key)) } catch (e) { setError((e as Error).message) } }
  return <>
    <Picker label={'Move ' + issue.key} open={open} onOpenChange={(o) => { onOpenChange?.(o); if (o) void load() }} loading={!detail && !error} note={error ? <span className="wk-bad">{error}</span> : detail?.stale && <span className="wk-bad">Jira is unreachable, so the status cannot be changed now.</span>}
      options={(detail?.stale ? [] : detail?.transitions ?? []).map((t) => ({ id: t.id, label: t.name, detail: t.name !== t.to ? t.to : undefined, icon: <span className={'wk-dot ' + t.toCategory} aria-hidden /> }))}
      onPick={(id) => { const t = detail!.transitions.find((x) => x.id === id)!; if (t.requiredFields.length) setAsk({ issueKey: issue.key, transition: t }); else void trying(transitionIssue(issue.key, t)) }}
      trigger={<button type="button" className={cx('wk-chip', statusClass(issue.statusCategory))} aria-label={`${issue.key} status: ${issue.status}. Change`}>{face}</button>} />
    {ask && <TransitionDialog ask={ask} onClose={() => setAsk(undefined)} />}
  </>
}

export function assigneeOptions(issue: Pick<JiraIssue, 'project' | 'assignee'>, me?: { username: string; displayName: string }) {
  return async (q: string): Promise<Option[]> => {
    const users = await jiraUsers(q, issue.project)
    const opt = (u: { username: string; displayName: string }): Option => ({ id: u.username, label: u.displayName, detail: u.username, checked: u.username === issue.assignee })
    return [...(!q && me ? [{ id: me.username, label: 'Assign to me', detail: me.displayName, checked: me.username === issue.assignee }] : []), ...users.filter((u) => q || u.username !== me?.username).map(opt), ...(q ? [] : [{ id: '', label: 'Unassigned', checked: !issue.assignee }])]
  }
}
export function AssigneeControl({ issue, open, onOpenChange }: { issue: JiraIssue; open?: boolean; onOpenChange?: (o: boolean) => void }) {
  const st = useJiraStatus()
  const name = issue.assigneeDisplay || 'Unassigned'
  if (st?.linked === false) return <span className="wk-who muted">{name}</span>
  return <Picker label={'Assign ' + issue.key} search open={open} onOpenChange={onOpenChange} options={assigneeOptions(issue, st?.linked ? st : undefined)}
    onPick={(id, o) => void trying(patchIssue(issue.key, { assignee: id }, id ? (o.label === 'Assign to me' ? String(o.detail) : o.label) : ''))}
    trigger={<button type="button" className="wk-chip wk-who" aria-label={`${issue.key} assignee: ${name}. Change`}><span className="truncate">{name}</span></button>} />
}
export function PriorityControl({ issue, open, onOpenChange, compact }: { issue: JiraIssue; open?: boolean; onOpenChange?: (o: boolean) => void; compact?: boolean }) {
  const linked = useJiraStatus()?.linked
  const face = <><PriorityIcon p={issue.priority} /><span className={compact ? 'sr' : ''}>{issue.priority || 'No priority'}</span></>
  if (linked === false) return <span className="wk-person" title={issue.priority}>{face}</span>
  return <Picker label={'Priority of ' + issue.key} open={open} onOpenChange={onOpenChange} options={PRIORITIES.map((p) => ({ id: p, label: p, icon: <PriorityIcon p={p} />, checked: p === issue.priority }))}
    onPick={(p) => void trying(patchIssue(issue.key, { priority: p }))}
    trigger={<button type="button" className={cx('wk-chip', compact && 'icon')} title={issue.priority} aria-label={`${issue.key} priority: ${issue.priority || 'none'}. Change`}>{face}</button>} />
}
export const OpenInJira = ({ url, label }: { url: string; label?: ReactNode }) => <a className="wk-ext" href={url} target="_blank" rel="noopener noreferrer" aria-label={label ? undefined : 'Open in Jira'} title="Open in Jira"><ExternalLink size={14} aria-hidden />{label}</a>

/** One quiet action for someone who has not linked Jira yet. */
export function LinkJira({ text = 'Link your Jira account' }: { text?: string }) {
  const [open, setOpen] = useState(false); const [token, setToken] = useState(''); const [busy, setBusy] = useState(false); const [error, setError] = useState<unknown>()
  const url = useJira((s) => s.status?.url)
  const go = async () => {
    setBusy(true); setError(undefined)
    try { await api.put('/jira/account', { token: token.trim() }); setToken(''); setOpen(false); useStore.setState((s) => ({ me: { ...s.me!, jiraLinked: true } })); await loadStatus(true); useJira.setState({ missing: {} }); requestCards(Object.keys(useJira.getState().issues), true); toast('Your Jira account is linked.') }
    catch (e) { setError(e) } finally { setBusy(false) }
  }
  return <>
    <Button small kind="quiet" className="wk-link" onClick={() => setOpen(true)}><Link2 size={14} aria-hidden />{text}</Button>
    <Dialog open={open} onClose={() => { setOpen(false); setToken('') }} title="Link your Jira account" width={440} onSubmit={go}
      footer={<><Button onClick={() => setOpen(false)}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!token.trim()}>Link account</Button></>}>
      {!!error && <ErrorBox error={error} />}
      <Field label="Personal access token" hint={<>Create one in Jira under your profile, Personal access tokens. It is stored encrypted and used only to act as you.{url && <> <a href={url} target="_blank" rel="noopener noreferrer">Open Jira</a></>}</>}>
        {(a) => <Input {...a} type="password" value={token} onChange={(e) => setToken(e.target.value)} autoFocus />}
      </Field>
    </Dialog>
  </>
}
