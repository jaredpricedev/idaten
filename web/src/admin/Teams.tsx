import { useState } from 'react'
import { api, type List } from '@/api/client'
import type { Channel, ID, Team } from '@/api/types'
import { Button, Dialog, Field, Input, Pill, Select, TextArea, ask, toast } from '@/ui'
import { can, useStore } from '@/state/store'
import { Failed, Load, Wait, fail, useDebounced, useLoad } from '@/shell/hooks'
import { More, ReadOnly, Section, Table, usePaged } from './lib'

type AdminChannel = Channel & { memberCount: number }
const days = (s: string) => (s.trim() ? Number(s) : null)

export function Teams() {
  const teams = useLoad(() => api.get<List<Team>>('/admin/teams').then((r) => r.items), [])
  const [q, setQ] = useState('')
  const channels = usePaged<AdminChannel>('/admin/channels', { q: useDebounced(q.trim(), 250), limit: '50' })
  const [team, setTeam] = useState<Team | null>(null)
  const [channel, setChannel] = useState<AdminChannel | null>(null)
  const name = (id: ID | null) => teams.data?.find((t) => t.id === id)?.name ?? ''
  return <Section title="Teams and channels" intro="Direct and group messages are private conversations and are not listed.">
    <h3>Teams</h3>
    <Load from={teams} lines={3}>{(l) => <Table label="Teams" head={['Team', 'Address', 'Joining', 'Members', 'Messages kept']} empty={!l.length && 'No teams yet.'}>
      {l.map((t) => <tr key={t.id}><td><button type="button" className="adm-link" onClick={() => setTeam(t)}>{t.name}</button>{t.archivedAt && <> <Pill tone="warn">Archived</Pill></>}</td>
        <td className="mono">{t.slug}</td><td>{t.open ? 'Anyone can join' : 'Invitation only'}</td><td className="num">{t.memberCount}</td><td>{t.retentionDays ? `${t.retentionDays} days` : 'Server default'}</td></tr>)}
    </Table>}</Load>
    <h3>Channels</h3>
    <div className="adm-filters"><Input type="search" aria-label="Search channels" placeholder="Channel name or purpose" value={q} onChange={(e) => setQ(e.target.value)} /></div>
    {channels.error ? <Failed error={channels.error} retry={channels.reload} /> : !channels.items ? <Wait /> : <>
      <Table label="Channels" head={['Channel', 'Team', 'Type', 'Marking', 'Members', 'Messages kept']} empty={!channels.items.length && 'No channel matches.'}>
        {channels.items.map((c) => <tr key={c.id}><td><button type="button" className="adm-link" onClick={() => setChannel(c)}>{c.name}</button>{c.archivedAt && <> <Pill tone="warn">Archived</Pill></>}</td>
          <td>{name(c.teamId)}</td><td>{c.kind === 'private' ? 'Private' : 'Public'}</td><td><Marking id={c.classification} /></td><td className="num">{c.memberCount}</td><td>{c.retentionDays ? `${c.retentionDays} days` : 'Inherited'}</td></tr>)}
      </Table>
      <More next={channels.next} busy={channels.busy} onClick={channels.more} />
    </>}
    {team && <TeamDialog team={team} onClose={() => setTeam(null)} onDone={() => { setTeam(null); teams.reload() }} />}
    {channel && <ChannelDialog channel={channel} team={name(channel.teamId)} onClose={() => setChannel(null)} onDone={() => { setChannel(null); channels.reload() }} />}
  </Section>
}

function Marking({ id }: { id: string }) {
  const m = useStore((s) => s.settings?.classification.markings.find((x) => x.key === id))
  // Marking colours are policy set by an administrator, so they are used as given.
  return m ? <span className="adm-marking" style={{ background: m.background, color: m.color }}>{m.label}</span> : <span className="muted">None</span>
}

function TeamDialog({ team, onClose, onDone }: { team: Team; onClose: () => void; onDone: () => void }) {
  const [name, setName] = useState(team.name)
  const [description, setDescription] = useState(team.description)
  const [open, setOpen] = useState(team.open)
  const [keep, setKeep] = useState(team.retentionDays ? String(team.retentionDays) : '')
  const retention = can('compliance.manage')
  const save = async () => {
    const changed = days(keep) !== team.retentionDays
    if (changed && days(keep) && !(await ask({ title: 'Change how long messages are kept?', body: `Messages in ${team.name} older than ${keep} days are permanently deleted, except where a channel sets its own period or a legal hold applies.`, action: 'Change retention', danger: true }))) return
    try { await api.patch('/teams/' + team.id, { name, description, open, ...(changed && { retentionDays: days(keep) }) }); toast('Team saved'); onDone() } catch (e) { fail(e) }
  }
  return <Dialog open onClose={onClose} title={team.name} onSubmit={save} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit">Save team</Button></>}>
    <Field label="Name">{(a) => <Input {...a} required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
    <Field label="Description">{(a) => <TextArea {...a} rows={2} value={description} onChange={(e) => setDescription(e.target.value)} />}</Field>
    <label className="adm-check"><input type="checkbox" checked={open} onChange={(e) => setOpen(e.target.checked)} />Anyone on this server can join</label>
    <Field label="Keep messages for (days)" hint={retention ? 'Empty uses the server default.' : 'Only a compliance officer can change this.'}>{(a) => <Input {...a} type="number" min={1} value={keep} disabled={!retention} onChange={(e) => setKeep(e.target.value)} />}</Field>
  </Dialog>
}

function ChannelDialog({ channel: c, team, onClose, onDone }: { channel: AdminChannel; team: string; onClose: () => void; onDone: () => void }) {
  const markings = useStore((s) => s.settings?.classification.markings) ?? []
  const [marking, setMarking] = useState(c.classification)
  const [keep, setKeep] = useState(c.retentionDays ? String(c.retentionDays) : '')
  const retention = can('compliance.manage')
  const save = async () => {
    const body: Record<string, unknown> = {}
    if (marking !== c.classification) body.classification = marking
    if (days(keep) !== c.retentionDays) body.retentionDays = days(keep)
    if (body.retentionDays && !(await ask({ title: 'Change how long messages are kept?', body: `Messages in ${c.name} older than ${keep} days are permanently deleted unless a legal hold applies.`, action: 'Change retention', danger: true }))) return
    try { if (Object.keys(body).length) await api.patch('/channels/' + c.id, body); toast('Channel saved'); onDone() } catch (e) { fail(e) }
  }
  const archive = async () => {
    const on = !c.archivedAt
    if (on && !(await ask({ title: `Archive ${c.name}?`, body: 'Nobody can post in it until it is restored. Its history stays.', action: 'Archive channel', danger: true }))) return
    try { await api.post(`/channels/${c.id}/${on ? 'archive' : 'unarchive'}`); onDone() } catch (e) { fail(e) }
  }
  return <Dialog open onClose={onClose} title={c.name} onSubmit={save} footer={<><Button kind="danger" onClick={archive}>{c.archivedAt ? 'Restore channel' : 'Archive channel'}</Button><span className="grow" /><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" disabled={!!c.archivedAt}>Save channel</Button></>}>
    <p className="muted small">{c.kind === 'private' ? 'Private' : 'Public'} channel in {team}, {c.memberCount} members. {c.purpose}</p>
    {!c.archivedAt && !can('teams.manage') && <ReadOnly>Changing a channel needs you to be its admin, a team admin, or to manage all teams.</ReadOnly>}
    <Field label="Classification marking">{(a) => <Select {...a} value={marking} onChange={(e) => setMarking(e.target.value)}><option value="">None</option>{markings.map((m) => <option key={m.key} value={m.key}>{m.label}</option>)}</Select>}</Field>
    <Field label="Keep messages for (days)" hint={retention ? 'Empty inherits from the team or server.' : 'Only a compliance officer can change this.'}>{(a) => <Input {...a} type="number" min={1} value={keep} disabled={!retention} onChange={(e) => setKeep(e.target.value)} />}</Field>
  </Dialog>
}
