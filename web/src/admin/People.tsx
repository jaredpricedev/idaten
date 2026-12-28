import { useEffect, useState } from 'react'
import { api } from '@/api/client'
import type { AdminUser, Role } from '@/api/types'
import { Avatar, Button, Dialog, Field, Input, Pill, Select, Switch, TextArea, ask, toast } from '@/ui'
import { can, useMe } from '@/state/store'
import { Failed, Wait, useDebounced, useLoad, fail } from '@/shell/hooks'
import { ago, full, stamp } from '@/lib/time'
import { More, ReadOnly, Section, Table, confirmLeave, useGuard, usePaged, words } from './lib'

type Person = AdminUser & { managedBy?: string }
const source: Record<string, string> = { oidc: 'Keycloak', local: 'Local', bot: 'Bot', import: 'Imported' }

export function People() {
  const [q, setQ] = useState('')
  const [filter, setFilter] = useState('active')
  const [open, setOpen] = useState<Person | null>(null)
  const list = usePaged<Person>('/admin/users', { q: useDebounced(q.trim(), 250), filter, limit: '50' })
  return <Section title="People">
    <div className="adm-filters">
      <Input type="search" aria-label="Search people" placeholder="Name, username or email" value={q} onChange={(e) => setQ(e.target.value)} />
      <Select aria-label="Show" value={filter} onChange={(e) => setFilter(e.target.value)}>
        <option value="active">Active</option><option value="all">Everyone</option><option value="deactivated">Deactivated</option><option value="guests">Guests</option><option value="admins">With admin roles</option>
      </Select>
    </div>
    {list.error ? <Failed error={list.error} retry={list.reload} /> : !list.items ? <Wait /> : <>
      <Table label="People" head={['Name', 'Email', 'Sign-in', 'Status', 'Last active', 'Sessions']} empty={!list.items.length && 'Nobody matches. Change the search or the filter.'}>
        {list.items.map((u) => <tr key={u.id}>
          <td><button type="button" className="adm-link" onClick={() => setOpen(u)}><Avatar user={u} size={22} /><span>{u.displayName || u.username}<span className="muted"> @{u.username}</span></span></button></td>
          <td>{u.email}</td><td>{source[u.authSource] ?? u.authSource}</td>
          <td><div className="adm-pills">{u.deactivatedAt ? <Pill tone="danger">Deactivated</Pill> : u.isGuest ? <Pill tone="warn">Guest</Pill> : 'Active'}{u.roles.map((r) => <Pill key={r}>{r.replace(/_/g, ' ')}</Pill>)}</div></td>
          <td title={u.lastActiveAt ? full(u.lastActiveAt) : undefined}>{u.lastActiveAt ? stamp(u.lastActiveAt) : 'Never'}</td><td className="num">{u.sessionCount}</td>
        </tr>)}
      </Table>
      <More next={list.next} busy={list.busy} onClick={list.more} />
    </>}
    {open && <Detail key={open.id} person={open} onClose={() => setOpen(null)} onSaved={(u) => { setOpen(u); list.replace((l) => l.map((x) => (x.id === u.id ? u : x))) }} />}
  </Section>
}

const attrText = (a: Record<string, string[]>) => Object.entries(a).map(([k, v]) => `${k}: ${v.join(', ')}`).join('\n')
const attrParse = (s: string) => Object.fromEntries(s.split('\n').map((l) => l.split(/:(.*)/s)).filter(([k, v]) => k.trim() && v !== undefined).map(([k, v]) => [k.trim(), words(v)]))

function Detail({ person: u, onClose, onSaved }: { person: Person; onClose: () => void; onSaved: (u: Person) => void }) {
  const me = useMe()
  const root = me.roles.includes('system_admin')
  const edit = can('users.manage')
  const managed = u.managedBy || (u.authSource === 'oidc' ? 'Keycloak' : '')
  const roles = useLoad(() => (can('roles.manage') ? api.get<{ items: Role[] }>('/admin/roles').then((r) => r.items) : Promise.resolve(null)), [])
  const [chosen, setChosen] = useState(u.roles)
  const [guest, setGuest] = useState(u.isGuest)
  const [attrs, setAttrs] = useState(attrText(u.attributes))
  const [busy, setBusy] = useState(false)
  useEffect(() => { setChosen(u.roles); setGuest(u.isGuest); setAttrs(attrText(u.attributes)) }, [u])
  const rolesChanged = [...chosen].sort().join() !== [...u.roles].sort().join()
  const attrsChanged = JSON.stringify(attrParse(attrs)) !== JSON.stringify(u.attributes)
  const dirty = rolesChanged || guest !== u.isGuest || attrsChanged
  useGuard(dirty)

  const patch = async (body: Record<string, unknown>, done: string) => {
    setBusy(true)
    try { onSaved(await api.patch<Person>('/admin/users/' + u.id, body)); toast(done) } catch (e) { fail(e) }
    setBusy(false)
  }
  const save = () => patch({ ...(rolesChanged && { roles: chosen }), ...(guest !== u.isGuest && { isGuest: guest }), ...(attrsChanged && { attributes: attrParse(attrs) }) }, 'Saved')
  const signOut = async () => {
    if (!(await ask({ title: `Sign ${u.displayName || u.username} out everywhere?`, body: 'Every browser and app session ends now. Personal access tokens keep working.', action: 'Sign out' }))) return
    try { await api.post(`/admin/users/${u.id}/sign-out`); onSaved({ ...u, sessionCount: 0 }); toast('Signed out') } catch (e) { fail(e) }
  }
  const active = async () => {
    const off = !u.deactivatedAt
    if (off && !(await ask({ title: `Deactivate ${u.displayName || u.username}?`, body: 'They are signed out, cannot sign in again, and their bots stop working. Their messages stay.', action: 'Deactivate account', danger: true }))) return
    await patch({ deactivated: off }, off ? 'Account deactivated' : 'Account reactivated')
  }
  const close = async () => { if (await confirmLeave()) onClose() }

  return <Dialog open onClose={close} title={u.displayName || u.username} width={640}
    footer={<><Button onClick={close}>Close</Button>{edit && <Button kind="primary" disabled={!dirty} busy={busy} onClick={save}>Save changes</Button>}</>}>
    {!edit && <ReadOnly>You can see this account but not change it. That needs the permission to manage accounts.</ReadOnly>}
    <dl className="adm-facts">
      <div><dt>Username</dt><dd>@{u.username}</dd></div><div><dt>Email</dt><dd>{u.email}</dd></div>
      {u.title && <div><dt>Title</dt><dd>{u.title}</dd></div>}
      <div><dt>Sign-in</dt><dd>{source[u.authSource] ?? u.authSource}</dd></div>
      <div><dt>Created</dt><dd>{full(u.createdAt)}</dd></div>
      <div><dt>Last active</dt><dd>{u.lastActiveAt ? ago(u.lastActiveAt) : 'Never'}</dd></div>
      <div><dt>Groups</dt><dd>{u.groups.join(', ') || 'None'}</dd></div>
      <div><dt>Open sessions</dt><dd>{u.sessionCount}</dd></div>
    </dl>
    {managed && <ReadOnly>{managed} manages this account. Roles, guest status and attributes it sends are written again at the next sign-in, so change them in {managed} to make them last.</ReadOnly>}
    <fieldset className="adm-fieldset" disabled={!edit || !root}>
      <legend>Roles</legend>
      {!root && <p className="muted small">Only a system admin can grant or remove roles.</p>}
      {roles.data ? roles.data.map((r) => <label key={r.name} className="adm-check"><input type="checkbox" checked={chosen.includes(r.name)} onChange={(e) => setChosen(e.target.checked ? [...chosen, r.name] : chosen.filter((x) => x !== r.name))} />{r.displayName}</label>)
        : <p className="small">{u.roles.join(', ') || 'No roles'}</p>}
    </fieldset>
    <div className="adm-switch"><Switch label="Guest account" checked={guest} disabled={!edit} onChange={setGuest} /><span><strong>Guest account</strong><span className="muted small"> sees only the channels they are added to</span></span></div>
    <Field label="Attributes" hint="One per line, as name: value, value. Channel access rules use these.">
      {(a) => <TextArea {...a} rows={3} className="mono" value={attrs} readOnly={!edit} onChange={(e) => setAttrs(e.target.value)} />}</Field>
    {edit && <div className="adm-actions">
      <Button onClick={signOut} disabled={!u.sessionCount}>Sign out everywhere</Button>
      {u.id !== me.id && <Button kind="danger" onClick={active}>{u.deactivatedAt ? 'Reactivate account' : 'Deactivate account'}</Button>}
    </div>}
  </Dialog>
}
