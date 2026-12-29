import { useEffect, useState, type ReactNode } from 'react'
import { useLocation } from 'wouter'
import { Plus, Trash2 } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { AdminSettings, PublicSettings } from '@/api/types'
import { Button, Field, IconButton, Input, Select, Switch, TextArea, ask, toast } from '@/ui'
import { can, set } from '@/state/store'
import { Load, fail, useLoad } from '@/shell/hooks'
import { Markdown } from '@/lib/markdown'
import { full } from '@/lib/time'
import { ReadOnly, Section, Table, useGuard } from './lib'

export const SETTINGS = [['site', 'Site'], ['banner', 'Banner'], ['classification', 'Classification'], ['retention', 'Retention'], ['terms', 'Terms of use']] as const

export function Settings({ tab }: { tab: string }) {
  const [, go] = useLocation()
  const tabs = SETTINGS.filter(([id]) => (id === 'terms' ? can('settings.manage') : true))
  const at = tabs.some(([id]) => id === tab) ? tab : 'site'
  const q = useLoad(() => api.get<AdminSettings>('/admin/settings'), [])
  return <Section title="Settings">
    <nav className="tabs adm-tabs" aria-label="Settings sections">{tabs.map(([id, label]) => <button key={id} type="button" className="tab" aria-current={at === id ? 'page' : undefined} onClick={() => go('/admin/settings/' + id)}>{label}</button>)}</nav>
    {!can('settings.manage') && <ReadOnly>You can read these settings but not change them.</ReadOnly>}
    {at === 'terms' ? <Terms /> : <Load from={q}>{(s) => {
      const p = { saved: s, onSaved: (n: AdminSettings) => q.setData(n) }
      return at === 'banner' ? <Banner {...p} /> : at === 'classification' ? <Classification {...p} /> : at === 'retention' ? <Retention {...p} /> : <Site {...p} />
    }}</Load>}
  </Section>
}

interface Props { saved: AdminSettings; onSaved: (s: AdminSettings) => void }

/** One section of the settings as an editable copy with its own save button. */
function useForm<K extends keyof AdminSettings>(key: K, { saved, onSaved }: Props) {
  const [value, setValue] = useState<AdminSettings[K]>(saved[key])
  const [busy, setBusy] = useState(false)
  useEffect(() => setValue(saved[key]), [saved])
  const dirty = JSON.stringify(value) !== JSON.stringify(saved[key])
  useGuard(dirty)
  const change = (p: Partial<AdminSettings[K]>) => setValue((v) => ({ ...v, ...p }))
  const save = async () => {
    setBusy(true)
    try {
      onSaved(await api.put<AdminSettings>('/admin/settings', { [key]: value }))
      set({ settings: await api.get<PublicSettings>('/public') })
      toast('Saved')
    } catch (e) { fail(e) }
    setBusy(false)
  }
  return { value, change, save, dirty, busy, reset: () => setValue(saved[key]) }
}

function Form({ f, onSave, children }: { f: { dirty: boolean; busy: boolean; save: () => void; reset: () => void }; onSave?: () => void; children: ReactNode }) {
  const edit = can('settings.manage')
  return <form className="adm-form" onSubmit={(e) => { e.preventDefault(); (onSave ?? f.save)() }}>
    <fieldset disabled={!edit} className="adm-bare">{children}</fieldset>
    {edit && <div className="adm-actions"><Button kind="primary" type="submit" busy={f.busy} disabled={!f.dirty}>Save changes</Button><Button onClick={f.reset} disabled={!f.dirty}>Undo changes</Button>{f.dirty && <span className="muted small">Not saved yet</span>}</div>}
  </form>
}

const Check = ({ label, checked, onChange, disabled }: { label: string; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) =>
  <div className="adm-switch"><Switch label={label} checked={checked} disabled={disabled ?? !can('settings.manage')} onChange={onChange} /><span>{label}</span></div>

function Site(p: Props) {
  const f = useForm('site', p), v = f.value
  const windowMode = v.editWindowSeconds < 0 ? 'any' : v.editWindowSeconds === 0 ? 'never' : 'limit'
  const who = (label: string, key: 'teamCreation' | 'publicChannelCreation' | 'privateChannelCreation') =>
    <Field label={label}>{(a) => <Select {...a} value={v[key]} onChange={(e) => f.change({ [key]: e.target.value as 'admins' | 'members' })}><option value="members">Any member</option><option value="admins">Admins only</option></Select>}</Field>
  return <Form f={f}>
    <Field label="Site name">{(a) => <Input {...a} required maxLength={60} value={v.name} onChange={(e) => f.change({ name: e.target.value })} />}</Field>
    <Field label="Editing sent messages">{(a) => <Select {...a} value={windowMode} onChange={(e) => f.change({ editWindowSeconds: e.target.value === 'any' ? -1 : e.target.value === 'never' ? 0 : 900 })}>
      <option value="any">At any time</option><option value="limit">For a limited time</option><option value="never">Never</option></Select>}</Field>
    {windowMode === 'limit' && <Field label="Minutes a message can be edited">{(a) => <Input {...a} type="number" min={1} value={Math.round(v.editWindowSeconds / 60)} onChange={(e) => f.change({ editWindowSeconds: Math.max(1, Number(e.target.value)) * 60 })} />}</Field>}
    <Check label="Allow messages that disappear after reading" checked={v.allowBurnOnRead} onChange={(x) => f.change({ allowBurnOnRead: x })} />
    <Check label="Allow channels to show who has read messages" checked={v.allowReceipts} onChange={(x) => f.change({ allowReceipts: x })} />
    {who('Who can create teams', 'teamCreation')}{who('Who can create public channels', 'publicChannelCreation')}{who('Who can create private channels', 'privateChannelCreation')}
    <Field label="Largest channel where @channel works" hint="In bigger channels @channel is refused, so one person cannot interrupt everyone.">{(a) => <Input {...a} type="number" min={1} value={v.channelMentionLimit} onChange={(e) => f.change({ channelMentionLimit: Number(e.target.value) })} />}</Field>
  </Form>
}

function Banner(p: Props) {
  const f = useForm('banner', p), v = f.value
  return <Form f={f}>
    <Check label="Show a banner to everyone" checked={v.enabled} onChange={(x) => f.change({ enabled: x })} />
    <Field label="Banner text">{(a) => <TextArea {...a} rows={2} maxLength={500} value={v.text} onChange={(e) => f.change({ text: e.target.value })} />}</Field>
    <Field label="Tone">{(a) => <Select {...a} value={v.tone} onChange={(e) => f.change({ tone: e.target.value as typeof v.tone })}><option value="info">Information</option><option value="warning">Warning</option><option value="critical">Critical</option></Select>}</Field>
    <Check label="People can dismiss it" checked={v.dismissible} onChange={(x) => f.change({ dismissible: x })} />
    <div className="field"><span className="label">Preview</span>
      <div className={'adm-banner ' + v.tone}>{v.text || <span className="muted">Your text appears here</span>}</div>
      {!v.enabled && <span className="hint muted small">The banner is off.</span>}</div>
  </Form>
}

function Classification(p: Props) {
  const f = useForm('classification', p), v = f.value
  const system = v.markings.find((m) => m.key === v.system)
  const mark = (i: number, patch: Partial<(typeof v.markings)[number]>) => f.change({ markings: v.markings.map((m, n) => (n === i ? { ...m, ...patch } : m)) })
  return <Form f={f}>
    <Check label="Show classification markings" checked={v.enabled} onChange={(x) => f.change({ enabled: x })} />
    <Field label="This system’s marking">{(a) => <Select {...a} value={v.system} onChange={(e) => f.change({ system: e.target.value })}>{v.markings.map((m) => <option key={m.key} value={m.key}>{m.label}</option>)}</Select>}</Field>
    <div className="field"><span className="label">Preview of the top and bottom bar</span>
      {system && <div className="adm-bar-preview" style={{ background: system.background, color: system.color }}>{system.label}</div>}
      {!v.enabled && <span className="muted small">Markings are off.</span>}</div>
    <h3>Markings</h3>
    <Table label="Markings" head={['Key', 'Label', 'Background', 'Text', 'Preview', '']}>
      {v.markings.map((m, i) => <tr key={i}>
        <td><Input aria-label={`Key of marking ${i + 1}`} className="mono" value={m.key} onChange={(e) => mark(i, { key: e.target.value })} /></td>
        <td><Input aria-label={`Label of marking ${i + 1}`} value={m.label} onChange={(e) => mark(i, { label: e.target.value })} /></td>
        <td><input type="color" aria-label={`Background of ${m.label}`} value={m.background} onChange={(e) => mark(i, { background: e.target.value })} /></td>
        <td><input type="color" aria-label={`Text colour of ${m.label}`} value={m.color} onChange={(e) => mark(i, { color: e.target.value })} /></td>
        <td><span className="adm-marking" style={{ background: m.background, color: m.color }}>{m.label}</span></td>
        <td><IconButton label={`Remove ${m.label}`} onClick={() => f.change({ markings: v.markings.filter((_, n) => n !== i) })}><Trash2 size={15} /></IconButton></td>
      </tr>)}
    </Table>
    <div><Button small onClick={() => f.change({ markings: [...v.markings, { key: '', label: 'NEW MARKING', background: '#000000', color: '#ffffff' }] })}><Plus size={15} />Add marking</Button></div>
  </Form>
}

type R = AdminSettings['retention']
const span = (d: number) => `${d.toLocaleString()} ${d === 1 ? 'day' : 'days'}`
/** What the server does under a policy, in full sentences. */
export function statement(r: R): string[] {
  return [
    r.messageDays ? `Messages older than ${span(r.messageDays)} are permanently deleted, with their attached files, edit history and reactions.` : 'Messages are kept indefinitely.',
    r.fileDays ? `Attached files older than ${span(r.fileDays)} are permanently deleted. The messages stay.` : 'Files are kept as long as their messages.',
    r.auditDays ? `Audit log entries older than ${span(r.auditDays)} are permanently deleted.` : 'The audit log is kept indefinitely.',
    `Messages that someone deleted are erased for good ${r.purgeDeletedDays ? `${span(r.purgeDeletedDays)} after deletion` : 'at the next run'}, with their edit history.`,
  ]
}
const shorter = (next: number | null, old: number | null) => next !== null && (old === null || next < old)

function Retention(p: Props) {
  const f = useForm('retention', p), v = f.value
  const old = p.saved.retention
  const preview = useLoad(() => (can('compliance.manage') ? api.get<{ messages: number; files: number; held: number }>('/admin/retention/preview') : Promise.resolve(null)), [p.saved])
  const num = (s: string) => (s.trim() ? Number(s) : null)
  const save = async () => {
    const cuts = shorter(v.messageDays, old.messageDays) || shorter(v.fileDays, old.fileDays) || shorter(v.auditDays, old.auditDays) || v.purgeDeletedDays < old.purgeDeletedDays
    if (cuts && !(await ask({ title: 'This deletes data for good', body: <><ul className="adm-statement">{statement(v).map((s) => <li key={s}>{s}</li>)}</ul><p>Deletion starts within five minutes and cannot be undone. Anything under a legal hold is kept.</p></>, action: 'Save and delete', danger: true }))) return
    f.save()
  }
  const field = (label: string, key: 'messageDays' | 'fileDays' | 'auditDays', hint: string) =>
    <Field label={label} hint={hint}>{(a) => <Input {...a} type="number" min={key === 'auditDays' ? 90 : 1} placeholder="Keep" value={v[key] ?? ''} onChange={(e) => f.change({ [key]: num(e.target.value) })} />}</Field>
  return <Form f={f} onSave={() => void save()}>
    {field('Delete messages after (days)', 'messageDays', 'Empty keeps them. A team or channel can set its own period.')}
    {field('Delete files after (days)', 'fileDays', 'Empty keeps files as long as their messages.')}
    {field('Delete audit entries after (days)', 'auditDays', 'Empty keeps them. The shortest allowed is 90.')}
    <Field label="Erase deleted messages after (days)">{(a) => <Input {...a} type="number" min={0} required value={v.purgeDeletedDays} onChange={(e) => f.change({ purgeDeletedDays: Number(e.target.value) })} />}</Field>
    <div className="adm-outcome">
      <h3>{f.dirty ? 'What will happen if you save' : 'What happens now'}</h3>
      <ul className="adm-statement">{statement(v).map((s) => <li key={s}>{s}</li>)}</ul>
      {preview.data && <p><strong className="num">{preview.data.messages.toLocaleString()}</strong> messages and <strong className="num">{preview.data.files.toLocaleString()}</strong> files are due for deletion under the saved policy. <strong className="num">{preview.data.held.toLocaleString()}</strong> more would be due but are kept by a legal hold.{f.dirty && ' These counts do not include your unsaved changes.'}</p>}
      {preview.error && <p className="adm-bad small">{preview.error}</p>}
      {!can('compliance.manage') && <p className="muted small">The counts of what is due are shown to compliance officers.</p>}
    </div>
  </Form>
}

interface TermsVersion { id: string; body: string; createdAt: string; accepted: number }
function Terms() {
  const q = useLoad(() => api.get<List<TermsVersion>>('/admin/terms').then((r) => r.items), [])
  const [body, setBody] = useState<string | null>(null)
  const current = q.data?.[0]?.body ?? ''
  const text = body ?? current
  useGuard(body !== null && body !== current)
  const publish = async () => {
    const off = !text.trim()
    if (!(await ask({ title: off ? 'Stop requiring terms?' : 'Publish new terms?', body: off ? 'Nobody will be asked to accept terms.' : 'Everyone must accept this version before they can continue.', action: off ? 'Stop requiring terms' : 'Publish terms' }))) return
    try { await api.post('/admin/terms', { body: text }); setBody(null); q.reload(); toast('Saved') } catch (e) { fail(e) }
  }
  return <Load from={q}>{(l) => <div className="adm-form">
    <Field label="Terms of use (Markdown)" hint="Publishing creates a new version. Empty text stops asking.">{(a) => <TextArea {...a} rows={10} value={text} onChange={(e) => setBody(e.target.value)} />}</Field>
    {!!text.trim() && <div className="field"><span className="label">Preview</span><div className="adm-preview"><Markdown text={text} /></div></div>}
    <div className="adm-actions"><Button kind="primary" disabled={text.trim() === current.trim()} onClick={publish}>Publish</Button></div>
    {!!l.length && <Table label="Published versions" head={['Published', 'Accepted by', 'Requires acceptance']}>{l.map((t) => <tr key={t.id}><td>{full(t.createdAt)}</td><td className="num">{t.accepted}</td><td>{t.body ? 'Yes' : 'No'}</td></tr>)}</Table>}
  </div>}</Load>
}
