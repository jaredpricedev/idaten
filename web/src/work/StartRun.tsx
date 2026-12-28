import { useState } from 'react'
import { useLocation } from 'wouter'
import { api, Failure, type List } from '@/api/client'
import type { ID, Message, Playbook, RunDetail } from '@/api/types'
import { plainText } from '@/lib/markdown'
import { openPanel } from '@/state/panel'
import { useStore } from '@/state/store'
import { Button, Dialog, Field, Input, Select, TextArea, toast } from '@/ui'
import { ErrorBox, Loading, Person, useLoad, useTeam } from './common'

export function StartRun({ playbookId, messageId, onClose }: { playbookId?: ID; messageId?: ID; onClose: () => void }) {
  const [team] = useTeam()
  const [, go] = useLocation()
  const me = useStore((s) => s.me!.id)
  const viewing = useStore((s) => (s.viewing ? s.channels[s.viewing] : undefined))
  // The playbook decides the team; otherwise the channel on screen, then the team picked under Work.
  const named = useLoad(playbookId ?? null, () => api.get<Playbook>('/playbooks/' + playbookId))
  const teamId = named.data?.teamId ?? viewing?.teamId ?? team?.id
  const q = useLoad(teamId ?? null, async () => (await api.get<List<Playbook>>(`/teams/${teamId}/playbooks`)).items)
  const [pick, setPick] = useState(playbookId ?? '')
  const p = q.data?.find((x) => x.id === pick) ?? q.data?.[0]
  const [name, setName] = useState<string | null>(null); const [summary, setSummary] = useState(''); const [owner, setOwner] = useState<ID | null>(me)
  const msg = useLoad(messageId ?? null, async () => { const m = await api.get<Message>('/messages/' + messageId); setSummary((s) => s || plainText(m.body).slice(0, 500)); return m })
  const suggested = p ? `${p.name}, ${new Date().toLocaleDateString([], { month: 'short', day: 'numeric' })}` : ''
  const value = name ?? suggested
  const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  const start = async () => {
    if (!p || !value.trim() || busy) return
    setBusy(true); setError(undefined)
    try {
      const run = await api.post<RunDetail>(`/playbooks/${p.id}/runs`, { name: value.trim(), summary, ownerId: owner ?? me })
      // The message can only go on the timeline if it is in the run's channel.
      if (messageId && msg.data?.channelId === run.channelId) await api.post(`/runs/${run.id}/timeline`, { messageId }).catch(() => {})
      onClose()
      if (run.channelId) { toast('Run started: ' + run.name); go('/c/' + run.channelId); openPanel({ kind: 'run', runId: run.id }) } else go('/work/runs/' + run.id)
    } catch (e) { setError(e as Failure) } finally { setBusy(false) }
  }
  const none = q.data && !q.data.length
  return <Dialog open onClose={onClose} title="Start a run" width={520} onSubmit={start}
    footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!p || !value.trim()}>Start run</Button></>}>
    {error && <ErrorBox error={error} />}
    <Loading q={q} lines={3}>{(list) => none ? <p>This team has no playbooks yet. <button type="button" className="wk-textbtn" onClick={() => { onClose(); go('/work/playbooks/new') }}>Write the first one</button></p> : <div className="col wk-form" onKeyDown={(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void start() } }}>
      <Field label="Playbook">{(a) => <Select {...a} value={p?.id ?? ''} onChange={(e) => setPick(e.target.value)}>{list.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}</Select>}</Field>
      <Field label="Name" error={error?.fields.name}>{(a) => <Input {...a} autoFocus required value={value} onChange={(e) => setName(e.target.value)} onFocus={(e) => e.target.select()} />}</Field>
      <Field label="Summary (optional)">{(a) => <TextArea {...a} rows={3} value={summary} onChange={(e) => setSummary(e.target.value)} />}</Field>
      <div className="field"><span className="label">Owner</span><Person id={owner} teamId={teamId!} label="Owner" onPick={setOwner} /></div>
    </div>}</Loading>
  </Dialog>
}
