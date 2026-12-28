import { useState } from 'react'
import { api, Failure } from '@/api/client'
import type { Board, Card, ID } from '@/api/types'
import { openPanel } from '@/state/panel'
import { Button, Dialog, Field, Input, Select, TextArea } from '@/ui'
import { ErrorBox, Person } from './common'
import { LinkJira } from './JiraControls'
import { useJiraStatus } from './jira'

export function CardDialog({ board, card, onClose, set, move, remove, reload }: { board: Board; card: Card; onClose: () => void; set: (c: Card) => void; move: (c: Card, col: string) => void; remove: (c: Card) => void; reload: () => Promise<void> }) {
  // The version this form was opened with: saving over someone else's newer change is refused by the server.
  const [base, setBase] = useState(card)
  const [title, setTitle] = useState(card.title); const [body, setBody] = useState(card.body); const [due, setDue] = useState(card.dueOn ?? '')
  const [labels, setLabels] = useState(card.labels.join(', ')); const [assignee, setAssignee] = useState<ID | null>(card.assigneeId)
  const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  const linked = useJiraStatus()?.linked
  const newer = card.version > base.version
  const take = () => { setBase(card); setTitle(card.title); setBody(card.body); setDue(card.dueOn ?? ''); setLabels(card.labels.join(', ')); setAssignee(card.assigneeId); setError(undefined) }
  const save = async () => {
    const next = { title: title.trim(), body, dueOn: due || null, labels: labels.split(',').map((l) => l.trim()).filter(Boolean), assigneeId: assignee }
    const changed = Object.fromEntries(Object.entries(next).filter(([k, v]) => JSON.stringify(v) !== JSON.stringify(base[k as keyof Card])))
    if (!Object.keys(changed).length) return onClose()
    setBusy(true); setError(undefined)
    try { set(await api.patch<Card>('/cards/' + card.id, { ...changed, version: base.version })); onClose() }
    catch (e) { setError(e as Failure); if ((e as Failure).status === 409) void reload() } finally { setBusy(false) }
  }
  return <Dialog open onClose={onClose} title={card.jiraKey ? 'Card for ' + card.jiraKey : 'Card'} width={600} onSubmit={save}
    footer={<>{board.kind !== 'jira' && <Button kind="danger" className="wk-left" onClick={() => remove(card)}>Delete card</Button>}<Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!title.trim()}>Save</Button></>}>
    <div className="col wk-form" onKeyDown={(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void save() } }}>
      {error && <ErrorBox error={error}>{error.status === 409 && <Button small onClick={take}>Show their version</Button>}</ErrorBox>}
      {newer && !error && <p className="wk-note">Someone else changed this card. <Button small onClick={take}>Show their version</Button></p>}
      {card.jiraKey && <div className="row"><Button small onClick={() => { onClose(); openPanel({ kind: 'jira', key: card.jiraKey! }) }}>Open {card.jiraKey}</Button>{card.jira && <span className="muted">{card.jira.status}</span>}{linked === false && <LinkJira />}</div>}
      <Field label="Title" error={error?.fields.title}>{(a) => <Input {...a} value={title} onChange={(e) => setTitle(e.target.value)} />}</Field>
      <Field label="Notes">{(a) => <TextArea {...a} rows={6} value={body} onChange={(e) => setBody(e.target.value)} />}</Field>
      <div className="wk-two">
        <Field label="Column">{(a) => <Select {...a} value={card.columnId} onChange={(e) => move(card, e.target.value)}>{board.columns.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}</Select>}</Field>
        <div className="field"><span className="label">Assignee</span><Person id={assignee} teamId={board.teamId} onPick={setAssignee} /></div>
        <Field label="Due">{(a) => <Input {...a} type="date" value={due} onChange={(e) => setDue(e.target.value)} />}</Field>
        <Field label="Labels" hint="Separate with commas.">{(a) => <Input {...a} value={labels} onChange={(e) => setLabels(e.target.value)} />}</Field>
      </div>
      {card.messageId && <a href={'/m/' + card.messageId}>Open the message this came from</a>}
    </div>
  </Dialog>
}
