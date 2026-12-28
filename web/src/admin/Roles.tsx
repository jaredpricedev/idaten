import { useState } from 'react'
import { Plus } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { Role } from '@/api/types'
import { Button, Dialog, Field, Input, ask, toast } from '@/ui'
import { can } from '@/state/store'
import { Load, fail, useLoad } from '@/shell/hooks'
import { ReadOnly, Section, Table, confirmLeave, useGuard } from './lib'

interface Permission { key: string; label: string }

export function Roles() {
  const q = useLoad(async () => {
    const [roles, perms] = await Promise.all([api.get<List<Role>>('/admin/roles'), api.get<List<Permission>>('/admin/permissions')])
    return { roles: roles.items, perms: perms.items }
  }, [])
  const [open, setOpen] = useState<Role | 'new' | null>(null)
  return <Section title="Roles" actions={<Button kind="primary" small onClick={() => setOpen('new')}><Plus size={15} />New role</Button>}
    intro="A role is a set of administrative permissions. Built-in roles cannot be changed.">
    <Load from={q}>{({ roles, perms }) => <>
      <Table label="Roles" head={['Role', 'Permissions', 'Type', 'People']}>
        {roles.map((r) => <tr key={r.name}>
          <td><button type="button" className="adm-link" onClick={() => setOpen(r)}>{r.displayName}</button></td>
          <td>{r.permissions.includes('*') ? 'Everything' : r.permissions.map((p) => perms.find((x) => x.key === p)?.label ?? p).join('; ') || 'None'}</td>
          <td className="adm-nowrap">{r.builtIn ? 'Built in' : 'Custom'}</td><td className="num">{r.memberCount}</td>
        </tr>)}
      </Table>
      {open && <Editor role={open === 'new' ? null : open} perms={perms} onClose={() => setOpen(null)} onDone={() => { setOpen(null); q.reload() }} />}
    </>}</Load>
  </Section>
}

function Editor({ role, perms, onClose, onDone }: { role: Role | null; perms: Permission[]; onClose: () => void; onDone: () => void }) {
  const [display, setDisplay] = useState(role?.displayName ?? '')
  const [chosen, setChosen] = useState(role?.permissions ?? [])
  const [busy, setBusy] = useState(false)
  const locked = !!role?.builtIn
  const dirty = !locked && (display !== (role?.displayName ?? '') || [...chosen].sort().join() !== [...(role?.permissions ?? [])].sort().join())
  useGuard(dirty)
  const name = role?.name ?? display.toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^_+|_+$/g, '').slice(0, 48)
  const close = async () => { if (await confirmLeave()) onClose() }
  const save = async () => {
    setBusy(true)
    try {
      const body = { name, displayName: display, permissions: chosen }
      await (role ? api.put('/admin/roles/' + role.name, body) : api.post('/admin/roles', body))
      toast('Role saved'); onDone()
    } catch (e) { fail(e); setBusy(false) }
  }
  const remove = async () => {
    if (!(await ask({ title: `Delete ${role!.displayName}?`, body: `${role!.memberCount} people lose this role.`, action: 'Delete role', danger: true }))) return
    try { await api.del('/admin/roles/' + role!.name); onDone() } catch (e) { fail(e) }
  }
  return <Dialog open onClose={close} title={role ? role.displayName : 'New role'} onSubmit={locked ? undefined : save}
    footer={<>{role && !locked && <Button kind="danger" onClick={remove}>Delete role</Button>}<span className="grow" /><Button onClick={close}>{locked ? 'Close' : 'Cancel'}</Button>{!locked && <Button kind="primary" type="submit" busy={busy} disabled={!name || !dirty}>Save role</Button>}</>}>
    {locked && <ReadOnly>This role is built in. Create a new role to combine permissions differently.</ReadOnly>}
    <Field label="Name" hint={!role && name ? `Saved as ${name}` : undefined}>{(a) => <Input {...a} value={display} readOnly={locked} required autoFocus={!role} onChange={(e) => setDisplay(e.target.value)} />}</Field>
    <fieldset className="adm-fieldset" disabled={locked}>
      <legend>Permissions</legend>
      {perms.map((p) => <label key={p.key} className="adm-check"><input type="checkbox" checked={chosen.includes('*') || chosen.includes(p.key)} disabled={!can(p.key)} onChange={(e) => setChosen(e.target.checked ? [...chosen, p.key] : chosen.filter((x) => x !== p.key))} />{p.label}</label>)}
    </fieldset>
  </Dialog>
}
