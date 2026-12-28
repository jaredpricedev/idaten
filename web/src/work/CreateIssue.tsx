// Make a Jira issue out of what is being said, or add the thread to one that exists.
import { useEffect, useState } from 'react'
import { api, Failure, type List } from '@/api/client'
import { named } from '@/catchup/text'
import type { ID, JiraField, JiraIssue, Message } from '@/api/types'
import { plainText } from '@/lib/markdown'
import { openPanel } from '@/state/panel'
import { Button, Dialog, Field, Input, Select, Skeleton, Tabs, TextArea, toast } from '@/ui'
import { ErrorBox, Loading, Plain, useLoad } from './common'
import { JiraFields, clean, isEmpty, type Values } from './fields'
import { LinkJira } from './JiraControls'
import { keyRe, useJiraStatus } from './jira'

interface Project { key: string; name: string }
interface IssueType { id: string; name: string; icon: string; fields: JiraField[] }
const remember = (k: string, v?: string) => (v === undefined ? localStorage.getItem('muster.work.' + k) ?? '' : (localStorage.setItem('muster.work.' + k, v), v))
const OWN = new Set(['summary', 'description', 'project', 'issuetype', 'reporter'])

/** First line of a message as a title, without Markdown marks. */
const titleOf = (body: string) => named(plainText(body).split('\n').find((l) => l.trim()) ?? '').trim().slice(0, 200)

export function CreateIssue({ messageId, summary, onClose }: { messageId?: ID; channelId?: ID; summary?: string; onClose: () => void }) {
  const st = useJiraStatus()
  const [mode, setMode] = useState<'new' | 'add'>('new')
  const projects = useLoad(st?.linked ? 'projects' : null, async () => (await api.get<List<Project>>('/jira/projects')).items)
  const msg = useLoad(messageId ?? null, () => api.get<Message>('/messages/' + messageId))
  const [project, setProject] = useState(() => remember('project'))
  const pkey = projects.data?.some((p) => p.key === project) ? project : projects.data?.[0]?.key ?? ''
  const types = useLoad(pkey || null, async () => (await api.get<List<IssueType>>(`/jira/projects/${pkey}/types`)).items)
  const [typeName, setType] = useState('')
  const type = types.data?.find((t) => t.name === typeName) ?? types.data?.find((t) => t.name === remember('type.' + pkey)) ?? types.data?.find((t) => t.name === 'Task') ?? types.data?.find((t) => !/^epic$|sub-?task/i.test(t.name)) ?? types.data?.[0]
  const [title, setTitle] = useState(() => summary ?? ''); const [desc, setDesc] = useState(''); const [values, setValues] = useState<Values>({}); const [link, setLink] = useState(true)
  const [existing, setExisting] = useState('')
  const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  useEffect(() => {
    const m = msg.data; if (!m) return
    setTitle((t) => t || titleOf(m.body))
  }, [msg.data])
  useEffect(() => setValues({}), [type?.id, pkey])

  const fields = (type?.fields ?? []).filter((f) => !OWN.has(f.id))
  const required = fields.filter((f) => f.required), optional = fields.filter((f) => !f.required && f.type !== 'unsupported')
  const blocked = required.some((f) => f.type === 'unsupported')
  const ready = mode === 'add' ? keyRe.test(existing) : !!(type && title.trim()) && !blocked && !required.some((f) => isEmpty(values[f.id]))
  const missing = mode === 'new' && type && title.trim() && !blocked ? required.filter((f) => isEmpty(values[f.id])).map((f) => f.name) : []
  const go = async () => {
    if (!ready || busy) return
    setBusy(true); setError(undefined)
    try {
      let key = existing
      if (mode === 'add') await api.post(`/jira/issues/${existing}/attach-thread`, { messageId })
      else {
        const i = await api.post<JiraIssue>('/jira/issues', { project: pkey, type: type!.id, summary: title.trim(), description: desc, fields: clean(fields, values), messageId, linkThread: !!messageId && link })
        key = i.key; remember('project', pkey); remember('type.' + pkey, type!.name)
      }
      toast(mode === 'add' ? 'Thread added to ' + key : key + ' created', { action: { label: 'Open', run: () => openPanel({ kind: 'jira', key }) } })
      onClose()
    } catch (e) { setError(e as Failure) } finally { setBusy(false) }
  }
  const keys = (e: React.KeyboardEvent) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void go() } }
  return <Dialog open onClose={onClose} title={mode === 'add' ? 'Add the thread to an issue' : 'Create a Jira issue'} width={620} onSubmit={go}
    footer={st?.linked ? <><span className="muted small wk-foot-hint" role="status">{missing.length ? `Still needed: ${missing.join(', ')}` : <><kbd>Ctrl</kbd> <kbd>Enter</kbd> to send</>}</span><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!ready}>{mode === 'add' ? 'Add thread' : 'Create issue'}</Button></> : <Button onClick={onClose}>Close</Button>}>
    {!st ? <Skeleton lines={4} /> : !st.configured ? <p>Jira is not set up on this server.</p> : !st.linked ? <><p>Link your Jira account so the issue is created in your name.</p><div><LinkJira /></div></> : <div className="col wk-form" onKeyDown={keys}>
      {messageId && <Tabs label="What to do" value={mode} onChange={(m) => { setMode(m); setError(undefined) }} items={[{ id: 'new', label: 'New issue' }, { id: 'add', label: 'Add to existing' }]} />}
      {error && <ErrorBox error={error} />}
      {mode === 'add' ? <Field label="Issue key" hint="The thread is posted to the issue as a comment." error={error?.fields.key}>{(a) => <Input {...a} className="mono" autoFocus placeholder="PLAT-123" value={existing} onChange={(e) => setExisting(e.target.value.toUpperCase().trim())} />}</Field>
        : <Loading q={projects} lines={4}>{(list) => <>
          <div className="wk-two">
            <Field label="Project">{(a) => <Select {...a} value={pkey} onChange={(e) => { setProject(e.target.value); setType('') }}>{list.map((p) => <option key={p.key} value={p.key}>{p.name} ({p.key})</option>)}</Select>}</Field>
            <Field label="Type">{(a) => <Select {...a} value={type?.name ?? ''} onChange={(e) => setType(e.target.value)}>{(types.data ?? []).map((t) => <option key={t.id}>{t.name}</option>)}</Select>}</Field>
          </div>
          {types.error && <ErrorBox error={types.error} retry={types.reload} />}
          <Field label="Summary" error={error?.fields.summary}>{(a) => <Input {...a} autoFocus value={title} maxLength={255} onChange={(e) => setTitle(e.target.value)} />}</Field>
          <Field label="Description" error={error?.fields.description} hint={messageId ? 'The message, its replies and a link back are added below what you write.' : undefined}>{(a) => <TextArea {...a} rows={messageId ? 3 : 6} value={desc} onChange={(e) => setDesc(e.target.value)} />}</Field>
          {msg.data?.body && <blockquote className="wk-quote" aria-label="Message that will be added"><Plain text={msg.data.body} /></blockquote>}
          <JiraFields fields={required} values={values} set={setValues} errors={error?.fields ?? {}} project={pkey} />
          {optional.length > 0 && <details className="wk-more"><summary>More fields</summary><div className="col wk-form"><JiraFields fields={optional} values={values} set={setValues} errors={error?.fields ?? {}} project={pkey} /></div></details>}
          {messageId && <label className="wk-check"><input type="checkbox" checked={link} onChange={(e) => setLink(e.target.checked)} />Link the thread: replies and Jira comments stay connected</label>}
        </>}</Loading>}
    </div>}
  </Dialog>
}
