// The fields a channel is made of, shared by "New channel" and channel settings.
import { Plus, X } from 'lucide-react'
import type { AccessRule, Channel } from '@/api/types'
import { Button, Field, Input, Select, Switch, TextArea } from '@/ui'
import { useStore } from '@/state/store'

export interface ChannelValues { name: string; kind: Channel['kind']; purpose: string; posting: Channel['posting']; classification: string; rules: AccessRule[]; retentionDays: number | null }
export const blank: ChannelValues = { name: '', kind: 'public', purpose: '', posting: 'everyone', classification: '', rules: [], retentionDays: null }
export const policy = (r: AccessRule[]) => { const all = r.map((x) => ({ ...x, attr: x.attr.trim(), values: x.values.map((v) => v.trim()).filter(Boolean) })).filter((x) => x.attr && x.values.length); return all.length ? { all } : null }
/** A rule that is half filled in would be dropped without a word, so it blocks saving instead. */
export const ruleError = (r: AccessRule[]) => r.some((x) => !x.attr.trim() !== !x.values.some((v) => v.trim())) ? 'Each access rule needs an attribute and at least one value.' : ''

export function KindField({ value, onChange }: { value: Channel['kind']; onChange: (k: 'public' | 'private') => void }) {
  return <fieldset className="sh-choices"><legend>Who can find it</legend>{([['public', 'Public', 'Anyone in the team can find, read and join it.'], ['private', 'Private', 'Only people who are added can see that it exists.']] as const).map(([k, n, d]) => <label key={k} className="sh-choice"><input type="radio" name="kind" checked={value === k} onChange={() => onChange(k)} /><span><b>{n}</b><span className="small muted sh-block">{d}</span></span></label>)}</fieldset>
}
export function MarkingField({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const c = useStore((s) => s.settings?.classification); if (!c?.enabled || !c.markings.length) return null
  return <Field label="Marking" hint="Shown on the channel. It does not limit who can join; use an access rule for that.">{(a) => <Select {...a} value={value} onChange={(e) => onChange(e.target.value)}><option value="">No channel marking</option>{c.markings.map((m) => <option key={m.key} value={m.key}>{m.label}</option>)}</Select>}</Field>
}
export function PostingField({ value, onChange }: { value: Channel['posting']; onChange: (v: Channel['posting']) => void }) {
  return <div className="set-row"><span className="grow"><b>Only admins can post</b><span className="small muted sh-block">Everyone else can read and react. Use it for announcements.</span></span><Switch label="Only admins can post" checked={value === 'admins'} onChange={(v) => onChange(v ? 'admins' : 'everyone')} /></div>
}
const OPS: { id: AccessRule['op']; name: string }[] = [{ id: 'in', name: 'is one of' }, { id: 'has_all', name: 'includes all of' }, { id: 'not_in', name: 'is none of' }]
export function RulesField({ value, onChange }: { value: AccessRule[]; onChange: (r: AccessRule[]) => void }) {
  const edit = (i: number, p: Partial<AccessRule>) => onChange(value.map((r, k) => (k === i ? { ...r, ...p } : r)))
  return <fieldset className="sh-rules"><legend>Access rules</legend>
    <p className="small muted">{value.length ? 'A person must match every rule. Members who stop matching are removed at once.' : 'Limit the channel by attributes from your sign-in service, such as clearance or program.'}</p>
    {value.map((r, i) => <div key={i} className="sh-rule"><Input aria-label="Attribute" placeholder="clearance" className="mono" value={r.attr} onChange={(e) => edit(i, { attr: e.target.value })} /><Select aria-label="Condition" value={r.op} onChange={(e) => edit(i, { op: e.target.value as AccessRule['op'] })}>{OPS.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}</Select><Input aria-label="Values, separated by commas" placeholder="secret, top-secret" className="mono" value={r.values.join(',')} onChange={(e) => edit(i, { values: e.target.value.split(',') })} /><button type="button" className="icon-btn" aria-label="Remove rule" onClick={() => onChange(value.filter((_, k) => k !== i))}><X size={16} /></button></div>)}
    <Button small onClick={() => onChange([...value, { attr: '', op: 'in', values: [] }])}><Plus size={15} />Add rule</Button></fieldset>
}
export function PurposeField({ value, onChange }: { value: string; onChange: (v: string) => void }) { return <Field label="Purpose" hint="One line that tells people whether this channel is for them.">{(a) => <TextArea {...a} rows={2} maxLength={500} value={value} onChange={(e) => onChange(e.target.value)} />}</Field> }
