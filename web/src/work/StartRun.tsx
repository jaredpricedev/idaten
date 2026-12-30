import { useState } from 'react'
import { useLocation } from 'wouter'
import { api, Failure, type List } from '@/api/client'
import type { ID, Message, Playbook, RunDetail, Upgrade } from '@/api/types'
import { plainText } from '@/lib/markdown'
import { openPanel } from '@/state/panel'
import { myTeamIn, useStore } from '@/state/store'
import { Button, Dialog, Field, Input, Select, TextArea, toast } from '@/ui'
import { ErrorBox, Loading, Person, useLoad, useTeam } from './common'

export function StartRun({ playbookId, messageId, onClose }: { playbookId?: ID; messageId?: ID; onClose: () => void }) {
  const [team] = useTeam()
  const [, go] = useLocation()
  const me = useStore((s) => s.me!.id)
  const viewing = useStore((s) => (s.viewing ? s.channels[s.viewing] : undefined))
  // The playbook decides the team; otherwise the channel on screen, then the team picked under Work.
  const named = useLoad(playbookId ?? null, () => api.get<Playbook>('/playbooks/' + playbookId))
  const teamId = named.data?.teamId ?? myTeamIn(viewing) ?? team?.id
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

/** Start the playbook of an upgrade step. A step has one run under way, so if there is one already, this leads to it. */
export function StartStepRun({ upgradeId, step, onClose }: { upgradeId: ID; step: string; onClose: () => void }) {
  const [, go] = useLocation()
  const q = useLoad(upgradeId + step, () => api.get<Upgrade>('/upgrades/' + upgradeId))
  const s = q.data?.steps.find((x) => x.id === step)
  const [name, setName] = useState<string | null>(null); const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  const value = name ?? s?.playbook?.runName ?? ''
  const open = (run: { id: ID; channelId: ID | null }) => { onClose(); if (run.channelId) { go('/c/' + run.channelId); openPanel({ kind: 'run', runId: run.id }) } else go('/work/runs/' + run.id) }
  const under = s?.run?.status === 'active' ? s.run : null
  const start = async () => {
    if (under?.canOpen) return void (onClose(), go('/work/runs/' + under.id))
    if (s?.offer !== 'start' || !value.trim() || busy) return
    setBusy(true); setError(undefined)
    try { const run = await api.post<RunDetail>(`/upgrades/${upgradeId}/runs`, { step, name: value.trim() }); toast('Run started: ' + run.name); open(run) } catch (e) { setError(e as Failure); void q.reload() } finally { setBusy(false) }
  }
  return <Dialog open onClose={onClose} title="Start the playbook" width={520} onSubmit={start}
    footer={<><Button onClick={onClose}>{s && s.offer !== 'start' && !under?.canOpen ? 'Close' : 'Cancel'}</Button>{under?.canOpen ? <Button type="submit" kind="primary">Open the run</Button> : s?.offer === 'start' && <Button type="submit" kind="primary" busy={busy} disabled={!value.trim()}>Start run</Button>}</>}>
    {error && <ErrorBox error={error} />}
    <Loading q={q} lines={3}>{(u) => under ? <p>A run for this step is already under way{under.canOpen ? <>: <strong>{under.name}</strong>.</> : ' in a channel you are not in. Ask its owner to add you.'} <span className="row">Owner <Person id={under.ownerId} teamId={u.teamId} /></span></p>
      : s?.offer !== 'start' ? <p>{s?.playbook?.removed ? 'The playbook was removed.' : s?.state === 'done' ? `${s.label} is already done.` : 'There is nothing to start at this step now. Open the upgrade to see where the line is.'}</p>
        : <div className="col wk-form">
          <p className="small muted">Playbook: {s.playbook!.name}. You will own the run.</p>
          <Field label="Name" error={error?.fields.name}>{(a) => <Input {...a} autoFocus required value={value} onChange={(e) => setName(e.target.value)} onFocus={(e) => e.target.select()} />}</Field>
        </div>}</Loading>
  </Dialog>
}
