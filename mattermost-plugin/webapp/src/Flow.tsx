// The stages an upgrade goes through, and who does each step.
import React from 'react'
import { api, fullName, mattermost, remember, useDebounced, useDraft, useLoad, useNames, type User } from './api'
import { Button, Dialog, ErrorText, Field, useAction } from './ui'
import { fromQuirk, slug, type Flow, type Stage } from './words'

const list = (s: string) => s.split(',').map((x) => x.trim()).filter(Boolean)
type Channel = { id: string; display_name: string; type: string; delete_at: number }

export function FlowDialog({ teamId, flow, openCount, onClose }: { teamId: string; flow: Flow; openCount: number; onClose: (saved: boolean) => void }) {
  // The whole form is one draft, so a reload or a closed panel loses nothing. quirk is null while that box is shut.
  const [form, setForm, clear] = useDraft(teamId + ':flow', { f: flow, statuses: flow.approvedStatuses.join(', '), envs: Object.fromEntries(flow.stages.map((s) => [s.id, s.environments.join(', ')])) as Record<string, string>, quirk: null as string | null, read: false })
  const { f, statuses, envs, quirk } = form
  const a = useAction(); const name = useNames(f.roles.flatMap((r) => r.userIds))
  const channels = useLoad(teamId, async () => (await mattermost<Channel[]>(`/users/me/teams/${teamId}/channels`)).filter((c) => (c.type === 'O' || c.type === 'P') && !c.delete_at).sort((x, y) => x.display_name.localeCompare(y.display_name)), () => false)
  const put = (p: Partial<Flow>) => setForm({ ...form, f: { ...f, ...p } })
  const stage = (i: number, p: Partial<Stage>) => put({ stages: f.stages.map((s, n) => (n === i ? { ...s, ...p } : s)) })
  const move = (i: number, d: number) => { const l = [...f.stages]; const [x] = l.splice(i, 1); l.splice(i + d, 0, x); put({ stages: l }) }
  const people = (i: number, userIds: string[]) => put({ roles: f.roles.map((r, n) => (n === i ? { ...r, userIds } : r)) })
  /** Renaming a role, or removing it (to is null), follows it to every place that names it. */
  const retarget = (i: number, to: string | null) => {
    const old = f.roles[i].name; const re = (r: string) => (old && r === old ? (to ?? '') : r)
    put({ ticketRole: re(f.ticketRole), approvedRole: re(f.approvedRole), roles: to === null ? f.roles.filter((_, n) => n !== i) : f.roles.map((r, n) => (n === i ? { ...r, name: to } : r)), stages: f.stages.map((s) => ({ ...s, pauseRole: re(s.pauseRole), upgradeRole: re(s.upgradeRole), signoffs: s.signoffs.map((g) => ({ ...g, role: re(g.role) })) })) })
  }
  const close = (saved: boolean) => { clear(); onClose(saved) }
  const save = () => a.run(async () => { await api(`/teams/${teamId}/flow`, 'PUT', { ...f, approvedStatuses: list(statuses), stages: f.stages.map((s) => ({ ...s, environments: list(envs[s.id] ?? '') })) }); close(true) })
  const take = () => a.run(async () => { const n = fromQuirk(quirk ?? '', f); setForm({ f: n, statuses: n.approvedStatuses.join(', '), envs: Object.fromEntries(n.stages.map((s) => [s.id, s.environments.join(', ')])), quirk: null, read: true }) })
  const role = (label: string, value: string, on: (v: string) => void) => <select aria-label={label} value={value} onChange={(e) => on(e.target.value)}><option value="">Anyone</option>{f.roles.filter((r) => r.name).map((r, i) => <option key={i} value={r.name}>{r.name}</option>)}</select>
  const removed = flow.stages.filter((s) => !f.stages.some((x) => x.id === s.id))
  return <Dialog title="Stages and roles" onClose={() => onClose(false)} onSubmit={() => void save()} footer={<><ErrorText error={a.error} /><Button onClick={() => close(false)}>Cancel</Button><Button type="submit" kind="primary" busy={a.busy}>Save</Button></>}>
    {quirk === null ? <div><Button kind="link" onClick={() => setForm({ ...form, quirk: '' })}>Copy the stages from QUIRK</Button></div>
      : <div className="upg-box"><Field label="QUIRK configuration" hint="Paste config/quirk.json, or only its “upgrades” block."><textarea autoFocus rows={5} value={quirk} onChange={(e) => setForm({ ...form, quirk: e.target.value })} /></Field><div className="upg-row"><Button onClick={() => void take()} disabled={!quirk.trim()}>Read it</Button><Button kind="quiet" onClick={() => setForm({ ...form, quirk: null })}>Cancel</Button></div></div>}
    {form.read && <p role="status">Read from QUIRK. Add people to the roles, then save.</p>}
    <h3>Roles</h3><p className="upg-muted">A role says whose turn it is. It is not a lock: somebody else can mark a step, and the line says for whom.</p>
    {f.roles.map((r, i) => <div key={i} className="upg-box">
      <div className="upg-row"><input aria-label="Role name" placeholder="Lab manager" value={r.name} onChange={(e) => retarget(i, e.target.value)} /><Button kind="quiet" aria-label={`Remove the role ${r.name}`} onClick={() => retarget(i, null)}>Remove</Button></div>
      <div className="upg-row">{r.userIds.map((u) => <span key={u} className="upg-chip">{name(u)}<button type="button" aria-label={`Remove ${name(u)}`} onClick={() => people(i, r.userIds.filter((x) => x !== u))}>✕</button></span>)}</div>
      <PeoplePicker teamId={teamId} role={r.name} onPick={(id) => { if (!r.userIds.includes(id)) people(i, [...r.userIds, id]) }} />
    </div>)}
    <div><Button onClick={() => put({ roles: [...f.roles, { name: '', userIds: [] }] })}>Add a role</Button></div>
    <h3>Request</h3>
    <Field label="Who files the ticket">{role('Who files the ticket', f.ticketRole, (v) => put({ ticketRole: v }))}</Field>
    <Field label="Who approves">{role('Who approves', f.approvedRole, (v) => put({ approvedRole: v }))}</Field>
    <Field label="Jira statuses that mean approved" hint="Separate them with commas. When the ticket reaches one, the line moves by itself." error={a.error?.fields.approvedStatuses}><input value={statuses} onChange={(e) => setForm({ ...form, statuses: e.target.value })} /></Field>
    <h3>Stages, in the order you upgrade them</h3>
    {f.stages.map((s, i) => <div key={s.id} className="upg-box">
      <div className="upg-row"><input aria-label="Stage name" value={s.name} onChange={(e) => stage(i, { name: e.target.value })} />
        <Button kind="quiet" disabled={!i} aria-label={`Move ${s.name} up`} onClick={() => move(i, -1)}>Up</Button><Button kind="quiet" disabled={i === f.stages.length - 1} aria-label={`Move ${s.name} down`} onClick={() => move(i, 1)}>Down</Button><Button kind="quiet" disabled={f.stages.length === 1} aria-label={`Remove ${s.name}`} onClick={() => put({ stages: f.stages.filter((_, n) => n !== i) })}>Remove</Button></div>
      <Field label="Environments that report their version" hint="Separate them with commas. Leave empty and people mark the upgrade."><input placeholder="dev1, dev2" value={envs[s.id] ?? ''} onChange={(e) => setForm({ ...form, envs: { ...envs, [s.id]: e.target.value } })} /></Field>
      <Field label="What a pause is called"><input value={s.pauseName} onChange={(e) => stage(i, { pauseName: e.target.value })} /></Field>
      <Field label="Who pauses">{role('Who pauses', s.pauseRole, (v) => stage(i, { pauseRole: v }))}</Field>
      <Field label="Who upgrades">{role('Who upgrades', s.upgradeRole, (v) => stage(i, { upgradeRole: v }))}</Field>
      {s.signoffs.map((g, j) => <div key={g.id} className="upg-row"><input aria-label="Sign-off" placeholder="Security sign-off" value={g.name} onChange={(e) => stage(i, { signoffs: s.signoffs.map((x, n) => (n === j ? { ...x, name: e.target.value } : x)) })} />{role('Who signs off', g.role, (v) => stage(i, { signoffs: s.signoffs.map((x, n) => (n === j ? { ...x, role: v } : x)) }))}<Button kind="quiet" aria-label={`Remove the sign-off ${g.name}`} onClick={() => stage(i, { signoffs: s.signoffs.filter((_, n) => n !== j) })}>Remove</Button></div>)}
      <div><Button kind="quiet" onClick={() => stage(i, { signoffs: [...s.signoffs, { id: slug('signoff', s.signoffs.map((x) => x.id)), name: '', role: '' }] })}>Add a sign-off before the pause</Button></div>
    </div>)}
    <div><Button onClick={() => put({ stages: [...f.stages, { id: slug('stage', [...f.stages, ...flow.stages].map((s) => s.id)), name: '', environments: [], pauseName: 'PAUSE', pauseRole: '', upgradeRole: '', signoffs: [] }] })}>Add a stage</Button></div>
    {removed.length > 0 && openCount > 0 && <p className="upg-warn"><span className="upg-sign">▲</span> Removing {removed.map((s) => s.name).join(', ')} takes its steps off every open upgrade. The history keeps them.</p>}
    <Field label="Post updates to" hint="Each upgrade gets one thread there, and whoever is next is mentioned in it." error={channels.error?.message ?? a.error?.fields.channelId}>
      <select value={f.channelId} onChange={(e) => put({ channelId: e.target.value })}><option value="">No channel, direct messages only</option>
        {f.channelId && !channels.data?.some((c) => c.id === f.channelId) && <option value={f.channelId}>A channel you are not in</option>}
        {channels.data?.map((c) => <option key={c.id} value={c.id}>{c.display_name}</option>)}</select></Field>
  </Dialog>
}

function PeoplePicker({ teamId, role, onPick }: { teamId: string; role: string; onPick: (id: string) => void }) {
  const [text, setText] = React.useState(''); const term = useDebounced(text.trim())
  const found = useLoad(term, async () => {
    if (!term) return []
    const l = (await mattermost<{ users: User[] }>(`/users/autocomplete?in_team=${teamId}&name=${encodeURIComponent(term)}`)).users.filter((u) => !u.roles?.includes('system_guest'))
    remember(l)
    return l
  }, () => false)
  return <div>
    <input type="search" aria-label={`Add a person to ${role || 'this role'}`} placeholder="Add a person" value={text} onChange={(e) => setText(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') e.preventDefault() }} />
    <ErrorText error={found.error} />
    {term && found.data && <ul className="upg-options">{found.data.slice(0, 8).map((u) => <li key={u.id}><button type="button" onClick={() => { onPick(u.id); setText('') }}>{fullName(u)} <span className="upg-muted">@{u.username}</span></button></li>)}{!found.data.length && <li className="upg-muted">Nobody by that name.</li>}</ul>}
  </div>
}
