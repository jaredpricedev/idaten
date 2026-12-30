// One app in one environment, beside the screen: what runs, since when, who looks after it, why, and what happened.
import { address } from '@/lib/host'
import { Copy, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link } from 'wouter'
import { api, type List } from '@/api/client'
import type { ID, RunningEvent, RunningList, RunningVersion, SearchResult } from '@/api/types'
import { openPanel } from '@/state/panel'
import { displayName, need, useStore } from '@/state/store'
import { full, stamp } from '@/lib/time'
import { Avatar, Button, Dialog, Field, IconButton, Input, Skeleton, ask, cx } from '@/ui'
import { ErrorBox, Loading, Picker, copy, errText, failed, teamMembers, useLoad, useNow, useReloadOn, type Option } from './common'
import { historyText, key, messageId, versionText } from './running'
import { loadRunning, useRunning } from './runningData'
import { State, opener } from './Running'
import { elapsed, isOld, reportAge, when } from './upgrades'
import './running.css'

interface At { teamId: ID; environment: string; app: string }

export function RunningPanel({ teamId, environment, app }: At) {
  const q = useRunning(teamId); const head = useRef<HTMLHeadingElement>(null)
  const r = q.data?.items.find((x) => key(x) === key({ environment, app }))
  useEffect(() => { head.current?.focus({ preventScroll: true }) }, [])
  const close = () => { openPanel(null); if (opener?.isConnected) opener.focus() }
  return <div className="wk-panel" onKeyDown={(e) => { if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); close() } }}>
    <header className="view-head"><h2 className="grow rn-title" tabIndex={-1} ref={head}>{app} <span className="muted">in {environment}</span></h2><IconButton label="Close" onClick={close}><X size={18} /></IconButton></header>
    <div className="view-body scroll wk-panel-body">
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {r && q.data ? <><Body teamId={teamId} r={r} list={q.data} /><Remove teamId={teamId} environment={environment} app={app} /></> : q.data ? <p className="muted">There is no entry for this any more.</p> : !q.error && <Skeleton />}
    </div>
  </div>
}

/** For a retired app, at the very end of the panel. */
function Remove({ teamId, environment, app }: At) {
  const admin = useStore((s) => s.teams[teamId]?.role === 'admin')
  if (!admin) return null
  const go = async () => {
    if (!await ask({ title: `Remove ${app} in ${environment}?`, body: 'Its owner, decision and history are removed with it. It comes back as new if something reports it again. Nothing changes on any cluster.', action: 'Remove', danger: true })) return
    try { await api.del(`/teams/${teamId}/running?${new URLSearchParams({ environment, app })}`); openPanel(null); await loadRunning(teamId) }
    catch (e) { failed(e) }
  }
  return <div><Button small kind="quiet" className="rn-remove" onClick={() => void go()}>Remove from this list</Button></div>
}

function Body({ teamId, r, list }: { teamId: ID; r: RunningVersion; list: RunningList }) {
  const now = useNow(); const me = useStore((s) => s.me!.id); const users = useStore((s) => s.users)
  const [busy, setBusy] = useState(false); const [choose, setChoose] = useState(false)
  const save = async (p: { ownerId?: ID | null; decisionId?: ID | null }) => {
    setBusy(true)
    try { await api.patch(`/teams/${teamId}/running`, { environment: r.environment, app: r.app, ...p }); await loadRunning(teamId); return true }
    catch (e) { failed(e); return false } finally { setBusy(false) }
  }
  const owner = r.ownerId ? users[r.ownerId] : undefined; const decision = r.decisionId ? list.decisions[r.decisionId] : undefined
  const since = r.state === 'healthy' ? r.healthySince : r.stateSince
  const people = async (): Promise<Option[]> => (await teamMembers(teamId)).filter((u) => !u.deactivatedAt && !u.isGuest && u.kind !== 'bot')
    .map((u) => ({ id: u.id, label: displayName(u), detail: '@' + u.username, icon: <Avatar user={u} size={20} />, checked: u.id === r.ownerId }))
  return <>
    <dl className="rn-facts">
      <dt>{r.versions.length > 1 ? 'Versions' : 'Version'}</dt><dd className="mono rn-big">{versionText(r.versions)}</dd>
      <dt>{r.digests.length > 1 ? 'Image digests' : 'Image digest'}</dt>
      <dd>{r.digests.length ? r.digests.map((d) => <span key={d} className="rn-full"><code>{d}</code><IconButton small label="Copy the digest" onClick={() => void copy(d, 'Copied the digest')}><Copy size={14} /></IconButton></span>) : <span className="muted">Not reported</span>}</dd>
      <dt>State</dt>
      <dd><State r={r} now={now} />{since && <span className="small muted">since {when(since)}</span>}</dd>
      <dt>First seen</dt><dd><span title={full(r.changedAt)}>{when(r.changedAt)}</span></dd>
      <dt>Looked after by</dt>
      <dd><span className="rn-person">{r.ownerId ? <><Avatar user={owner} size={20} /><span className="truncate">{displayName(owner)}</span></> : <span className="muted">Nobody</span>}</span>
        <span className="rn-acts">
          {r.ownerId !== me && <Button small disabled={busy} onClick={() => void save({ ownerId: me })}>Take it</Button>}
          <Picker label="Hand it to" search options={async (text) => (await people()).filter((o) => (o.label + ' ' + o.detail).toLowerCase().includes(text.toLowerCase()))} onPick={(id) => void save({ ownerId: id })}
            trigger={<Button small disabled={busy}>Hand over</Button>} />
          {r.ownerId && <Button small kind="quiet" disabled={busy} onClick={() => void save({ ownerId: null })}>Remove</Button>}
        </span></dd>
      <dt>Decision</dt>
      <dd>{decision && r.decisionId ? <span className="rn-decision"><Link href={'/m/' + r.decisionId}>{decision.text || 'Open the message'}</Link>{decision.ended && <span className="rn-ended">This decision has been ended.</span>}</span> : <span className="muted">None linked</span>}
        <span className="rn-acts"><Button small disabled={busy} onClick={() => setChoose(true)}>{decision ? 'Change' : 'Link a decision'}</Button>{decision && <Button small kind="quiet" disabled={busy} onClick={() => void save({ decisionId: null })}>Remove</Button>}</span></dd>
      <dt>Last report</dt>
      <dd><span className={cx(isOld(r, now) && 'rn-old')} title={full(r.reportedAt)}>{isOld(r, now) ? 'Old, ' : ''}{reportAge(r)}</span>{r.reporterId && <span className="muted">from {displayName(users[r.reporterId])}</span>}</dd>
    </dl>
    <History teamId={teamId} environment={r.environment} app={r.app} />
    {choose && <Choose teamId={teamId} current={r.decisionId} onClose={() => setChoose(false)} save={(decisionId) => api.patch(`/teams/${teamId}/running`, { environment: r.environment, app: r.app, decisionId }).then(() => loadRunning(teamId))} />}
  </>
}

function History({ teamId, environment, app }: At) {
  const users = useStore((s) => s.users)
  const q = useLoad(`rh ${teamId} ${key({ environment, app })}`, () => api.get<List<RunningEvent>>(`/teams/${teamId}/running/history`, { environment, app }))
  useReloadOn(['running.changed'], q.reload, (d) => d.teamId === teamId && d.environment === environment && d.app === app)
  const [older, setOlder] = useState<List<RunningEvent>>()
  useEffect(() => setOlder(undefined), [q.data])
  const all = [...(q.data?.items ?? []), ...(older?.items ?? [])]; const next = older ? older.nextCursor : q.data?.nextCursor
  useEffect(() => { need(all.flatMap((e) => [e.userId, e.ownerId])) }, [q.data, older]) // eslint-disable-line react-hooks/exhaustive-deps
  const name = (id: ID | null) => displayName(id ? users[id] : null)
  const more = async () => {
    try { const n = await api.get<List<RunningEvent>>(`/teams/${teamId}/running/history`, { environment, app, cursor: next }); setOlder((o) => ({ items: [...(o?.items ?? []), ...n.items], nextCursor: n.nextCursor })) }
    catch (e) { failed(e) }
  }
  return <section><h4>History</h4>
    <Loading q={q} lines={3}>{() => <>
      {!all.length && <p className="muted small">Nothing recorded yet.</p>}
      <ol className="rn-history">{all.map((e, i) => <li key={e.id}><time dateTime={e.at} title={full(e.at)}>{stamp(e.at)}</time>
        <span>{historyText(e, all.slice(i + 1).find((o) => o.what === 'version'), name)}{e.what === 'decision' && e.decisionId && <> <Link href={'/m/' + e.decisionId}>Open it</Link></>}</span></li>)}</ol>
      {next && <Button small kind="quiet" onClick={() => void more()}>Show older</Button>}
    </>}</Loading>
  </section>
}

/** A recent decision of the team's channels, or any message by its address. */
function Choose({ teamId, current, onClose, save }: { teamId: ID; current: ID | null; onClose: () => void; save: (id: ID) => Promise<unknown> }) {
  const q = useLoad('dec' + teamId, async () => {
    const r = await api.get<SearchResult>('/search', { q: 'is:decision', teamId })
    return r.messages.filter((m) => m.channel.kind !== 'dm' && m.channel.kind !== 'group' && !(m.message.props as { mark?: { ended?: string } }).mark?.ended).sort((a, b) => b.message.createdAt.localeCompare(a.message.createdAt))
  })
  const [text, setText] = useState(''); const [err, setErr] = useState(''); const [busy, setBusy] = useState(false)
  const pick = async (id: ID) => { setBusy(true); setErr(''); try { await save(id); onClose() } catch (e) { setErr(errText(e)) } finally { setBusy(false) } }
  const paste = () => { const id = messageId(text); if (id) void pick(id); else setErr('That is not the address of a message.') }
  return <Dialog open onClose={onClose} title="Link a decision" width={560} onSubmit={paste} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!text.trim()}>Link this address</Button></>}>
    <Loading q={q} lines={3}>{(l) => l.length ? <ul className="rn-choose" aria-label="Recent decisions">{l.map((m) => <li key={m.message.id}>
      <button type="button" disabled={busy} aria-current={m.message.id === current || undefined} onClick={() => void pick(m.message.id)}>
        <span className="truncate">{m.message.body.split('\n').find((x) => x.trim())?.replace(/^[#>*\- ]+/, '').replaceAll('**', '') || 'A message with no text'}</span>
        <small className="muted">{m.channel.name}, {stamp(m.message.createdAt)}{m.message.id === current && ', linked now'}</small></button></li>)}</ul>
      : <p className="muted small">No decisions in this team’s channels yet. Mark a message as a decision from its menu, then link it here.</p>}</Loading>
    <Field label="Or paste the address of a decision" error={err}>{(a) => <Input {...a} placeholder={`${address('/m/…')}`} value={text} onChange={(e) => { setText(e.target.value); setErr('') }} />}</Field>
  </Dialog>
}
