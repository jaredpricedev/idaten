import { useEffect, useState } from 'react'
import { useLocation } from 'wouter'
import { Download, Plus, RefreshCw } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { ComplianceExport, ID, LegalHold, MessagePage } from '@/api/types'
import { Button, Dialog, Empty, Field, IconButton, Input, Pill, Select, TextArea, ask, toast } from '@/ui'
import { addUsers, displayName, need, useStore } from '@/state/store'
import { Failed, Load, Wait, fail, useLoad } from '@/shell/hooks'
import { full, stamp } from '@/lib/time'
import { ChannelPicker, PeoplePicker, ReadOnly, Section, Table, type Pick } from './lib'

export const COMPLIANCE = [['holds', 'Legal holds'], ['exports', 'Exports'], ['review', 'Channel review'], ['spillage', 'Spillage removal']] as const

export function Compliance({ tab, arg }: { tab: string; arg?: string }) {
  const [, go] = useLocation()
  const at = COMPLIANCE.some(([id]) => id === tab) ? tab : 'holds'
  return <Section title="Compliance">
    <nav className="tabs adm-tabs" aria-label="Compliance sections">{COMPLIANCE.map(([id, label]) => <button key={id} type="button" className="tab" aria-current={at === id ? 'page' : undefined} onClick={() => go('/admin/compliance/' + id)}>{label}</button>)}</nav>
    {at === 'holds' ? <Holds /> : at === 'exports' ? <Exports /> : at === 'review' ? <Review /> : <Spillage key={arg ?? ''} initial={arg ?? ''} />}
  </Section>
}

const day = (s: string, end = false) => (s ? new Date(s + (end ? 'T23:59:59' : 'T00:00:00')).toISOString() : null)
const date = (t: string | null) => (t ? new Date(t).toLocaleDateString() : '')
const range = (a: string | null, b: string | null) => (a && b ? `${date(a)} to ${date(b)}` : a ? `From ${date(a)}` : b ? `Up to ${date(b)}` : 'All time')

function Scope({ users, channels }: { users: ID[]; channels: ID[] }) {
  const all = useStore((s) => s.users), ch = useStore((s) => s.channels)
  const names = [...users.map((u) => (all[u] ? displayName(all[u]) : 'a person')), ...channels.map((c) => ch[c]?.name ?? `channel …${c.slice(-6)}`)]
  return <>{names.slice(0, 4).join(', ')}{names.length > 4 && ` and ${names.length - 4} more`}</>
}

function Holds() {
  const q = useLoad(() => api.get<List<LegalHold>>('/admin/legal-holds').then((r) => { need(r.items.flatMap((h) => h.userIds)); return r.items }), [])
  const [adding, setAdding] = useState(false)
  const release = async (h: LegalHold) => {
    if (!(await ask({ title: `Release ${h.name}?`, body: 'What it covers becomes subject to the retention rules again and may be deleted within five minutes.', action: 'Release hold', danger: true }))) return
    try { await api.post(`/admin/legal-holds/${h.id}/release`); q.reload() } catch (e) { fail(e) }
  }
  return <>
    <div className="adm-head sub"><p className="muted small">Held content is never deleted by retention, whatever the policy says.</p><Button kind="primary" small onClick={() => setAdding(true)}><Plus size={15} />New legal hold</Button></div>
    <Load from={q}>{(l) => <Table label="Legal holds" head={['Hold', 'Covers', 'Period', 'Messages', 'Status', '']} empty={!l.length && 'No legal holds.'}>
      {l.map((h) => <tr key={h.id}><td><strong>{h.name}</strong><div className="muted small">{h.reason}</div></td><td><Scope users={h.userIds} channels={h.channelIds} /></td><td>{range(h.startsAt, h.endsAt)}</td><td className="num">{h.messageCount.toLocaleString()}</td>
        <td>{h.releasedAt ? `Released ${date(h.releasedAt)}` : <Pill tone="ok">In force</Pill>}</td><td>{!h.releasedAt && <Button small onClick={() => release(h)}>Release</Button>}</td></tr>)}
    </Table>}</Load>
    {adding && <NewHold onClose={() => setAdding(false)} onDone={() => { setAdding(false); q.reload() }} />}
  </>
}

function NewHold({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState({ name: '', reason: '', from: '', to: '' })
  const [people, setPeople] = useState<Pick[]>([])
  const [channels, setChannels] = useState<Pick[]>([])
  const save = async () => {
    try { await api.post('/admin/legal-holds', { name: f.name, reason: f.reason, userIds: people.map((p) => p.id), channelIds: channels.map((c) => c.id), startsAt: day(f.from), endsAt: day(f.to, true) }); onDone() } catch (e) { fail(e) }
  }
  return <Dialog open onClose={onClose} title="New legal hold" onSubmit={save} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" disabled={!f.name || !(people.length + channels.length)}>Place hold</Button></>}>
    <Field label="Name" hint="Such as the case number.">{(a) => <Input {...a} autoFocus required value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} />}</Field>
    <Field label="Reason">{(a) => <TextArea {...a} rows={2} value={f.reason} onChange={(e) => setF({ ...f, reason: e.target.value })} />}</Field>
    <PeoplePicker label="People" chosen={people} onChange={setPeople} />
    <ChannelPicker label="Channels" chosen={channels} onChange={setChannels} />
    <div className="adm-pair"><Field label="From (optional)">{(a) => <Input {...a} type="date" value={f.from} onChange={(e) => setF({ ...f, from: e.target.value })} />}</Field>
      <Field label="To (optional)">{(a) => <Input {...a} type="date" value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} />}</Field></div>
  </Dialog>
}

function Exports() {
  const q = useLoad(() => api.get<List<ComplianceExport>>('/admin/exports').then((r) => r.items), [])
  const [adding, setAdding] = useState(false); const pending = q.data?.some((e) => e.status === 'queued' || e.status === 'running')
  useEffect(() => { if (!pending) return; const t = setTimeout(q.reload, 3000); return () => clearTimeout(t) }, [pending, q.data, q.reload]) // only while one is being made
  const status = { queued: 'Queued', running: 'Running', done: 'Ready', failed: 'Failed' }
  return <>
    <div className="adm-head sub"><p className="muted small">An export is a zip of messages with a manifest of checksums. Creating and downloading are audited.</p>
      <span className="row"><IconButton label="Refresh" onClick={q.reload}><RefreshCw size={16} /></IconButton><Button kind="primary" small onClick={() => setAdding(true)}><Plus size={15} />New export</Button></span></div>
    <Load from={q}>{(l) => <Table label="Exports" head={['Export', 'Covers', 'Format', 'Status', 'Messages', '']} empty={!l.length && 'No exports yet.'}>
      {l.map((e) => <tr key={e.id}><td><strong>{e.name}</strong><div className="muted small">{full(e.createdAt)}</div></td>
        <td>{e.params.userIds.length + e.params.channelIds.length ? <Scope users={e.params.userIds} channels={e.params.channelIds} /> : 'Everything'}<div className="muted small">{range(e.params.from, e.params.to)}{e.params.includeFiles && ', with files'}</div></td>
        <td>{e.params.format.toUpperCase()}</td><td>{e.status === 'failed' ? <><Pill tone="danger">Failed</Pill><div className="adm-bad small">{e.error}</div></> : status[e.status]}</td><td className="num">{e.status === 'done' ? e.messages.toLocaleString() : ''}</td>
        <td>{e.status === 'done' && <a className="btn sm" href={api.url(`/admin/exports/${e.id}/download`)} download><Download size={15} />Download</a>}</td></tr>)}
    </Table>}</Load>
    {adding && <NewExport onClose={() => setAdding(false)} onDone={() => { setAdding(false); q.reload() }} />}
  </>
}

function NewExport({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [f, setF] = useState({ name: '', from: '', to: '', format: 'jsonl', includeFiles: false })
  const [people, setPeople] = useState<Pick[]>([])
  const [channels, setChannels] = useState<Pick[]>([])
  const save = async () => {
    try { await api.post('/admin/exports', { name: f.name, params: { from: day(f.from), to: day(f.to, true), userIds: people.map((p) => p.id), channelIds: channels.map((c) => c.id), format: f.format, includeFiles: f.includeFiles } }); onDone() } catch (e) { fail(e) }
  }
  return <Dialog open onClose={onClose} title="New export" onSubmit={save} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit">Create export</Button></>}>
    <Field label="Name">{(a) => <Input {...a} autoFocus value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} />}</Field>
    <PeoplePicker label="Only messages by these people" chosen={people} onChange={setPeople} />
    <ChannelPicker label="Only these channels" chosen={channels} onChange={setChannels} />
    {!people.length && !channels.length && <ReadOnly>With nobody and no channel chosen, the export covers every message on the server, including direct messages.</ReadOnly>}
    <div className="adm-pair"><Field label="From">{(a) => <Input {...a} type="date" value={f.from} onChange={(e) => setF({ ...f, from: e.target.value })} />}</Field>
      <Field label="To">{(a) => <Input {...a} type="date" value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} />}</Field></div>
    <Field label="Format">{(a) => <Select {...a} value={f.format} onChange={(e) => setF({ ...f, format: e.target.value })}><option value="jsonl">JSON lines</option><option value="csv">CSV</option><option value="eml">Email (EML)</option></Select>}</Field>
    <label className="adm-check"><input type="checkbox" checked={f.includeFiles} onChange={(e) => setF({ ...f, includeFiles: e.target.checked })} />Include attached files</label>
  </Dialog>
}

function Review() {
  const [channel, setChannel] = useState<Pick[]>([])
  const id = channel[0]?.id
  const [started, setStarted] = useState<ID | null>(null)
  return <>
    <ReadOnly>Reading a channel here is recorded in the audit log each time, including direct messages.</ReadOnly>
    <div className="adm-inline"><ChannelPicker one label="Channel" chosen={channel} onChange={(c) => { setChannel(c); setStarted(null) }} />
      <Button kind="primary" disabled={!id || started === id} onClick={() => setStarted(id!)}>Read channel</Button></div>
    {started && <Transcript key={started} channelId={started} />}
  </>
}

function Transcript({ channelId }: { channelId: ID }) {
  const [, go] = useLocation()
  const [page, setPage] = useState<MessagePage | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const users = useStore((s) => s.users)
  const load = async (before?: number) => {
    setBusy(true); setError('')
    try {
      const r = await api.get<MessagePage>(`/admin/review/channels/${channelId}/messages`, { before, limit: 100 })
      addUsers(r.users)
      setPage((p) => (p && before ? { ...r, messages: [...r.messages, ...p.messages] } : r))
    } catch (e) { setError((e as Error).message) }
    setBusy(false)
  }
  useEffect(() => { void load() }, [])
  if (error) return <Failed error={error} retry={() => load()} />
  if (!page) return <Wait />
  if (!page.messages.length) return <Empty title="No messages in this channel" />
  return <>
    {page.hasOlder && <div className="adm-more"><Button small busy={busy} onClick={() => load(page.messages[0].seq)}>Load older messages</Button></div>}
    <ol className="adm-transcript" aria-label="Messages, oldest first">{page.messages.map((m) => <li key={m.id}>
      <div className="adm-meta"><strong>{displayName(users[m.userId])}</strong><span className="muted small" title={full(m.createdAt)}>{stamp(m.createdAt)}</span>
        {m.deletedAt && <Pill tone="danger">Deleted</Pill>}{m.editedAt && <span className="muted small">edited</span>}
        {!m.props.dataRemoved && <Button small kind="quiet" className="adm-remove" onClick={() => go('/admin/compliance/spillage/' + m.id)}>Remove as spillage</Button>}</div>
      <div className="adm-body">{m.props.dataRemoved ? <em className="muted">Removed</em> : m.body}</div>
      {m.files.map((f) => <div key={f.id} className="small muted">File: {f.name}</div>)}
    </li>)}</ol>
  </>
}

const UUID = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/i
function Spillage({ initial }: { initial: string }) {
  const [ref, setRef] = useState(initial)
  const [reason, setReason] = useState('')
  const [typed, setTyped] = useState('')
  const [held, setHeld] = useState('')
  const [override, setOverride] = useState(false)
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState<{ messageId: ID; channelId: ID }[] | null>(null)
  const id = UUID.exec(ref)?.[0]
  const ready = !!id && !!reason.trim() && typed === 'REMOVE' && (!held || override)
  const remove = async () => {
    setBusy(true)
    try {
      const r = await api.post<{ possibleCopies?: { messageId: ID; channelId: ID }[] } | undefined>(`/admin/spillage/${id}/remove`, { reason, overrideHold: override })
      setDone(r?.possibleCopies ?? []); setTyped(''); toast('Content removed')
    } catch (e) {
      if ((e as { status?: number }).status === 409) setHeld((e as Error).message)
      else fail(e)
    }
    setBusy(false)
  }
  if (done) return <div className="adm-form">
    <p><strong>The message content was removed.</strong> The audit log holds the reason and a checksum of the removed text.</p>
    {done.length ? <><p>These messages contain the same text. Review each one and remove it if needed.</p>
      <ul className="adm-rows">{done.map((c) => <li key={c.messageId}><span className="grow mono">{c.messageId}</span><Button small onClick={() => { setRef(c.messageId); setDone(null); setHeld(''); setOverride(false) }}>Remove this one</Button></li>)}</ul></>
      : <p>No other message with the same text was found.</p>}
    <div><Button onClick={() => { setRef(''); setReason(''); setDone(null); setHeld(''); setOverride(false) }}>Remove another</Button></div>
  </div>
  return <form className="adm-form" onSubmit={(e) => { e.preventDefault(); if (ready) void remove() }}>
    <p>This permanently destroys one message’s text and files everywhere this server holds them: history, event log, queued notifications and anything made from it. It cannot be undone. Copies already downloaded, emailed or backed up are not reached.</p>
    <Field label="Message link or ID" error={ref && !id ? 'That is not a message link or ID.' : undefined}>{(a) => <Input {...a} className="mono" value={ref} onChange={(e) => { setRef(e.target.value); setHeld(''); setOverride(false) }} />}</Field>
    <Field label="Reason" hint="Such as the incident number. It goes in the audit log.">{(a) => <Input {...a} value={reason} onChange={(e) => setReason(e.target.value)} />}</Field>
    {held && <div className="adm-warn" role="alert"><p>{held}</p><label className="adm-check"><input type="checkbox" checked={override} onChange={(e) => setOverride(e.target.checked)} />I have checked with whoever placed the hold. Remove it anyway.</label></div>}
    <Field label="Type REMOVE to confirm">{(a) => <Input {...a} value={typed} onChange={(e) => setTyped(e.target.value)} />}</Field>
    <div><Button kind="danger-primary" type="submit" disabled={!ready} busy={busy}>Remove permanently</Button></div>
  </form>
}
