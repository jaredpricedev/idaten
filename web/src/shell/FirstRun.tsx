// The first screen of a new server, and of a person who is in no team yet.
import { useEffect, useState } from 'react'
import { Check } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { Group, ID, Team } from '@/api/types'
import { Button, Field, Input, Switch, toast } from '@/ui'
import { can, reloadTeam, savePrefs, useMe, useStore } from '@/state/store'
import { openDialog } from '@/state/panel'
import { fail, Load, useLoad } from './hooks'
import { go, switchTeam, useTeamId } from './nav'
import { showAround } from '@/guide/state'

/** True while Catch up should show the start instead of an empty list. */
export function useFirstRun() { const team = useTeamId(), setup = useStore((s) => s.me?.prefs.setupTeam); const here = useStore((s) => !!setup && s.teams[setup]?.role === 'admin'); return !team || here }

export function FirstRun() {
  const setup = useStore((s) => (s.me?.prefs.setupTeam ? s.teams[s.me.prefs.setupTeam] : undefined))
  return <div className="view-body scroll"><div className="page first">{setup?.role === 'admin' ? <Next team={setup} /> : <NoTeam />}</div></div>
}

function NoTeam() {
  const me = useMe(); const may = useStore((s) => !me.isGuest && (can('teams.manage') || (!!s.settings && s.settings.teamCreation !== 'admins')))
  const l = useLoad((s) => (me.isGuest ? Promise.resolve({ items: [] as Team[], nextCursor: '' }) : api.get<List<Team>>('/teams', undefined, s)), [me.isGuest]); const [busy, setBusy] = useState(''); const [make, setMake] = useState(false)
  useEffect(() => { addEventListener('focus', l.reload); return () => removeEventListener('focus', l.reload) }, [l.reload])
  const join = async (t: Team) => { setBusy(t.id); try { await api.post(`/teams/${t.id}/join`); await reloadTeam(); switchTeam(t.id); toast(`You joined ${t.name}.`) } catch (e) { fail(e) } finally { setBusy('') } }
  return <Load from={l} lines={4}>{(d) => { const open = d.items.filter((t) => !t.role && !t.archivedAt)
    if (open.length) return <><h2>Choose a team</h2><p>A team holds channels and the people in them. You can join more than one.</p>
      <ul className="first-list">{open.map((t) => <li key={t.id}><span className="grow"><b>{t.name}</b><span className="small muted sh-block">{t.description || `${t.memberCount} ${t.memberCount === 1 ? 'member' : 'members'}`}</span></span><Button busy={busy === t.id} onClick={() => void join(t)}>Join<span className="sr"> {t.name}</span></Button></li>)}</ul>
      {may && (make ? <Create /> : <button className="sh-linkish" onClick={() => setMake(true)}>Create a new team instead</button>)}</>
    if (may) return <><h2>Create the first team</h2><p>A team holds channels and the people in them. Most groups need only one, and you can add more later.</p><Create /></>
    return <><h2>You are not in a team yet</h2><p>You are signed in. An administrator now has to add you to a team. Tell them your username, <b className="mono">{me.username}</b>.</p><p className="muted">This page opens your channels by itself as soon as they do.</p><div><Button onClick={l.reload}>Check again</Button></div></>
  }}</Load>
}

const slugOf = (s: string) => s.toLowerCase().normalize('NFKD').replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 60)
function Create() {
  const [name, setName] = useState(''); const [open, setOpen] = useState(true); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const make = async () => { if (!name.trim()) return; setBusy(true); setErr('')
    try { const t = await api.post<Team>('/teams', { name: name.trim(), slug: slugOf(name) || 'team', description: '', open }); await savePrefs({ setupTeam: t.id }); await reloadTeam(); switchTeam(t.id) } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  return <form className="sh-form" onSubmit={(e) => { e.preventDefault(); void make() }}>
    <Field label="Team name" error={err}>{(a) => <Input {...a} autoFocus maxLength={64} placeholder="Platform" value={name} onChange={(e) => { setName(e.target.value); setErr('') }} />}</Field>
    <Open open={open} onChange={setOpen} /><div><Button type="submit" kind="primary" busy={busy} disabled={!name.trim()}>Create team</Button></div></form>
}
function Open({ open, onChange }: { open: boolean; onChange: (v: boolean) => void }) { return <div className="set-row"><span className="grow"><b>Open to everyone</b><span className="small muted sh-block">{open ? 'Anyone who signs in can find and join this team.' : 'People join only when they are added.'}</span></span><Switch label="Open to everyone" checked={open} onChange={onChange} /></div> }

/** What is worth doing right after the first team exists. Every step can wait; nothing here is the only way to do it. */
function Next({ team }: { team: Team }) {
  const oidc = useStore((s) => s.settings?.oidc), jira = useStore((s) => !!s.settings?.jiraEnabled), linked = useMe().jiraLinked; const [open, setOpen] = useState(team.open); useEffect(() => setOpen(team.open), [team.open])
  const change = async (v: boolean) => { setOpen(v); try { await api.patch('/teams/' + team.id, { open: v }) } catch (e) { setOpen(!v); fail(e) } }
  return <><h2>{team.name} is ready</h2><p>You are its admin, and General is its first channel. These steps come next, and all of them can wait.</p>
    <ul className="first-steps">
      <li><h3>Let people in</h3><Open open={open} onChange={(v) => void change(v)} /><div className="row"><Button onClick={() => openDialog({ kind: 'invite', teamId: team.id })}>Add people</Button><span className="small muted">People can be added after they have signed in once.</span></div></li>
      {oidc?.enabled && can('groups.manage') && <li><h3>Fill it from a {oidc.name || 'Keycloak'} group</h3><LinkGroup team={team.id} provider={oidc.name || 'Keycloak'} /></li>}
      <li><h3>Add channels</h3><p className="small muted">One for each service, project or duty works well.</p><div><Button onClick={() => openDialog({ kind: 'channel-create' })}>New channel</Button></div></li>
      {jira && <li><h3>Link your Jira account</h3>{linked ? <Done>Your account is linked. Issue keys in messages become live cards.</Done> : <><p className="small muted">Each person links their own account, so changes in Jira carry their name.</p><div><Button onClick={() => go('/settings/jira')}>Link Jira</Button></div></>}</li>}
    </ul>
    <div><Button kind="primary" onClick={() => void savePrefs({ setupTeam: null }).catch(fail)}>Finish setup</Button> <Button onClick={showAround}>Show me around</Button></div></>
}
function Done({ children }: { children: string }) { return <p className="first-done"><Check size={16} aria-hidden />{children}</p> }

function LinkGroup({ team, provider }: { team: ID; provider: string }) {
  const groups = useLoad((s) => api.get<List<Group>>('/admin/groups', undefined, s).then((r) => r.items.filter((g) => g.source === 'oidc')), []); const [path, setPath] = useState(''); const [busy, setBusy] = useState(false); const [err, setErr] = useState(''); const [done, setDone] = useState<string[]>([])
  const link = async () => { const p = '/' + path.trim().replace(/^\/+|\/+$/g, ''); if (p === '/') return; setBusy(true); setErr('')
    try {
      const g = groups.data?.find((x) => x.externalId === p) ?? await api.post<Group>('/admin/groups', { name: slugOf(p), displayName: p.slice(1), externalId: p })
      await api.post(`/admin/groups/${g.id}/links`, { kind: 'team', target: team, asAdmin: false }); setDone([...done, p]); setPath(''); groups.reload()
    } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  const left = groups.data?.filter((g) => !done.includes(g.externalId ?? '')) ?? []
  return <form onSubmit={(e) => { e.preventDefault(); void link() }}>{done.map((p) => <Done key={p}>{`Members of ${p} join this team when they sign in.`}</Done>)}
    <Field label="Group path" error={err} hint={left.length ? <>Seen so far: {left.slice(0, 6).map((g, i) => <span key={g.id}>{i > 0 && ', '}<button type="button" className="sh-linkish mono" onClick={() => setPath(g.externalId ?? '')}>{g.externalId}</button></span>)}</> : `The full path in ${provider}, such as /platform/oncall.`}>{(a) => <span className="first-in"><Input {...a} className="mono" placeholder="/platform" value={path} onChange={(e) => { setPath(e.target.value); setErr('') }} /><Button type="submit" busy={busy} disabled={!path.trim()}>Link group</Button></span>}</Field></form>
}
