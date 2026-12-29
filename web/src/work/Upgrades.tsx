// Upgrade paths: where each version is on its way through the environments, and whose turn it is. Muster writes down what
// people agreed and what it can read. It approves, pauses and deploys nothing.
import { CalendarDays, ChevronLeft, Copy, ExternalLink, MoreHorizontal, Settings2 } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { Link } from 'wouter'
import { api } from '@/api/client'
import type { ID, Upgrade, UpgradeBoard, UpgradeFlow, UpgradeStep } from '@/api/types'
import { openPanel } from '@/state/panel'
import { displayName, need, useStore } from '@/state/store'
import { full } from '@/lib/time'
import { Button, Dialog, Empty, Field, Flag, IconButton, Input, Menu, TextArea, ask, cx, toast } from '@/ui'
import { Loading, copy, errText, failed, toLocalInput, useLoad, useNow, useReloadOn } from './common'
import { Calendar } from './UpgradeCalendar'
import { FlowDialog } from './UpgradeFlow'
import { RunOfStep } from './UpgradeRun'
import { SYMBOL, WORD, brief, heldPauses, historyLine, holders, isMine, isOn, progress, reportAge, runningFor, span, target, ticketName, unconfirmed, waiting, when, windowOver } from './upgrades'
import './upgrades.css'

const loadBoard = (team: ID, ended = false) => api.get<UpgradeBoard>(`/teams/${team}/upgrades`, { ended: ended || undefined })
const people = (b: UpgradeBoard) => need([...b.flow.roles.flatMap((r) => r.userIds), ...b.pauses.map((p) => p.userId), ...b.upgrades.flatMap((u) => [u.creatorId, u.blocked?.userId, ...u.steps.map((s) => s.mark?.userId)])])

export function Upgrades({ teamId }: { teamId: ID }) {
  const [ended, setEnded] = useState(false); const [open, setOpen] = useState<'track' | 'flow' | null>(null); const [cal, setCal] = useState(false)
  const q = useLoad(teamId + ended, () => loadBoard(teamId, ended)); useReloadOn(['upgrade.changed'], q.reload, (d) => d.teamId === teamId)
  const now = useNow(); const me = useStore((s) => s.me!.id); const admin = useStore((s) => s.teams[teamId]?.role === 'admin' || !!s.me?.permissions.some((p) => p === '*' || p === 'teams.manage'))
  useEffect(() => { if (q.data) people(q.data) }, [q.data])
  return <div className="wk-list">
    <Loading q={q}>{(b) => {
      const on = b.pauses.filter((p) => isOn(p, now)); const mine = b.upgrades.filter((u) => isMine(u, b.flow, me, now)); const rest = b.upgrades.filter((u) => !mine.includes(u))
      const stage = (id: string) => b.flow.stages.find((s) => s.id === id)
      return <>
        <div className="up-bar">
          <div className="wk-filters" role="group" aria-label="Which upgrades">{[false, true].map((e) => <button key={String(e)} type="button" className="wk-filter" aria-pressed={e === ended} onClick={() => setEnded(e)}>{e ? 'Past' : 'Under way'}</button>)}</div>
          <span className="grow" />
          <Button small aria-pressed={cal} onClick={() => setCal(!cal)}><CalendarDays size={15} aria-hidden />{cal ? 'Hide calendar' : 'Pause calendar'}</Button>
          {admin && <Button small onClick={() => setOpen('flow')}><Settings2 size={15} aria-hidden />Stages and roles</Button>}
          <Button small kind="primary" onClick={() => setOpen('track')}>Track an upgrade</Button>
        </div>
        {on.length > 0 && <div className="wk-note">{on.map((p) => <div key={p.id}><strong>{stage(p.stageId)?.pauseName ?? 'PAUSE'} on {stage(p.stageId)?.name ?? p.stageId}</strong> {p.to ? `until ${when(p.to)}` : 'until somebody lifts it'}: {p.text}</div>)}</div>}
        {cal && <Calendar teamId={teamId} board={b} now={now} reload={q.reload} />}
        {!ended && b.flow.version === 0 && <p className="small muted">This team uses the starting stages, dev and prod, with no roles yet.{admin ? ' Set them under Stages and roles, so each step lands with the person who does it.' : ' A team admin can set them.'}</p>}
        {!b.upgrades.length ? <Empty title={ended ? 'No past upgrades' : 'No upgrades are tracked'} action={!ended && <Button kind="primary" onClick={() => setOpen('track')}>Track an upgrade</Button>}>{ended ? 'Finished upgrades are kept here with their history.' : 'Track a version from its ticket to production, and everybody can see where it is and whose turn it is.'}</Empty>
          : <div>{[...mine, ...rest].map((u) => <UpgradeCard key={u.id} u={u} board={b} now={now} apply={(n) => q.set((o) => ({ ...o, upgrades: n.ended && !ended ? o.upgrades.filter((x) => x.id !== n.id) : o.upgrades.map((x) => (x.id === n.id ? n : x)) }))} />)}</div>}
        <Reports board={b} teamId={teamId} />
        {open === 'track' && <TrackDialog teamId={teamId} board={b} onClose={(u) => { setOpen(null); if (u) { setEnded(false); void q.reload() } }} />}
        {open === 'flow' && <FlowDialog teamId={teamId} flow={b.flow} openCount={b.upgrades.length} onClose={(saved) => { setOpen(null); if (saved) void q.reload() }} />}
      </>
    }}</Loading>
  </div>
}

/** One upgrade by its id, whichever team it is in. */
function useOne(id: ID) {
  const q = useLoad('up' + id, async () => { const u = await api.get<Upgrade>('/upgrades/' + id); const b = await loadBoard(u.teamId); return { u, b } })
  useReloadOn(['upgrade.changed'], q.reload, (d) => !d.upgradeId || d.upgradeId === id); useEffect(() => { if (q.data) people({ ...q.data.b, upgrades: [q.data.u] }) }, [q.data]); return q
}
export function UpgradePage({ id }: { id: ID }) {
  const q = useOne(id); const now = useNow()
  return <div className="wk-list"><Link href="/work/upgrades" className="wk-back"><ChevronLeft size={16} aria-hidden />Upgrades</Link><Loading q={q}>{({ u, b }) => <UpgradeCard u={u} board={b} now={now} single apply={(n) => q.set((o) => ({ ...o, u: n }))} />}</Loading></div>
}
/** The same card beside the Catch up list. */
export function UpgradeEmbed({ id }: { id: ID }) { const q = useOne(id); const now = useNow(); return <div className="wk-pad"><Loading q={q}>{({ u, b }) => <UpgradeCard u={u} board={b} now={now} single apply={(n) => q.set((o) => ({ ...o, u: n }))} />}</Loading></div> }

function whoWhen(s: UpgradeStep, users: Record<ID, { displayName: string; username: string }>): string {
  if (s.liftedAt) return `Lifted ${when(s.liftedAt)}`
  if (s.mark) return `${displayName(s.mark.userId ? users[s.mark.userId] : null)}${s.mark.for ? ` for the ${s.mark.for}` : ''}, ${when(s.mark.at)}`
  if (s.seen) return s.kind === 'ticket' ? `${ticketName(s.seen.text)}, ${when(s.seen.at)}` : `${s.kind === 'approved' ? 'Read in Jira' : 'Reported'}, ${when(s.seen.at)}`
  return s.role
}
function Line({ u, flow, picked, onPick }: { u: Upgrade; flow: UpgradeFlow; picked: string; onPick: (id: string) => void }) {
  const users = useStore((s) => s.users); const groups = useMemo(() => { const g: { key: string; name: string; steps: UpgradeStep[] }[] = []; for (const s of u.steps) { const l = g.at(-1); if (l && l.key === s.stageId) l.steps.push(s); else g.push({ key: s.stageId, name: s.stageId ? (flow.stages.find((x) => x.id === s.stageId)?.name ?? s.stageId) : 'Request', steps: [s] }) } return g }, [u.steps, flow])
  return <div className="up-line" role="group" aria-label={`${u.app} ${target(u)}: steps`} tabIndex={-1}>{groups.map((g) => <div key={g.key} className="up-group"><span>{g.name}</span><ol>{g.steps.map((s) => { const n = u.steps.indexOf(s) + 1
    return <li key={s.id} className="up-step" data-state={s.state} aria-current={s.id === u.currentId ? 'step' : undefined}><button type="button" aria-pressed={picked === s.id} aria-label={[s.label, WORD[s.state], whoWhen(s, users)].filter(Boolean).join(', ')} onClick={() => onPick(s.id)}>
      <span className="up-dot" aria-hidden>{SYMBOL[s.state] || n}</span><b>{s.label}</b><small>{whoWhen(s, users)}</small>
      {s.kind === 'pause' && s.mark?.to && !s.liftedAt && <small>{span(s.mark.from, s.mark.to)}</small>}
      {s.run && s.run.canOpen && <small>Run: {s.run.status === 'finished' ? 'finished, ' : ''}{progress(s.run)}</small>}
      {s.differs && <small className="up-warn">▲ {s.kind === 'approved' ? s.differs : 'The report differs'}</small>}{s.state === 'unsure' && <small className="up-warn">Not confirmed</small>}</button></li> })}</ol></div>)}</div>
}

function UpgradeCard({ u, board, now, single, apply }: { u: Upgrade; board: UpgradeBoard; now: number; single?: boolean; apply: (u: Upgrade) => void }) {
  const { flow, running } = board; const me = useStore((s) => s.me!.id); const users = useStore((s) => s.users)
  const [pick, setPick] = useState(''); const step = u.steps.find((s) => s.id === (pick || u.currentId)) ?? u.steps.at(-1)!
  // What is typed belongs to the step it was typed at; the line can move while somebody is writing.
  const [drafts, setDrafts] = useState<Record<string, { text?: string; from?: string; to?: string }>>({}); const d = drafts[step.id] ?? {}
  const draft = (p: typeof d) => setDrafts((o) => ({ ...o, [step.id]: { ...o[step.id], ...p } }))
  const [busy, setBusy] = useState(false); const [err, setErr] = useState(''); const [events, setEvents] = useState<Upgrade['events']>(u.events); const [path, setPath] = useState(false)
  useEffect(() => { if (u.events) setEvents(u.events) }, [u.events]); useEffect(() => { need((events ?? []).map((e) => e.userId)) }, [events])
  const send = async (action: string, id = '', more: Record<string, unknown> = {}) => {
    setBusy(true); setErr('')
    try { const n = await api.post<Upgrade>(`/upgrades/${u.id}/events`, { action, step: id, ...more }); setDrafts(({ [id || step.id]: _, ...o }) => o); setPick(''); setEvents(n.events); apply(n); return true } catch (e) { setErr(errText(e)); return false } finally { setBusy(false) }
  }
  const stage = flow.stages.find((s) => s.id === step.stageId); const who = holders(flow, step.role); const current = step.id === u.currentId; const gaps = unconfirmed(u); const mine = isMine(u, flow, me, now)
  const names = who.map((i) => displayName(users[i])).join(', '); const standIn = who.length > 0 && !who.includes(me)
  const iso = (v?: string) => (v ? new Date(v).toISOString() : null); const reports = step.kind === 'upgraded' && stage ? runningFor(u, stage, running) : []
  const held = heldPauses(u, now)
  // Stopping or finishing with a pause on would take the pause off the screen with nobody able to lift it.
  const stop = async () => {
    if (held.length) { if (await ask({ title: `Lift the ${held[0].label} first`, body: `It is still on. An upgrade cannot be stopped or finished while its own pause is on, because nobody could lift it afterwards.`, action: `Lift the ${held[0].label}` })) await send('lift', held[0].id); return }
    if (await ask({ title: `Stop tracking ${u.app} ${target(u)}?`, body: 'Its history is kept under Past, and you can open it again. Nothing changes on any cluster.', action: 'Stop tracking', danger: true })) void send('cancel')
  }
  const mark = () => send('done', step.id, { text: d.text ?? '', ...(step.offer === 'confirm' && step.run ? { run: step.run.id } : {}), ...(step.kind === 'pause' ? { from: iso(d.from ?? toLocalInput(step.liftedAt ? null : (step.mark?.from ?? null))), to: iso(d.to ?? toLocalInput(step.liftedAt ? null : (step.mark?.to ?? null))) } : {}) })
  const verb = step.kind === 'approved' ? 'Mark approved' : step.kind === 'pause' ? `Set the ${stage?.pauseName ?? 'PAUSE'}` : step.kind === 'signoff' ? 'Sign off' : 'Mark upgraded'
  const pauseOn = step.kind === 'pause' && !!step.mark && !step.liftedAt && (!step.mark.to || +new Date(step.mark.to) > now)
  const loadHistory = async (o: boolean) => { if (o && !events) try { setEvents((await api.get<Upgrade>('/upgrades/' + u.id)).events) } catch (e) { failed(e) } }
  const H = single ? 'h1' : 'h2'
  return <section className={cx('up', mine && 'mine')} aria-label={`${u.app} ${target(u)}`}>
    <header className="up-head">
      <H className="up-title" style={{ fontSize: 'var(--t-lg)' }}>{single ? `${u.app} ${target(u)}` : <Link href={'/work/upgrades/' + u.id}>{u.app} {target(u)}</Link>}</H>
      <span className="small muted">{[u.fromVersion && `from ${u.fromVersion}`, u.versions.length > 1 && `by way of ${u.versions.slice(0, -1).join(', ')}`].filter(Boolean).join(', ')}</span>
      {u.ticket && <Ticket name={u.ticket.key} title={u.ticket.title} status={u.ticket.status} />}
      {Object.entries(u.stageTickets).map(([s, t]) => <span key={s} className="small">{flow.stages.find((x) => x.id === s)?.name ?? s}: <Ticket name={t} outside /></span>)}
      <span className="up-end">{mine && <Flag label="Your turn" />}
        <IconButton label="Copy as text" small onClick={() => void copy(brief(u, now, `${location.origin}/work/upgrades/${u.id}`))}><Copy size={16} /></IconButton>
        <Menu align="end" trigger={<button type="button" className="icon-btn sm" aria-label="More"><MoreHorizontal size={17} /></button>} items={[
          { label: 'Change the path', onSelect: () => setPath(true), disabled: !!u.ended }, ...(u.messageId ? [{ label: 'Open its thread', onSelect: () => openPanel({ kind: 'thread' as const, rootId: u.messageId! }) }] : []),
          ...(u.ended ? [{ label: 'Open it again', onSelect: () => void send('reopen') }] : ['sep' as const, { label: 'Stop tracking', danger: true, onSelect: () => void stop() }])]} /></span>
    </header>
    <Line u={u} flow={flow} picked={step.id} onPick={(id) => { setErr(''); setPick(id === u.currentId ? '' : id) }} />
    {u.ended ? <p className="small muted">{u.how === 'finish' ? 'Finished' : 'Stopped'} by {displayName(u.ended.userId ? users[u.ended.userId] : null)}, {when(u.ended.at)}{gaps.length > 0 && `, with ${gaps.length} not confirmed: ${gaps.map((s) => s.label).join(', ')}`}{u.ended.text && `. ${u.ended.text}`}</p> : <div className="up-next">
      <h3>{!u.currentId && !pick ? (gaps.length ? `The last step is done, ${gaps.length} not confirmed` : 'Every step is done') : <>{current ? `Next: ${step.label}` : `${step.label}: ${WORD[step.state].toLowerCase()}`}
        <span className="muted">{[step.role && `${step.role}${names && ` (${names})`}`].filter(Boolean)}</span>{current && waiting(u, now) && <span className={cx('muted', windowOver(u, now) && 'up-warn')}>{waiting(u, now)}</span>}</>}</h3>
      {current && u.blocked && <p><span className="up-warn">▲ Waiting for:</span> {u.blocked.text} <span className="muted">({displayName(u.blocked.userId ? users[u.blocked.userId] : null)}, {when(u.blocked.at)})</span></p>}
      {step.mark?.text && <p>“{step.mark.text}”</p>}
      {(step.seen && step.kind !== 'ticket' ? step.seen.text : step.detail) && <p className="muted">{step.seen && step.kind !== 'ticket' ? step.seen.text : step.detail}</p>}
      {step.differs && <p className="up-warn">▲ Marked done, and what is read now differs. {step.differs}</p>}
      {step.state === 'unsure' && <p className="muted">A later step is done and nobody confirmed this one.</p>}
      {reports.length > 0 ? <ul className="wk-checks">{reports.map(({ env, r }) => <li key={env}><strong>{env}</strong> {r ? <><span className="mono">{r.versions.join(' and ')}</span> <span className="muted">reported {reportAge(r)}</span></> : <span className="muted">no version reported</span>}</li>)}</ul>
        : step.kind === 'upgraded' && step.state !== 'done' && <p className="muted">Nothing reports the version on {stage?.name}, so somebody marks this.</p>}
      {step.kind === 'pause' && !step.mark && <p className="muted">Leave the times empty and it is on from now until somebody lifts it. This writes down what you agreed; nothing is paused for you.</p>}
      {(step.run || step.playbook) && <RunOfStep u={u} step={step} teamId={u.teamId} />}
      <form className="up-form" onSubmit={(e) => { e.preventDefault(); if (step.kind === 'ticket') void send('ticket', '', { ticket: d.text ?? '' }); else if (step.state !== 'done' || pauseOn) void mark() }}>
        {(step.state !== 'done' || step.kind === 'ticket' || pauseOn || !u.currentId) && <Input aria-label={step.kind === 'ticket' ? 'Ticket' : 'Note'} placeholder={step.kind === 'ticket' ? 'OPS-120, or the ticket’s address' : 'Note for the others (optional)'} maxLength={300} value={d.text ?? ''} onChange={(e) => draft({ text: e.target.value })} />}
        {step.kind === 'pause' && (step.state !== 'done' || pauseOn) && (['from', 'to'] as const).map((k) => <label key={k}>{k === 'from' ? 'From' : 'Until'}<Input type="datetime-local" value={d[k] ?? toLocalInput(step.mark?.[k] ?? null)} onChange={(e) => draft({ [k]: e.target.value })} /></label>)}
        {step.kind === 'ticket' ? <Button type="submit" kind={u.ticket ? undefined : 'primary'} busy={busy} disabled={!d.text?.trim()}>{u.ticket ? 'Link another ticket' : 'Link the ticket'}</Button> : <>
          {step.state !== 'done' && <Button type="submit" kind={standIn || !current || step.offer === 'start' ? undefined : 'primary'} busy={busy}>{verb}{standIn && `, for the ${step.role}`}</Button>}
          {pauseOn && (d.from !== undefined || d.to !== undefined) && <Button type="submit" busy={busy}>Change the times</Button>}
          {pauseOn && <Button kind={u.liftable.includes(step.id) ? 'primary' : undefined} busy={busy} onClick={() => void send('lift', step.id, { text: d.text ?? '' })}>Lift it</Button>}
          {current && !u.blocked && <Button kind="quiet" disabled={busy} onClick={() => (d.text?.trim() ? void send('blocked', step.id, { text: d.text }) : setErr('Say in the note what it is waiting for.'))}>It is waiting for something</Button>}
          {current && u.blocked && <Button disabled={busy} onClick={() => void send('unblocked')}>No longer waiting</Button>}
          {step.state === 'done' && <Button kind="quiet" disabled={busy} onClick={() => void send('undo', step.id, { text: d.text ?? '' })}>Take it back</Button>}</>}
        {!u.currentId && !u.liftable.length && !held.length && <Button kind={gaps.length ? undefined : 'primary'} busy={busy} onClick={() => void send('finish', '', { text: d.text ?? '' })}>{gaps.length ? `Finish with ${gaps.length} not confirmed` : 'Finish'}</Button>}
      </form>
      {u.liftable.filter((id) => id !== step.id).map((id) => { const s = u.steps.find((x) => x.id === id)!, st = flow.stages.find((x) => x.id === s.stageId); return <div key={id} className="up-rowline"><span><span className="up-warn">▲</span> {st?.name} is upgraded and its {st?.pauseName} is still on.</span><Button small disabled={busy} onClick={() => void send('lift', id)}>Lift it</Button></div> })}
      {!u.currentId && held.filter((s) => !u.liftable.includes(s.id) && s.id !== step.id).map((s) => <div key={s.id} className="up-rowline"><span><span className="up-warn">▲</span> The {s.label} is still on. Lift it before you finish.</span><Button small disabled={busy} onClick={() => void send('lift', s.id)}>Lift the {s.label}</Button></div>)}
      {stage && (step.kind === 'signoff' || step.kind === 'pause' || step.kind === 'upgraded') && !stage.environments.length && <StageTicket name={stage.name} value={u.stageTickets[stage.id] ?? ''} save={(t) => send('ticket', 'ticket:' + stage.id, { ticket: t })} />}
      {err && <p className="wk-bad" role="alert">{err}</p>}
    </div>}
    <details className="wk-more" onToggle={(e) => void loadHistory(e.currentTarget.open)}><summary>History</summary><ul className="up-history">{[...(events ?? [])].reverse().map((e) => <li key={e.id}><time dateTime={e.at} title={full(e.at)}>{when(e.at)}</time><span>{e.userId ? displayName(users[e.userId]) : 'Muster'} {historyLine(e, u)}</span></li>)}</ul></details>
    {path && <PathDialog u={u} onClose={() => setPath(false)} save={(versions) => send('path', '', { versions })} err={err} />}
  </section>
}

function Ticket({ name, title, status, outside }: { name: string; title?: string; status?: string; outside?: boolean }) {
  if (name.includes(':')) return <a className="small" href={name} target="_blank" rel="noopener noreferrer">{ticketName(name)} <ExternalLink size={12} aria-hidden /></a>
  if (outside) return <span className="wk-key">{name}</span>
  return <span className="small up-mark"><button type="button" className="wk-textbtn wk-key" title={title} onClick={() => openPanel({ kind: 'jira', key: name })}>{name}</button>{status && <span className="muted">{status}</span>}</span>
}
function StageTicket({ name, value, save }: { name: string; value: string; save: (t: string) => Promise<boolean> }) {
  const [edit, setEdit] = useState(false); const [t, setT] = useState(value)
  if (!edit) return <div><button type="button" className="wk-textbtn small" onClick={() => { setT(value); setEdit(true) }}>{value ? `Change the ${name} ticket` : `Add a separate ${name} ticket`}</button></div>
  return <form className="up-form" onSubmit={async (e) => { e.preventDefault(); if (await save(t)) setEdit(false) }}><Input autoFocus aria-label={`${name} ticket`} placeholder={`The ${name} ticket: its key or address`} value={t} onChange={(e) => setT(e.target.value)} /><Button type="submit" small>{t.trim() || !value ? 'Link' : 'Remove'}</Button><Button small kind="quiet" onClick={() => setEdit(false)}>Cancel</Button></form>
}

const words = (s: string) => s.split(/[\s,]+/).filter(Boolean)
const PATH_HINT = 'From oldest to newest, separated by commas or new lines. The last one is the target. Add the stops the vendor requires on the way.'
function PathDialog({ u, onClose, save, err }: { u: Upgrade; onClose: () => void; save: (v: string[]) => Promise<boolean>; err: string }) {
  const [v, setV] = useState(u.versions.join('\n')); const [busy, setBusy] = useState(false)
  const go = async () => { setBusy(true); if (await save(words(v))) onClose(); setBusy(false) }
  return <Dialog open onClose={onClose} title={`Path of ${u.app}`} onSubmit={() => void go()} footer={<><Button onClick={onClose}>Cancel</Button><Button type="submit" kind="primary" busy={busy}>Save the path</Button></>}><Field label="Versions on the way" hint={PATH_HINT} error={err}>{(a) => <TextArea {...a} className="mono" rows={5} value={v} onChange={(e) => setV(e.target.value)} />}</Field></Dialog>
}
function TrackDialog({ teamId, board, onClose }: { teamId: ID; board: UpgradeBoard; onClose: (u?: Upgrade) => void }) {
  const [f, setF] = useState({ app: '', fromVersion: '', versions: '', ticket: '', text: '' }); const [busy, setBusy] = useState(false); const [err, setErr] = useState<{ field: string; msg: string }>(); const put = (p: Partial<typeof f>) => setF((o) => ({ ...o, ...p }))
  const apps = useMemo(() => [...new Set([...board.running.map((r) => r.app), ...board.upgrades.map((u) => u.app)])].sort(), [board]); const runs = board.running.filter((r) => r.app.toLowerCase() === f.app.trim().toLowerCase())
  const go = async () => { setBusy(true); setErr(undefined); try { const u = await api.post<Upgrade>(`/teams/${teamId}/upgrades`, { ...f, versions: words(f.versions) }); toast(`Tracking ${u.app} ${target(u)}.`); onClose(u) } catch (e) { setErr({ field: Object.keys((e as { fields?: object }).fields ?? {})[0] ?? '', msg: errText(e) }) } finally { setBusy(false) } }
  const of = (k: string) => (err?.field === k ? err.msg : undefined)
  return <Dialog open onClose={() => onClose()} title="Track an upgrade" onSubmit={() => void go()} footer={<><Button onClick={() => onClose()}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!f.app.trim() || !words(f.versions).length}>Track it</Button></>}>
    <Field label="App or platform" error={of('app')}>{(a) => <><Input {...a} autoFocus list="up-apps" placeholder="GitLab, Vault, Kubernetes" value={f.app} onChange={(e) => put({ app: e.target.value })} /><datalist id="up-apps">{apps.map((x) => <option key={x} value={x} />)}</datalist></>}</Field>
    {runs.length > 0 && <p className="small muted">Runs now: {runs.map((r) => `${r.environment} ${r.versions.join(' and ')}`).join(', ')}</p>}
    <div className="wk-two"><Field label="From (optional)" error={of('fromVersion')}>{(a) => <Input {...a} className="mono" placeholder="17.11.4" value={f.fromVersion} onChange={(e) => put({ fromVersion: e.target.value })} />}</Field><Field label="Ticket (optional)" error={of('ticket')}>{(a) => <Input {...a} placeholder="OPS-120, or its address" value={f.ticket} onChange={(e) => put({ ticket: e.target.value })} />}</Field></div>
    <Field label="Versions on the way" hint={PATH_HINT} error={of('versions')}>{(a) => <TextArea {...a} className="mono" rows={3} placeholder={'18.2.0\n18.5.0'} value={f.versions} onChange={(e) => put({ versions: e.target.value })} />}</Field>
    {err && !err.field && <p className="wk-bad" role="alert">{err.msg}</p>}
  </Dialog>
}

function Reports({ board, teamId }: { board: UpgradeBoard; teamId: ID }) {
  const cmd = `curl -X PUT ${location.origin}/api/v1/teams/${teamId}/running \\\n  -H "Authorization: Bearer $MUSTER_TOKEN" -H 'Content-Type: application/json' \\\n  -d '{"items":[{"environment":"${board.flow.stages.flatMap((s) => s.environments)[0] ?? 'dev1'}","app":"GitLab","version":"18.5.0"}]}'`
  return <details className="wk-more"><summary>What the environments report</summary><div className="col" style={{ gap: 'var(--s3)' }}>
    {board.running.length > 0 && <div style={{ overflowX: 'auto' }}><table className="table"><thead><tr><th>Environment</th><th>App</th><th>Version</th><th>Reported</th></tr></thead><tbody>{board.running.map((r) => <tr key={r.environment + r.app}><td>{r.environment}</td><td>{r.app}</td><td className="mono">{r.versions.join(' and ')}</td><td>{reportAge(r)}</td></tr>)}</tbody></table></div>}
    <p className="small muted">{board.running.length ? '' : 'Nothing reports versions yet, so people mark each upgrade. '}A bot that is in this team can send what each environment runs, from a pipeline or a CronJob. A stage then counts as upgraded once every one of its environments reports the version.</p>
    <pre className="up-snippet"><code>{cmd}</code></pre><div><Button small onClick={() => void copy(cmd)}><Copy size={14} aria-hidden />Copy</Button></div></div></details>
}
