import { useState } from 'react'
import { Plus, Trash2 } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { Group, GroupLink, ID, Role, Team, User } from '@/api/types'
import { Button, Dialog, Field, IconButton, Input, Pill, Select, ask, toast } from '@/ui'
import { can, useMe } from '@/state/store'
import { Failed, Load, Wait, fail, useDebounced, useLoad } from '@/shell/hooks'
import { ChannelPicker, PeoplePicker, ReadOnly, Section, Table, type Pick } from './lib'

export function Groups() {
  const [q, setQ] = useState('')
  const search = useDebounced(q.trim(), 250)
  const list = useLoad(() => api.get<List<Group>>('/admin/groups', { q: search }).then((r) => r.items), [search])
  const [open, setOpen] = useState<Group | null>(null)
  const [adding, setAdding] = useState(false)
  return <Section title="Groups" actions={<Button kind="primary" small onClick={() => setAdding(true)}><Plus size={15} />New group</Button>}
    intro="A group can be mentioned, and its links put members into teams, channels and roles. Link a Keycloak group to keep membership in step at each sign-in.">
    <div className="adm-filters"><Input type="search" aria-label="Search groups" placeholder="Group name" value={q} onChange={(e) => setQ(e.target.value)} /></div>
    <Load from={list}>{(groups) => <Table label="Groups" head={['Group', 'Mention', 'Members from', 'Members']} empty={!groups.length && 'No groups yet. Create one, or link a Keycloak group path.'}>
      {groups.map((g) => <tr key={g.id}>
        <td><button type="button" className="adm-link" onClick={() => setOpen(g)}>{g.displayName}</button></td>
        <td className="mono">{g.mentionable ? '@' + g.name : <span className="muted">Off</span>}</td>
        <td>{g.source === 'oidc' ? <>Keycloak <span className="mono muted">{g.externalId}</span></> : 'Managed here'}</td>
        <td className="num">{g.memberCount}</td>
      </tr>)}
    </Table>}</Load>
    {adding && <NewGroup onClose={() => setAdding(false)} onDone={(g) => { setAdding(false); list.reload(); setOpen(g) }} />}
    {open && <Detail key={open.id} group={open} onClose={() => { setOpen(null); list.reload() }} />}
  </Section>
}

function NewGroup({ onClose, onDone }: { onClose: () => void; onDone: (g: Group) => void }) {
  const [display, setDisplay] = useState('')
  const [name, setName] = useState('')
  const [external, setExternal] = useState('')
  const [busy, setBusy] = useState(false)
  const slug = name || display.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '')
  const create = async () => {
    setBusy(true)
    try { onDone(await api.post<Group>('/admin/groups', { name: slug, displayName: display, externalId: external })) } catch (e) { fail(e); setBusy(false) }
  }
  return <Dialog open onClose={onClose} title="New group" onSubmit={create} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" busy={busy} disabled={!slug}>Create group</Button></>}>
    <Field label="Name">{(a) => <Input {...a} autoFocus required value={display} onChange={(e) => setDisplay(e.target.value)} />}</Field>
    <Field label="Mention name" hint="People type @ and this to notify the group.">{(a) => <Input {...a} value={slug} onChange={(e) => setName(e.target.value)} />}</Field>
    <Field label="Keycloak group path (optional)" hint="For example /platform/oncall. Membership then comes from Keycloak and cannot be edited here.">{(a) => <Input {...a} value={external} onChange={(e) => setExternal(e.target.value)} />}</Field>
  </Dialog>
}

function Detail({ group, onClose }: { group: Group; onClose: () => void }) {
  const [g, setG] = useState(group)
  const [display, setDisplay] = useState(g.displayName)
  const [name, setName] = useState(g.name)
  const [mentionable, setMentionable] = useState(g.mentionable)
  const members = useLoad(() => api.get<List<User>>(`/groups/${g.id}/members`).then((r) => r.items), [g.id])
  const links = useLoad(() => api.get<List<GroupLink>>(`/admin/groups/${g.id}/links`).then((r) => r.items), [g.id])
  const [adding, setAdding] = useState<Pick[]>([])
  const dirty = display !== g.displayName || name !== g.name || mentionable !== g.mentionable
  const save = async () => { try { setG({ ...g, ...(await api.patch<Group>('/admin/groups/' + g.id, { displayName: display, name, mentionable })) }); toast('Saved') } catch (e) { fail(e) } }
  const setMembers = async (ids: ID[]) => { try { await api.put(`/admin/groups/${g.id}/members`, { userIds: ids }); members.reload(); setAdding([]) } catch (e) { fail(e) } }
  const remove = async () => {
    if (!(await ask({ title: `Delete ${g.displayName}?`, body: 'People keep their accounts but lose whatever this group’s links gave them.', action: 'Delete group', danger: true }))) return
    try { await api.del('/admin/groups/' + g.id); onClose() } catch (e) { fail(e) }
  }
  return <Dialog open onClose={onClose} title={g.displayName} width={640} footer={<><Button kind="danger" onClick={remove}>Delete group</Button><span className="grow" /><Button onClick={onClose}>Close</Button><Button kind="primary" disabled={!dirty} onClick={save}>Save changes</Button></>}>
    <div className="adm-pair">
      <Field label="Name">{(a) => <Input {...a} value={display} onChange={(e) => setDisplay(e.target.value)} />}</Field>
      <Field label="Mention name">{(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} />}</Field>
    </div>
    <label className="adm-check"><input type="checkbox" checked={mentionable} onChange={(e) => setMentionable(e.target.checked)} />People can mention this group</label>

    <h3>What members get</h3>
    <Load from={links} lines={2}>{(l) => <ul className="adm-rows">
      {l.map((x) => <li key={x.id}><Pill>{x.kind}</Pill><span className="grow">{x.targetName}{x.asAdmin && ', as admin'}</span>
        <IconButton label={`Remove the link to ${x.targetName}`} onClick={async () => { try { await api.del('/admin/group-links/' + x.id); links.reload() } catch (e) { fail(e) } }}><Trash2 size={15} /></IconButton></li>)}
      {!l.length && <li className="muted small">No links. Members get nothing extra.</li>}
    </ul>}</Load>
    <NewLink groupId={g.id} onDone={links.reload} />

    <h3>Members</h3>
    {g.source === 'oidc' && <ReadOnly>Keycloak manages this list. Change the group <span className="mono">{g.externalId}</span> in Keycloak; it applies at each person’s next sign-in.</ReadOnly>}
    {members.error ? <Failed error={members.error} retry={members.reload} /> : !members.data ? <Wait lines={2} /> : <>
      {g.source === 'custom' && <><PeoplePicker label="Add people" chosen={adding} onChange={setAdding} />
        {!!adding.length && <div><Button small kind="primary" onClick={() => setMembers([...members.data!.map((m) => m.id), ...adding.map((a) => a.id)])}>Add {adding.length} to group</Button></div>}</>}
      <ul className="adm-rows">{members.data.map((m) => <li key={m.id}><span className="grow">{m.displayName || m.username} <span className="muted">@{m.username}</span></span>
        {g.source === 'custom' && <IconButton label={`Remove ${m.displayName || m.username}`} onClick={() => setMembers(members.data!.filter((x) => x.id !== m.id).map((x) => x.id))}><Trash2 size={15} /></IconButton>}</li>)}
        {!members.data.length && <li className="muted small">Nobody is in this group yet.</li>}</ul>
    </>}
  </Dialog>
}

function NewLink({ groupId, onDone }: { groupId: ID; onDone: () => void }) {
  const me = useMe()
  const root = me.roles.includes('system_admin')
  const [kind, setKind] = useState<GroupLink['kind']>('team')
  const [target, setTarget] = useState('')
  const [channel, setChannel] = useState<Pick[]>([])
  const [asAdmin, setAsAdmin] = useState(false)
  const teams = useLoad(() => api.get<List<Team>>(can('teams.manage') ? '/admin/teams' : '/teams').then((r) => r.items), [])
  const roles = useLoad(() => (root ? api.get<List<Role>>('/admin/roles').then((r) => r.items) : Promise.resolve([])), [])
  const value = kind === 'channel' ? channel[0]?.id ?? '' : target
  const add = async () => {
    try { await api.post(`/admin/groups/${groupId}/links`, { kind, target: value, asAdmin }); setTarget(''); setChannel([]); setAsAdmin(false); onDone() } catch (e) { fail(e) }
  }
  return <div className="adm-inline">
    <Field label="Add a link to">{(a) => <Select {...a} value={kind} onChange={(e) => { setKind(e.target.value as GroupLink['kind']); setTarget('') }}>
      <option value="team">Team</option><option value="channel">Channel</option>{root && <option value="role">Role</option>}</Select>}</Field>
    {kind === 'channel' ? <ChannelPicker one label="Channel" chosen={channel} onChange={setChannel} />
      : <Field label={kind === 'team' ? 'Team' : 'Role'}>{(a) => <Select {...a} value={target} onChange={(e) => setTarget(e.target.value)}><option value="">Choose</option>
        {kind === 'team' ? teams.data?.map((t) => <option key={t.id} value={t.id}>{t.name}</option>) : roles.data?.map((r) => <option key={r.name} value={r.name}>{r.displayName}</option>)}</Select>}</Field>}
    {kind !== 'role' && <label className="adm-check"><input type="checkbox" checked={asAdmin} onChange={(e) => setAsAdmin(e.target.checked)} />As admin</label>}
    <Button disabled={!value} onClick={add}>Add link</Button>
  </div>
}
