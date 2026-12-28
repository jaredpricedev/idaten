import { Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { api, Failure, type List } from '@/api/client'
import type { ID, JiraSubscription } from '@/api/types'
import { Button, Field, IconButton, Input, Select, ask } from '@/ui'
import { ErrorBox, Loading, failed, useLoad } from './common'
import { LinkJira } from './JiraControls'
import { useJiraStatus } from './jira'

const EVENTS = ['created', 'transitioned', 'commented', 'assigned'] as const
const FILTERS = [['types', 'Issue types', 'Bug, Task'], ['priorities', 'Priorities', 'Highest, High'], ['statuses', 'Statuses', 'Blocked, Done'], ['labels', 'Labels', 'stig, cve']] as const
const split = (s: string) => s.split(',').map((x) => x.trim()).filter(Boolean)

export function JiraSubscriptions({ channelId }: { channelId: ID }) {
  const st = useJiraStatus()
  const q = useLoad(st?.configured ? channelId : null, async () => (await api.get<List<JiraSubscription>>(`/channels/${channelId}/jira/subscriptions`)).items)
  const [open, setOpen] = useState(false)
  if (!st) return null
  if (!st.configured) return <p className="muted">Jira is not set up on this server.</p>
  return <div className="wk-integrations"><section>
    <h3>Jira notifications</h3><p className="muted small">Post a message here when issues in a project change.</p>
    <Loading q={q} lines={2}>{(list) => !list.length ? <p className="muted small">This channel is not subscribed to anything.</p> : <ul className="wk-plainlist">{list.map((s) => <li key={s.id}>
      <div className="row"><strong className="grow truncate">{s.name}</strong><span className="mono">{s.project}</span>
        <IconButton small label={'Delete ' + s.name} onClick={async () => { if (await ask({ title: 'Delete this subscription?', body: `“${s.name}” stops posting here.`, action: 'Delete subscription', danger: true })) await api.del('/jira/subscriptions/' + s.id).then(q.reload, failed) }}><Trash2 size={14} /></IconButton></div>
      <div className="muted small">When issues are {s.events.join(', ')}{FILTERS.filter(([k]) => s.filter[k]?.length).map(([k, label]) => `. ${label}: ${s.filter[k]!.join(', ')}`)}</div>
    </li>)}</ul>}</Loading>
    {!st.linked ? <LinkJira text="Link your Jira account to add a subscription" /> : open ? <Form channelId={channelId} close={() => setOpen(false)} saved={q.reload} />
      : <div><Button small onClick={() => setOpen(true)}><Plus size={14} aria-hidden />Add subscription</Button></div>}
  </section></div>
}

function Form({ channelId, close, saved }: { channelId: ID; close: () => void; saved: () => Promise<void> }) {
  const projects = useLoad('projects', async () => (await api.get<List<{ key: string; name: string }>>('/jira/projects')).items)
  const [project, setProject] = useState(''); const [name, setName] = useState(''); const [events, setEvents] = useState<string[]>([...EVENTS])
  const [filter, setFilter] = useState<Record<string, string>>({}); const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  const key = project || projects.data?.[0]?.key || ''
  const submit = async () => {
    setBusy(true); setError(undefined)
    try {
      await api.post(`/channels/${channelId}/jira/subscriptions`, { project: key, name: name.trim(), events, filter: Object.fromEntries(FILTERS.map(([k]) => [k, split(filter[k] ?? '')]).filter(([, v]) => v.length)) })
      await saved(); close()
    } catch (e) { setError(e as Failure) } finally { setBusy(false) }
  }
  return <form className="wk-miniform" aria-label="Add subscription" onSubmit={(e) => { e.preventDefault(); void submit() }}>
    {(error || projects.error) && <ErrorBox error={error ?? projects.error} />}
    <Field label="Project" error={error?.fields.project}>{(a) => <Select {...a} value={key} onChange={(e) => setProject(e.target.value)}>{(projects.data ?? []).map((p) => <option key={p.key} value={p.key}>{p.name} ({p.key})</option>)}</Select>}</Field>
    <Field label="Name (optional)">{(a) => <Input {...a} placeholder={key + ' updates'} value={name} onChange={(e) => setName(e.target.value)} />}</Field>
    <div className="field"><span className="label">Post when issues are</span><div className="wk-checks">{EVENTS.map((ev) => <label key={ev}><input type="checkbox" checked={events.includes(ev)} onChange={(e) => setEvents(e.target.checked ? [...events, ev] : events.filter((x) => x !== ev))} />{ev}</label>)}</div>{error?.fields.events && <span className="error">{error.fields.events}</span>}</div>
    <details><summary>Only some issues</summary><div className="col wk-form">{FILTERS.map(([k, label, ph]) => <Field key={k} label={label} hint="Separate with commas.">{(a) => <Input {...a} placeholder={ph} value={filter[k] ?? ''} onChange={(e) => setFilter({ ...filter, [k]: e.target.value })} />}</Field>)}</div></details>
    <div className="row"><Button type="submit" small kind="primary" busy={busy} disabled={!key || !events.length}>Subscribe</Button><Button small onClick={close}>Cancel</Button></div>
  </form>
}
