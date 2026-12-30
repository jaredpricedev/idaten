// The team's boards, and the form that makes or changes one.
import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link, useLocation } from 'wouter'
import { api, Failure } from '@/api/client'
import type { Board, ID } from '@/api/types'
import { inTeam, useShared } from '@/state/store'
import { Button, Dialog, Empty, Field, IconButton, Input, Select, TextArea } from '@/ui'
import { ErrorBox, Loading, useLoad, useReloadOn } from './common'
import { teamBoards } from './data'

export function Boards({ teamId }: { teamId: ID }) {
  const q = useLoad('boards' + teamId, () => teamBoards(teamId))
  useReloadOn(['board.changed'], q.reload)
  const [, go] = useLocation(); const [create, setCreate] = useState(false)
  const button = <Button kind="primary" onClick={() => setCreate(true)}><Plus size={14} aria-hidden />New board</Button>
  return <div className="wk-list">
    <Loading q={q}>{(list) => !list.length ? <Empty title="No boards yet" action={button}>A board shows work in columns: your own cards, or Jira issues from a search.</Empty> : <>
      <div>{button}</div>
      <ul className="wk-plainlist">{list.map((b) => <li key={b.id} className="wk-row"><Link className="wk-rowmain" href={'/work/boards/' + b.id}><strong>{b.name}</strong><span className="muted truncate">{b.description}</span></Link>
        <span className="wk-rowend muted">{b.kind === 'jira' && <span>Jira</span>}<span className="num">{b.openCount} open</span></span></li>)}</ul>
    </>}</Loading>
    {create && <BoardForm teamId={teamId} onClose={() => setCreate(false)} onSaved={(b) => go('/work/boards/' + b.id)} />}
  </div>
}

type Column = Board['columns'][number]
const newId = () => Math.random().toString(36).slice(2, 10)
const starter = (kind: Board['kind']): Column[] => kind === 'jira'
  ? [{ id: newId(), name: 'To do', statuses: ['To Do'] }, { id: newId(), name: 'In progress', statuses: ['In Progress'], limit: 5 }, { id: newId(), name: 'In review', statuses: ['In Review'] }, { id: newId(), name: 'Done', statuses: ['Done'], done: true }]
  : [{ id: newId(), name: 'Next' }, { id: newId(), name: 'Doing', limit: 4 }, { id: newId(), name: 'Blocked' }, { id: newId(), name: 'Done', done: true }]

export function BoardForm({ teamId, board, onClose, onSaved }: { teamId: ID; board?: Board; onClose: () => void; onSaved: (b: Board) => void }) {
  const [name, setName] = useState(board?.name ?? ''); const [description, setDescription] = useState(board?.description ?? '')
  const [kind, setKind] = useState<Board['kind']>(board?.kind ?? 'local'); const [jql, setJql] = useState(board?.jql ?? '')
  const [columns, setColumns] = useState<Column[]>(board?.columns ?? starter('local'))
  const [statuses, setStatuses] = useState<Record<string, string>>({})
  const [channelId, setChannel] = useState(board?.channelId ?? '')
  const channels = useShared((s) => Object.values(s.channels).filter((c) => inTeam(c, teamId) && !c.archivedAt).sort((a, b) => a.name.localeCompare(b.name)))
  const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  const edit = (i: number, p: Partial<Column>) => setColumns((c) => c.map((x, n) => (n === i ? { ...x, ...p } : x)))
  const move = (i: number, d: number) => setColumns((c) => { const n = [...c]; [n[i], n[i + d]] = [n[i + d], n[i]]; return n })
  const submit = async () => {
    setBusy(true); setError(undefined)
    const cols = columns.map((c) => ({ ...c, name: c.name.trim(), statuses: kind === 'jira' ? (statuses[c.id] !== undefined ? statuses[c.id].split(',').map((s) => s.trim()).filter(Boolean) : c.statuses ?? []) : undefined, limit: c.limit || undefined }))
    const body = { name: name.trim(), description, kind, jql: kind === 'jira' ? jql.trim() : '', columns: cols, channelId: channelId || null }
    try { const b = board ? await api.patch<Board>('/boards/' + board.id, body) : await api.post<Board>(`/teams/${teamId}/boards`, body); onSaved(b); onClose() }
    catch (e) { setError(e as Failure) } finally { setBusy(false) }
  }
  return <Dialog open onClose={onClose} title={board ? 'Board settings' : 'New board'} width={760} onSubmit={submit}
    footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!name.trim() || !columns.length}>{board ? 'Save' : 'Create board'}</Button></>}>
    {error && <ErrorBox error={error} />}
    <Field label="Name" error={error?.fields.name}>{(a) => <Input {...a} autoFocus required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
    <Field label="Description">{(a) => <TextArea {...a} rows={2} value={description} onChange={(e) => setDescription(e.target.value)} />}</Field>
    <div className="wk-two">
      {!board && <Field label="Cards come from">{(a) => <Select {...a} value={kind} onChange={(e) => { const k = e.target.value as Board['kind']; setKind(k); setColumns(starter(k)); setStatuses({}) }}><option value="local">This board</option><option value="jira">A Jira search</option></Select>}</Field>}
      <Field label="Channel (optional)" hint="Its members can see the board.">{(a) => <Select {...a} value={channelId} onChange={(e) => setChannel(e.target.value)}><option value="">The whole team</option>{channels.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}</Select>}</Field>
    </div>
    {kind === 'jira' && <Field label="JQL" error={error?.fields.jql} hint="Which issues appear, for example: project = PLAT AND fixVersion = 2026.1">{(a) => <TextArea {...a} rows={2} className="mono" required value={jql} onChange={(e) => setJql(e.target.value)} />}</Field>}
    <fieldset className="wk-fieldset"><legend>Columns</legend>
      {error?.fields.columns && <p className="wk-bad">{error.fields.columns}</p>}
      {columns.map((c, i) => <div key={c.id} className="wk-colrow">
        <Input aria-label={`Column ${i + 1} name`} required value={c.name} onChange={(e) => edit(i, { name: e.target.value })} />
        {kind === 'jira' && <Input aria-label={`Jira statuses in ${c.name || 'column ' + (i + 1)}`} placeholder="Jira statuses, comma separated" value={statuses[c.id] ?? (c.statuses ?? []).join(', ')} onChange={(e) => setStatuses({ ...statuses, [c.id]: e.target.value })} />}
        <label className="wk-limit">Limit<input className="input" type="number" min={0} max={999} value={c.limit ?? ''} onChange={(e) => edit(i, { limit: Number(e.target.value) || undefined })} /></label>
        <label className="wk-check"><input type="checkbox" checked={!!c.done} onChange={(e) => edit(i, { done: e.target.checked })} />Done</label>
        <span className="row"><IconButton small label="Move column up" disabled={i === 0} onClick={() => move(i, -1)}><ArrowUp size={14} /></IconButton><IconButton small label="Move column down" disabled={i === columns.length - 1} onClick={() => move(i, 1)}><ArrowDown size={14} /></IconButton><IconButton small label="Remove column" onClick={() => setColumns((x) => x.filter((y) => y.id !== c.id))}><Trash2 size={14} /></IconButton></span>
      </div>)}
      <Button small onClick={() => setColumns((c) => [...c, { id: newId(), name: '' }])}><Plus size={14} aria-hidden />Add column</Button>
    </fieldset>
  </Dialog>
}
