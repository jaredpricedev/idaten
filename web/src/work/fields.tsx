// Jira's create and transition screens: one input per field type, plus the dialog that asks for a transition's fields.
import { useState } from 'react'
import type { JiraField, JiraIssueDetail } from '@/api/types'
import { Failure } from '@/api/client'
import { Button, Dialog, Field, Input, Select, TextArea, cx } from '@/ui'
import { ErrorBox, Picker } from './common'
import { jiraUsers, transitionIssue } from './jira'

export type Values = Record<string, unknown>
export const isEmpty = (v: unknown) => v === undefined || v === null || v === '' || (Array.isArray(v) && !v.length)
/** Labels are typed as one string and sent as a list. */
export const clean = (fields: JiraField[], v: Values): Values => Object.fromEntries(fields.filter((f) => !isEmpty(v[f.id])).map((f) => [f.id, f.type === 'labels' && typeof v[f.id] === 'string' ? (v[f.id] as string).split(/[,\s]+/).filter(Boolean) : v[f.id]]))

export function JiraFields({ fields, values, set, errors, project }: { fields: JiraField[]; values: Values; set: (v: Values) => void; errors: Record<string, string>; project?: string }) {
  return <>{fields.map((f) => {
    const value = values[f.id] as string | undefined; const put = (v: unknown) => set({ ...values, [f.id]: v })
    if (f.type === 'unsupported') return <div key={f.id} className="field"><span className="label">{f.name}</span><span className={f.required ? 'error' : 'hint'}>Muster cannot fill in this kind of field.{f.required && ' Jira requires it, so finish this step in Jira.'}</span></div>
    return <Field key={f.id} label={f.name + (f.required ? '' : ' (optional)')} error={errors[f.id]} hint={f.type === 'labels' ? 'Separate with spaces or commas.' : undefined}>{(a) => {
      if (f.type === 'multiline') return <TextArea {...a} rows={4} value={value ?? ''} onChange={(e) => put(e.target.value)} required={f.required} />
      if (f.type === 'select') return <Select {...a} value={value ?? ''} onChange={(e) => put(e.target.value)} required={f.required}><option value="">Choose</option>{f.options.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}</Select>
      if (f.type === 'multiselect') { const l = (values[f.id] as string[] | undefined) ?? []; return <div id={a.id} role="group" aria-label={f.name} className="wk-checks">{f.options.map((o) => <label key={o.id}><input type="checkbox" checked={l.includes(o.id)} onChange={(e) => put(e.target.checked ? [...l, o.id] : l.filter((x) => x !== o.id))} />{o.name}</label>)}</div> }
      if (f.type === 'user') return <Picker label={f.name} search options={async (q) => (await jiraUsers(q, project)).map((u) => ({ id: u.username, label: u.displayName, detail: u.username }))} onPick={(id, o) => set({ ...values, [f.id]: id, [f.id + ':name']: o.label })} trigger={<button type="button" id={a.id} className="input wk-asinput">{(values[f.id + ':name'] as string) || value || 'Choose a person'}</button>} />
      return <Input {...a} type={f.type === 'date' ? 'date' : f.type === 'number' ? 'number' : 'text'} step="any" value={value ?? ''} onChange={(e) => put(e.target.value)} required={f.required} />
    }}</Field>
  })}</>
}

export type Transition = JiraIssueDetail['transitions'][number]
export interface Ask { issueKey: string; transition: Transition; after?: () => void; cancel?: () => void }
/** Jira wants something before it will move the issue. */
export function TransitionDialog({ ask, onClose }: { ask: Ask; onClose: () => void }) {
  const { issueKey, transition: t } = ask
  const [values, set] = useState<Values>({}); const [comment, setComment] = useState(''); const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  const fields = t.requiredFields.filter((f) => f.id !== 'comment')
  const wantsComment = t.requiredFields.some((f) => f.id === 'comment')
  const cancel = () => { ask.cancel?.(); onClose() }
  const go = async () => {
    setBusy(true); setError(undefined)
    try { await transitionIssue(issueKey, t, clean(fields, values), comment); ask.after?.(); onClose() }
    catch (e) { setError(e as Failure) } finally { setBusy(false) }
  }
  return <Dialog open onClose={cancel} title={`${t.name}: ${issueKey}`} width={440} onSubmit={go}
    footer={<><Button onClick={cancel}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={fields.some((f) => f.type === 'unsupported')}>{t.name}</Button></>}>
    {error && <ErrorBox error={error} />}
    <JiraFields fields={fields} values={values} set={set} errors={error?.fields ?? {}} project={issueKey.split('-')[0]} />
    <Field label={'Comment' + (wantsComment ? '' : ' (optional)')} error={error?.fields.comment}>{(a) => <TextArea {...a} className={cx()} rows={3} required={wantsComment} value={comment} onChange={(e) => setComment(e.target.value)} />}</Field>
  </Dialog>
}
