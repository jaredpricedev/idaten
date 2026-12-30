// Playbooks: the list, and the editor for everything a run starts with.
import { ArrowDown, ArrowUp, ChevronLeft, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link, useLocation } from 'wouter'
import { api, Failure, type List } from '@/api/client'
import type { ID, Playbook, PlaybookDefinition, User } from '@/api/types'
import { openDialog } from '@/state/panel'
import { addUsers, displayName, inTeam, need, useShared, useStore } from '@/state/store'
import { Avatar, Button, Empty, Field, IconButton, Input, Select, TextArea, ask, toast } from '@/ui'
import { ErrorBox, Loading, Picker, failed, teamMembers, useLoad, useReloadOn } from './common'
import { useJiraStatus } from './jira'

export function Playbooks({ teamId }: { teamId: ID }) {
  const q = useLoad('playbooks' + teamId, async () => (await api.get<List<Playbook>>(`/teams/${teamId}/playbooks`)).items)
  useReloadOn(['run.updated'], q.reload)
  const [, go] = useLocation()
  const button = <Button kind="primary" onClick={() => go('/work/playbooks/new')}><Plus size={14} aria-hidden />New playbook</Button>
  return <div className="wk-list"><Loading q={q}>{(list) => !list.length ? <Empty title="No playbooks yet" action={button}>Write down what to do once: checklists, who does what, when updates are due. Start it when it happens.</Empty> : <>
    <div>{button}</div>
    <ul className="wk-plainlist">{list.map((p) => <li key={p.id} className="wk-row">
      <Link className="wk-rowmain" href={'/work/playbooks/' + p.id}><strong>{p.name}</strong><span className="muted truncate">{p.description}</span></Link>
      <span className="wk-rowend">{p.activeRuns > 0 && <span className="muted num">{p.activeRuns} running</span>}<Button small onClick={() => openDialog({ kind: 'run-start', playbookId: p.id })}>Start run</Button></span>
    </li>)}</ul>
  </>}</Loading></div>
}

const blank = (): PlaybookDefinition => ({ checklists: [{ name: 'Tasks', tasks: [{ title: '' }] }], channel: { mode: 'new', private: false, inviteUserIds: [], inviteGroupIds: [] }, severities: [], updateEveryMinutes: null, broadcastChannelIds: [], retrospectiveTemplate: '## What happened\n\n## What we did\n\n## What we change\n', createJira: null, triggerPhrases: [], welcome: '' })

export function PlaybookPage({ id, teamId }: { id: string; teamId: ID }) {
  const fresh = id === 'new'
  const q = useLoad(fresh ? null : id, () => api.get<Playbook>('/playbooks/' + id))
  if (fresh) return <Editor teamId={teamId} />
  return <Loading q={q}>{(p) => <Editor key={p.id} teamId={p.teamId} playbook={p} />}</Loading>
}

function move<T>(l: T[], i: number, d: number) { const n = [...l]; [n[i], n[i + d]] = [n[i + d], n[i]]; return n }
type Task = PlaybookDefinition['checklists'][number]['tasks'][number] & { k: string }
interface Check { k: string; name: string; tasks: Task[] }
let seq = 0
const k = () => 'k' + ++seq

function Editor({ teamId, playbook }: { teamId: ID; playbook?: Playbook }) {
  const [, go] = useLocation()
  const [def] = useState(() => playbook?.definition ?? blank())
  const [name, setName] = useState(playbook?.name ?? ''); const [description, setDescription] = useState(playbook?.description ?? '')
  const [lists, setLists] = useState<Check[]>(() => def.checklists.map((l) => ({ k: k(), name: l.name, tasks: l.tasks.map((t) => ({ ...t, k: k() })) })))
  const [channel, setChannel] = useState(def.channel)
  const [severities, setSeverities] = useState(def.severities.join(', ')); const [every, setEvery] = useState(def.updateEveryMinutes ? String(def.updateEveryMinutes) : '')
  const [broadcast, setBroadcast] = useState(def.broadcastChannelIds); const [retro, setRetro] = useState(def.retrospectiveTemplate)
  const [jira, setJira] = useState(def.createJira ?? { project: '', issueType: '' }); const [phrases, setPhrases] = useState(def.triggerPhrases.join('\n')); const [welcome, setWelcome] = useState(def.welcome)
  const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  const readOnly = playbook ? !playbook.canEdit : false
  const channels = useShared((s) => Object.values(s.channels).filter((c) => inTeam(c, teamId) && !c.archivedAt).sort((a, b) => a.name.localeCompare(b.name)))
  const groups = useShared((s) => Object.values(s.groups).sort((a, b) => a.name.localeCompare(b.name)))
  const members = useLoad('members' + teamId, () => teamMembers(teamId))
  const jiraOn = useJiraStatus()?.linked
  const list = (l: Check, p: Partial<Check>) => setLists((all) => all.map((x) => (x.k === l.k ? { ...x, ...p } : x)))
  const task = (l: Check, t: Task, p: Partial<Task>) => list(l, { tasks: l.tasks.map((x) => (x.k === t.k ? { ...x, ...p } : x)) })

  const save = async () => {
    const definition: PlaybookDefinition = {
      checklists: lists.map((l) => ({ name: l.name.trim(), tasks: l.tasks.filter((t) => t.title.trim()).map(({ k: _, ...t }) => ({ ...t, title: t.title.trim(), assignee: t.assignee || null, dueMinutes: t.dueMinutes ?? null })) })),
      channel: { ...channel, channelId: channel.mode === 'existing' ? channel.channelId : null },
      severities: severities.split(',').map((s) => s.trim()).filter(Boolean), updateEveryMinutes: every ? Number(every) : null, broadcastChannelIds: broadcast, retrospectiveTemplate: retro,
      createJira: jira.project.trim() || jira.issueType.trim() ? { project: jira.project.trim().toUpperCase(), issueType: jira.issueType.trim() } : null,
      triggerPhrases: phrases.split('\n').map((s) => s.trim()).filter(Boolean), welcome,
    }
    setBusy(true); setError(undefined)
    try {
      const body = { name: name.trim(), description, definition }
      if (playbook) { await api.put('/playbooks/' + playbook.id, body); toast('Playbook saved') } else { await api.post(`/teams/${teamId}/playbooks`, body); toast('Playbook created') }
      go('/work/playbooks')
    } catch (e) { setError(e as Failure); document.querySelector('.main .view-body')?.scrollTo({ top: 0 }) } finally { setBusy(false) }
  }
  const remove = async () => {
    if (!await ask({ title: 'Delete this playbook?', body: 'Runs already started from it keep their checklists.', action: 'Delete playbook', danger: true })) return
    try { await api.del('/playbooks/' + playbook!.id); go('/work/playbooks') } catch (e) { failed(e) }
  }
  return <form className="wk-editor" onSubmit={(e) => { e.preventDefault(); void save() }} onKeyDown={(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void save() } else if (e.key === 'Enter' && (e.target as HTMLElement).tagName === 'INPUT') e.preventDefault() }}>
    <Link href="/work/playbooks" className="wk-back"><ChevronLeft size={16} aria-hidden />Playbooks</Link>
    <h2>{playbook ? playbook.name : 'New playbook'}</h2>
    {error && <ErrorBox error={error} />}
    {readOnly && <p className="wk-note">You can read and start this playbook, but not change it.</p>}
    <fieldset disabled={readOnly} className="wk-bare">
      <Field label="Name" error={error?.fields.name}>{(a) => <Input {...a} required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
      <Field label="Description">{(a) => <TextArea {...a} rows={2} value={description} onChange={(e) => setDescription(e.target.value)} />}</Field>

      <h3>Checklists</h3>
      {lists.map((l, li) => <section key={l.k} className="wk-checklist-edit" aria-label={'Checklist ' + (l.name || li + 1)}>
        <div className="row"><Input aria-label={`Checklist ${li + 1} name`} required value={l.name} onChange={(e) => list(l, { name: e.target.value })} />
          <IconButton label="Move checklist up" disabled={li === 0} onClick={() => setLists(move(lists, li, -1))}><ArrowUp size={16} /></IconButton>
          <IconButton label="Move checklist down" disabled={li === lists.length - 1} onClick={() => setLists(move(lists, li, 1))}><ArrowDown size={16} /></IconButton>
          <IconButton label="Delete checklist" onClick={() => setLists(lists.filter((x) => x.k !== l.k))}><Trash2 size={16} /></IconButton></div>
        <ol>{l.tasks.map((t, ti) => <li key={t.k}>
          <div className="row"><span className="muted num wk-n">{ti + 1}</span><Input aria-label={`Task ${ti + 1} title`} placeholder="What to do" value={t.title} onChange={(e) => task(l, t, { title: e.target.value })} autoFocus={!t.title && ti > 0} />
            <IconButton small label="Move task up" disabled={ti === 0} onClick={() => list(l, { tasks: move(l.tasks, ti, -1) })}><ArrowUp size={14} /></IconButton>
            <IconButton small label="Move task down" disabled={ti === l.tasks.length - 1} onClick={() => list(l, { tasks: move(l.tasks, ti, 1) })}><ArrowDown size={14} /></IconButton>
            <IconButton small label="Delete task" onClick={() => list(l, { tasks: l.tasks.filter((x) => x.k !== t.k) })}><Trash2 size={14} /></IconButton></div>
          <div className="wk-taskopts">
            <label>Assignee<Select value={t.assignee ?? ''} onChange={(e) => task(l, t, { assignee: e.target.value || null })}><option value="">No one</option><option value="owner">Run owner</option><option value="starter">Whoever starts the run</option>{(members.data ?? []).map((u) => <option key={u.id} value={u.id}>{displayName(u)}</option>)}</Select></label>
            <label>Due, minutes after start<Input type="number" min={0} value={t.dueMinutes ?? ''} onChange={(e) => task(l, t, { dueMinutes: e.target.value === '' ? null : Number(e.target.value) })} /></label>
          </div>
          <details open={!!(t.description || t.command)}><summary>Instructions and command</summary>
            <TextArea aria-label={`Task ${ti + 1} instructions`} placeholder="Instructions" rows={2} value={t.description ?? ''} onChange={(e) => task(l, t, { description: e.target.value })} />
            <TextArea aria-label={`Task ${ti + 1} command`} placeholder="Command to copy or run, for example kubectl get nodes" rows={1} className="mono" value={t.command ?? ''} onChange={(e) => task(l, t, { command: e.target.value })} /></details>
        </li>)}</ol>
        <Button small onClick={() => list(l, { tasks: [...l.tasks, { k: k(), title: '' }] })}><Plus size={14} aria-hidden />Add task</Button>
      </section>)}
      <div><Button small onClick={() => setLists([...lists, { k: k(), name: '', tasks: [] }])}><Plus size={14} aria-hidden />Add checklist</Button></div>

      <h3>Channel</h3>
      <div className="wk-two">
        <Field label="Runs happen in">{(a) => <Select {...a} value={channel.mode} onChange={(e) => setChannel({ ...channel, mode: e.target.value as 'new' | 'existing' })}><option value="new">A new channel for each run</option><option value="existing">One existing channel</option></Select>}</Field>
        {channel.mode === 'existing' ? <Field label="Channel">{(a) => <Select {...a} required value={channel.channelId ?? ''} onChange={(e) => setChannel({ ...channel, channelId: e.target.value })}><option value="">Choose</option>{channels.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}</Select>}</Field>
          : <label className="wk-check wk-baseline"><input type="checkbox" checked={channel.private} onChange={(e) => setChannel({ ...channel, private: e.target.checked })} />Make run channels private</label>}
      </div>
      <Invitees teamId={teamId} ids={channel.inviteUserIds} set={(inviteUserIds) => setChannel({ ...channel, inviteUserIds })} />
      {groups.length > 0 && <div className="field"><span className="label">Invite groups</span><div className="wk-checks">{groups.map((g) => <label key={g.id}><input type="checkbox" checked={channel.inviteGroupIds.includes(g.id)} onChange={(e) => setChannel({ ...channel, inviteGroupIds: e.target.checked ? [...channel.inviteGroupIds, g.id] : channel.inviteGroupIds.filter((x) => x !== g.id) })} />{g.displayName || g.name}</label>)}</div></div>}
      <Field label="Welcome message (optional)" hint="Posted when the run starts.">{(a) => <TextArea {...a} rows={3} value={welcome} onChange={(e) => setWelcome(e.target.value)} />}</Field>

      <h3>Running it</h3>
      <div className="wk-two">
        <Field label="Severities (optional)" hint="Comma separated. The first is the default.">{(a) => <Input {...a} placeholder="SEV1, SEV2, SEV3" value={severities} onChange={(e) => setSeverities(e.target.value)} />}</Field>
        <Field label="Status update due every, minutes" hint="Leave empty for no timer. At least 5.">{(a) => <Input {...a} type="number" min={5} value={every} onChange={(e) => setEvery(e.target.value)} />}</Field>
      </div>
      <div className="field"><span className="label">Also post status updates to</span><div className="wk-checks">{channels.map((c) => <label key={c.id}><input type="checkbox" checked={broadcast.includes(c.id)} onChange={(e) => setBroadcast(e.target.checked ? [...broadcast, c.id] : broadcast.filter((x) => x !== c.id))} />{c.name}</label>)}</div></div>
      <Field label="Retrospective template">{(a) => <TextArea {...a} rows={6} value={retro} onChange={(e) => setRetro(e.target.value)} />}</Field>
      <Field label="Trigger phrases (optional)" hint="One per line. When someone writes one, Muster offers to start this playbook.">{(a) => <TextArea {...a} rows={2} value={phrases} onChange={(e) => setPhrases(e.target.value)} />}</Field>
      {(jiraOn || def.createJira) && <div className="wk-two">
        <Field label="Create a Jira issue in project (optional)">{(a) => <Input {...a} className="mono" placeholder="PLAT" value={jira.project} onChange={(e) => setJira({ ...jira, project: e.target.value })} />}</Field>
        <Field label="Issue type">{(a) => <Input {...a} placeholder="Task" value={jira.issueType} onChange={(e) => setJira({ ...jira, issueType: e.target.value })} />}</Field>
      </div>}
    </fieldset>
    <div className="wk-savebar">
      {playbook?.canEdit && <Button kind="danger" className="wk-left" onClick={remove}>Delete</Button>}
      <Button onClick={() => go('/work/playbooks')}>{readOnly ? 'Back' : 'Cancel'}</Button>
      {!readOnly && <Button type="submit" kind="primary" busy={busy} disabled={!name.trim()}>{playbook ? 'Save playbook' : 'Create playbook'}</Button>}
    </div>
  </form>
}

function Invitees({ teamId, ids, set }: { teamId: ID; ids: ID[]; set: (l: ID[]) => void }) {
  const users = useShared((s) => ids.map((i) => s.users[i]).filter(Boolean) as User[])
  useStore((s) => s.users) // names arrive after need()
  need(ids)
  return <div className="field"><span className="label">Invite people</span><div className="wk-labels">
    {users.map((u) => <span key={u.id} className="wk-label"><Avatar user={u} size={16} />{displayName(u)}<button type="button" aria-label={'Remove ' + displayName(u)} onClick={() => set(ids.filter((i) => i !== u.id))}>×</button></span>)}
    <Picker label="Add person" search options={async (s) => { const l = await teamMembers(teamId, s); addUsers(l); return l.filter((u) => !ids.includes(u.id)).map((u) => ({ id: u.id, label: displayName(u), detail: '@' + u.username })) }} onPick={(id) => set([...ids, id])} trigger={<Button small><Plus size={14} aria-hidden />Add person</Button>} />
  </div></div>
}
