// Live issue cards inside messages.
import { useEffect } from 'react'
import { useShallow } from 'zustand/react/shallow'
import type { JiraIssue } from '@/api/types'
import { openPanel } from '@/state/panel'
import { Button } from '@/ui'
import { AssigneeControl, LinkJira, OpenInJira, PriorityControl, StatusControl, TypeIcon } from './JiraControls'
import { patchIssue, requestCards, trying, useJira, useJiraStatus } from './jira'

export function JiraCards({ keys }: { keys: string[] }) {
  const unique = [...new Set(keys)]; const id = unique.join()
  const st = useJiraStatus()
  const issues = useJira(useShallow((s) => unique.map((k) => s.issues[k])))
  const error = useJira((s) => s.cardsError)
  useEffect(() => { if (st?.configured) requestCards(unique) }, [id, st?.configured, st?.linked]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!st?.configured || !unique.length) return null
  const shown = issues.filter(Boolean) as JiraIssue[]
  const notLinked = !st.linked
  const down = !shown.length && error && error.code !== 'jira_not_linked'
  if (!shown.length && !notLinked && !down) return null
  return <div className="wk-cards">
    {shown.map((i) => <JiraCard key={i.key} issue={i} />)}
    {down && <div className="wk-note" role="status">{error.message} <Button small kind="quiet" onClick={() => requestCards(unique, true)}>Try again</Button></div>}
    {notLinked && !shown.length && <LinkJira />}
  </div>
}

export function JiraCard({ issue: i }: { issue: JiraIssue }) {
  const st = useJiraStatus(), free = !i.assignee && i.statusCategory !== 'done' && !!st?.linked && !i.stale
  return <div className="wk-card" role="group" aria-label={`${i.key}: ${i.summary}`}>
    <div className="wk-card-head">
      <TypeIcon icon={i.typeIcon} type={i.type} />
      <button type="button" className="wk-key" onClick={() => openPanel({ kind: 'jira', key: i.key })} aria-label={'Open ' + i.key}>{i.key}</button>
      <button type="button" className="wk-card-title" onClick={() => openPanel({ kind: 'jira', key: i.key })}>{i.summary}</button>
      <OpenInJira url={i.url} />
    </div>
    <div className="wk-card-meta">
      <StatusControl issue={i} /><PriorityControl issue={i} />{!(free && st) && <AssigneeControl issue={i} />}
      {free && st && <><span className="muted small">Nobody has it</span><Button small onClick={() => void trying(patchIssue(i.key, { assignee: st.username }, st.displayName))}>I’ve got this</Button></>}
      {i.stale && <span className="wk-stale" title="Jira is unreachable. This is the last known state.">Stale: Jira is unreachable</span>}
    </div>
  </div>
}
