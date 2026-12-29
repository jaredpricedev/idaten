// Upgrade paths: where each version is on its way through the environments, and whose turn it is.
import React, { useRef, useState } from 'react'
import { useSelector } from 'react-redux'
import { api, go, openTicket, useDraft, useLoad, useNames, useNow } from './api'
import { FlowDialog } from './Flow'
import { Pauses, PathDialog, Reports, TrackDialog, toLocal, toISO } from './Extras'
import { Button, Confirm, CopyButton, ErrorText, Ext, Loaded, useAction, cx } from './ui'
import { SYMBOL, WORD, brief, historyLine, holders, isMine, isOn, runningFor, span, target, ticketName, elapsed, unconfirmed, waiting, when, windowOver, type Board, type Flow, type Step, type Upgrade } from './words'

const useMe = () => useSelector((s) => s.entities.users.currentUserId) as string
const people = (b: Board, upgrades = b.upgrades) => [...b.flow.roles.flatMap((r) => r.userIds), ...b.pauses.map((p) => p.userId), ...upgrades.flatMap((u) => [u.creatorId, u.blocked?.userId, u.ended?.userId, ...u.steps.map((s) => s.mark?.userId), ...(u.events ?? []).map((e) => e.userId)])]
export const loadBoard = (team: string, ended = false) => api<Board>(`/teams/${team}/board${ended ? '?ended=true' : ''}`)

export function UpgradeList({ teamId, ended }: { teamId: string; ended: boolean }) {
  const q = useLoad(teamId + ended, () => loadBoard(teamId, ended), (c) => !c.teamId || c.teamId === teamId)
  const [open, setOpen] = useState<'track' | 'flow' | null>(null); const now = useNow(); const me = useMe()
  const name = useNames(q.data ? people(q.data) : [])
  return <Loaded q={q}>{(b) => {
    const mine = b.upgrades.filter((u) => isMine(u, b.flow, me, now)); const rest = b.upgrades.filter((u) => !mine.includes(u))
    const stage = (id: string) => b.flow.stages.find((s) => s.id === id)
    return <>
      <div className="upg-row">
        <div className="upg-seg" role="group" aria-label="Which upgrades">{[false, true].map((e) => <button key={String(e)} type="button" aria-pressed={e === ended} onClick={() => go({ ended: e })}>{e ? 'Past' : 'Under way'}</button>)}</div>
        <span className="upg-grow" />
        {b.admin && <Button onClick={() => setOpen('flow')}>Stages and roles</Button>}
        <Button kind="primary" onClick={() => setOpen('track')}>Track an upgrade</Button>
      </div>
      {!ended && b.pauses.filter((p) => isOn(p, now)).map((p) => <p key={p.id} className="upg-note"><strong>{stage(p.stageId)?.pauseName ?? 'PAUSE'} on {stage(p.stageId)?.name ?? p.stageId}</strong> {p.to ? `until ${when(p.to)}` : 'until somebody lifts it'}: {p.text}</p>)}
      {!ended && b.flow.version === 0 && <p className="upg-muted">This team uses the starting stages, dev and prod, with no roles yet. {b.admin ? 'Set them under Stages and roles, so each step lands with the person who does it.' : 'A team admin can set them.'}</p>}
      {!b.upgrades.length && <div className="upg-empty"><strong>{ended ? 'No past upgrades' : 'No upgrades are tracked'}</strong><p className="upg-muted">{ended ? 'Finished upgrades are kept here with their history.' : 'Track a version from its ticket to production, and everybody can see where it is and whose turn it is.'}</p></div>}
      {[...mine, ...rest].map((u) => <Summary key={u.id} u={u} flow={b.flow} now={now} mine={mine.includes(u)} name={name} />)}
      {!ended && <Pauses teamId={teamId} board={b} now={now} reload={q.reload} />}
      <Reports board={b} teamId={teamId} />
      {open === 'track' && <TrackDialog teamId={teamId} board={b} onClose={(u) => { setOpen(null); if (u) { go({ ended: false }); void q.reload() } }} />}
      {open === 'flow' && <FlowDialog teamId={teamId} flow={b.flow} openCount={b.upgrades.length} onClose={(saved) => { setOpen(null); if (saved) void q.reload() }} />}
    </>
  }}</Loaded>
}

/** The short card in the list. */
function Summary({ u, flow, now, mine, name }: { u: Upgrade; flow: Flow; now: number; mine: boolean; name: (id: string) => string }) {
  const step = u.steps.find((s) => s.id === u.currentId); const who = holders(flow, step?.role ?? '').map(name).join(', ')
  const done = u.steps.filter((s) => s.state === 'done').length; const gaps = unconfirmed(u).length
  return <section className={cx('upg-card', mine && 'upg-mine')} aria-label={`${u.app} ${target(u)}`}>
    <div className="upg-row"><h2><Button kind="link" onClick={() => go({ upgrade: u.id })}>{u.app} {target(u)}</Button></h2>{mine && <strong className="upg-flag">Your turn</strong>}<span className="upg-grow" />{u.ticket && <Ticket name={u.ticket.key} />}</div>
    {u.ended ? <p className="upg-muted">{u.how === 'finish' ? 'Finished' : 'Stopped'} by {name(u.ended.userId)}, {when(u.ended.at)}</p>
      : step ? <p>{u.blocked ? <><span className="upg-sign">▲</span> Waiting: {step.label}. {u.blocked.text}</> : <>Next: <strong>{step.label}</strong></>}
        {step.role && <span className="upg-muted">, {step.role}{who && ` (${who})`}</span>}{waiting(u, now) && <span className={cx('upg-muted', windowOver(u, now) && 'upg-warn')}>, {waiting(u, now)}</span>}{u.blocked && <span className="upg-muted">, waiting {elapsed(u.blocked.at, now)}</span>}</p>
        : <p>{gaps ? `The last step is done, ${gaps} not confirmed` : 'Every step is done'}</p>}
    <div className="upg-dots" role="img" aria-label={`${done} of ${u.steps.length} steps done${gaps ? `, ${gaps} not confirmed` : ''}`}>{u.steps.map((s) => <span key={s.id} data-state={s.state} title={`${s.label}: ${WORD[s.state]}`}>{SYMBOL[s.state]}</span>)}</div>
  </section>
}

/** One upgrade by its id, whichever team it is in. */
export function UpgradeOne({ id }: { id: string }) {
  const q = useLoad(id, async () => { const u = await api<Upgrade>('/upgrades/' + id); return { u, b: await loadBoard(u.teamId) } }, (c, d) => (c.upgradeId ? c.upgradeId === id : !c.teamId || !d || c.teamId === d.u.teamId))
  const now = useNow(); const name = useNames(q.data ? people(q.data.b, [q.data.u]) : [])
  return <><div><Button kind="quiet" onClick={() => go({ upgrade: '' })}>Back to upgrades</Button></div>
    <Loaded q={q}>{({ u, b }) => <Card key={u.id} u={u} board={b} now={now} name={name} apply={(n) => q.set((o) => ({ ...o, u: n }))} />}</Loaded></>
}

function whoWhen(s: Step, name: (id: string) => string): string {
  if (s.liftedAt) return `Lifted ${when(s.liftedAt)}`
  if (s.mark) return `${name(s.mark.userId)}${s.mark.for ? ` for the ${s.mark.for}` : ''}, ${when(s.mark.at)}`
  if (s.seen) return s.kind === 'ticket' ? `${ticketName(s.seen.text)}, ${when(s.seen.at)}` : `${s.kind === 'approved' ? 'Read in Jira' : 'Reported'}, ${when(s.seen.at)}`
  return s.role
}

function Line({ u, flow, picked, name, onPick }: { u: Upgrade; flow: Flow; picked: string; name: (id: string) => string; onPick: (id: string) => void }) {
  const groups: { key: string; name: string; steps: Step[] }[] = []
  for (const s of u.steps) {
    const last = groups[groups.length - 1]
    if (last?.key === s.stageId) last.steps.push(s)
    else groups.push({ key: s.stageId, name: s.stageId ? (flow.stages.find((x) => x.id === s.stageId)?.name ?? s.stageId) : 'Request', steps: [s] })
  }
  return <div className="upg-line" role="group" aria-label={`${u.app} ${target(u)}: steps`}>{groups.map((g) => <div key={g.key} className="upg-group"><h3>{g.name}</h3><ol>{g.steps.map((s) =>
    <li key={s.id} className="upg-step" data-state={s.state} aria-current={s.id === u.currentId ? 'step' : undefined}><button type="button" aria-pressed={picked === s.id} aria-label={[s.label, WORD[s.state], whoWhen(s, name)].filter(Boolean).join(', ')} onClick={() => onPick(s.id)}>
      <span className="upg-dot" aria-hidden>{SYMBOL[s.state] || u.steps.indexOf(s) + 1}</span><b>{s.label}</b><small>{[WORD[s.state], whoWhen(s, name)].filter(Boolean).join(', ')}</small>
      {s.kind === 'pause' && s.mark?.to && !s.liftedAt && <small>{span(s.mark.from, s.mark.to)}</small>}
      {s.differs && <small className="upg-warn"><span className="upg-sign">▲</span> {s.kind === 'approved' ? s.differs : 'The report differs'}</small>}</button></li>)}</ol></div>)}</div>
}

type Draft = { text?: string; from?: string; to?: string }
function Card({ u, board, now, name, apply }: { u: Upgrade; board: Board; now: number; name: (id: string) => string; apply: (u: Upgrade) => void }) {
  const { flow, running } = board; const me = useMe()
  const [pick, setPick] = useState(''); const step = u.steps.find((s) => s.id === (pick || u.currentId)) ?? u.steps[u.steps.length - 1]
  // What is typed belongs to the step it was typed at, and stays on screen when the line moves meanwhile.
  const key = `${u.id}:${step.id}`; const [d, setD, clearD] = useDraft<Draft>(key, {})
  const draft = (p: Draft) => { setD({ ...d, ...p }); setPick(step.id) }
  const a = useAction(); const [dialog, setDialog] = useState<'path' | 'stop' | null>(null); const next = useRef<HTMLDivElement>(null)
  const send = (action: string, id = '', more: Record<string, unknown> = {}) => a.run(async () => {
    const n = await api<Upgrade>(`/upgrades/${u.id}/events`, 'POST', { action, step: id, ...more })
    clearD(`${u.id}:${id || step.id}`); setPick(''); apply(n)
  })
  const stage = flow.stages.find((s) => s.id === step.stageId); const who = holders(flow, step.role); const current = step.id === u.currentId; const gaps = unconfirmed(u)
  const names = who.map(name).join(', '); const standIn = who.length > 0 && !who.includes(me); const reports = step.kind === 'upgraded' && stage ? runningFor(u, stage, running) : []
  const from = d.from ?? toLocal(step.liftedAt ? null : step.mark?.from), to = d.to ?? toLocal(step.liftedAt ? null : step.mark?.to)
  const mark = () => send('done', step.id, { text: d.text ?? '', ...(step.kind === 'pause' ? { from: toISO(from), to: toISO(to) } : {}) })
  const verb = step.kind === 'approved' ? 'Mark approved' : step.kind === 'pause' ? `Set the ${stage?.pauseName ?? 'PAUSE'}` : step.kind === 'signoff' ? 'Sign off' : 'Mark upgraded'
  const pauseOn = step.kind === 'pause' && !!step.mark && !step.liftedAt && (!step.mark.to || +new Date(step.mark.to) > now)
  const editable = step.state !== 'done' || pauseOn
  const thread = u.messageId && `${window.basename || ''}/_redirect/pl/${u.messageId}`
  const seen = step.seen && step.kind !== 'ticket' ? step.seen.text : step.detail
  return <section className={cx('upg-card', isMine(u, flow, me, now) && 'upg-mine')} aria-label={`${u.app} ${target(u)}`}>
    <div className="upg-row"><h2>{u.app} {target(u)}</h2>{isMine(u, flow, me, now) && <strong className="upg-flag">Your turn</strong>}</div>
    <p className="upg-muted">{[u.fromVersion && `from ${u.fromVersion}`, u.versions.length > 1 && `by way of ${u.versions.slice(0, -1).join(', ')}`].filter(Boolean).join(', ')}</p>
    {u.ticket && <p><Ticket name={u.ticket.key} /> {u.ticket.title} {u.ticket.status && <span className="upg-muted">({u.ticket.status})</span>}</p>}
    {Object.entries(u.stageTickets).map(([s, t]) => <p key={s}>{flow.stages.find((x) => x.id === s)?.name ?? s}: <Ticket name={t} outside /></p>)}
    {u.ended ? <p className="upg-muted">{u.how === 'finish' ? 'Finished' : 'Stopped'} by {name(u.ended.userId)}, {when(u.ended.at)}{gaps.length > 0 && `, with ${gaps.length} not confirmed: ${gaps.map((s) => s.label).join(', ')}`}{u.ended.text && `. ${u.ended.text}`}</p> : <div className="upg-next" ref={next}>
      <h3>{!u.currentId && !pick ? (gaps.length ? `The last step is done, ${gaps.length} not confirmed` : 'Every step is done') : current ? `Next: ${step.label}` : `${step.label}: ${WORD[step.state].toLowerCase()}`}</h3>
      <p className="upg-muted">{[step.role && `${step.role}${names && ` (${names})`}`, current && waiting(u, now)].filter(Boolean).join(', ')}</p>
      {current && u.blocked && <p><span className="upg-sign">▲</span> <strong>Waiting for:</strong> {u.blocked.text} <span className="upg-muted">({name(u.blocked.userId)}, {when(u.blocked.at)})</span></p>}
      {step.mark?.text && <p>“{step.mark.text}”</p>}
      {seen && <p className="upg-muted">{seen}</p>}
      {step.differs && <p className="upg-warn"><span className="upg-sign">▲</span> Marked done, and what is read now differs. {step.differs}</p>}
      {step.state === 'unsure' && <p className="upg-muted">A later step is done and nobody confirmed this one.</p>}
      {reports.length > 0 ? <ul>{reports.map(({ env, r }) => <li key={env}><strong>{env}</strong> {r ? <>{r.versions.join(' and ')} <span className="upg-muted">reported {elapsed(r.reportedAt, now)} ago</span></> : <span className="upg-muted">no version reported</span>}</li>)}</ul>
        : step.kind === 'upgraded' && step.state !== 'done' && <p className="upg-muted">Nothing reports the version on {stage?.name}, so somebody marks this.</p>}
      {step.kind === 'pause' && !step.mark && <p className="upg-muted">Leave the times empty and it is on from now until somebody lifts it. This writes down what you agreed; nothing is paused for you.</p>}
      <form className="upg-form" onSubmit={(e) => { e.preventDefault(); if (step.kind === 'ticket') { if (d.text?.trim()) void send('ticket', '', { ticket: d.text }) } else if (editable) void mark() }}>
        {(editable || step.kind === 'ticket' || !u.currentId) && <input aria-label={step.kind === 'ticket' ? 'Ticket' : 'Note'} placeholder={step.kind === 'ticket' ? 'OPS-120, or the ticket’s address' : 'Note for the others (optional)'} maxLength={step.kind === 'ticket' ? 500 : 300} value={d.text ?? ''} onChange={(e) => draft({ text: e.target.value })} />}
        {step.kind === 'pause' && editable && (['from', 'to'] as const).map((k) => <label key={k}>{k === 'from' ? 'From' : 'Until'}<input type="datetime-local" value={k === 'from' ? from : to} onChange={(e) => draft({ [k]: e.target.value })} /></label>)}
        <div className="upg-row">
          {step.kind === 'ticket' ? <Button type="submit" kind={u.ticket ? undefined : 'primary'} busy={a.busy} disabled={!d.text?.trim()}>{u.ticket ? 'Link another ticket' : 'Link the ticket'}</Button> : <>
            {step.state !== 'done' && <Button type="submit" kind={standIn || !current ? undefined : 'primary'} busy={a.busy}>{verb}{standIn && `, for the ${step.role}`}</Button>}
            {pauseOn && (d.from !== undefined || d.to !== undefined) && <Button type="submit" busy={a.busy}>Change the times</Button>}
            {pauseOn && <Button kind={u.liftable.includes(step.id) ? 'primary' : undefined} busy={a.busy} onClick={() => void send('lift', step.id, { text: d.text ?? '' })}>Lift it</Button>}
            {current && !u.blocked && <Button kind="quiet" busy={a.busy} onClick={() => void (d.text?.trim() ? send('blocked', step.id, { text: d.text }) : a.run(async () => { throw new Error('Say in the note what it is waiting for.') }))}>It is waiting for something</Button>}
            {current && u.blocked && <Button busy={a.busy} onClick={() => void send('unblocked')}>No longer waiting</Button>}
            {step.state === 'done' && <Button kind="quiet" busy={a.busy} onClick={() => void send('undo', step.id, { text: d.text ?? '' })}>Take it back</Button>}</>}
          {!u.currentId && !u.liftable.length && <Button kind={gaps.length ? undefined : 'primary'} busy={a.busy} onClick={() => void send('finish', '', { text: d.text ?? '' })}>{gaps.length ? `Finish with ${gaps.length} not confirmed` : 'Finish'}</Button>}
        </div>
      </form>
      {u.liftable.filter((id) => id !== step.id).map((id) => { const st = flow.stages.find((x) => x.id === u.steps.find((s) => s.id === id)?.stageId); return <div key={id} className="upg-row"><span><span className="upg-sign">▲</span> {st?.name} is upgraded and its {st?.pauseName} is still on.</span><Button busy={a.busy} onClick={() => void send('lift', id)}>Lift it</Button></div> })}
      {stage && ['signoff', 'pause', 'upgraded'].includes(step.kind) && !stage.environments.length && <StageTicket key={stage.id} id={`${u.id}:ticket:${stage.id}`} name={stage.name} value={u.stageTickets[stage.id] ?? ''} busy={a.busy} save={(t) => send('ticket', 'ticket:' + stage.id, { ticket: t })} />}
    </div>}
    <ErrorText error={a.error} />
    <Line u={u} flow={flow} picked={step.id} name={name} onPick={(id) => { a.clear(); setPick(id === u.currentId ? '' : id); next.current?.scrollIntoView({ block: 'nearest' }) }} />
    <div className="upg-row">
      <CopyButton label="Copy as text" text={brief(u, now, thread ? location.origin + thread : '')} />
      {thread && <Button onClick={() => window.WebappUtils?.browserHistory.push(`/_redirect/pl/${u.messageId}`)}>Open its thread</Button>}
      {u.ended ? <Button busy={a.busy} onClick={() => void send('reopen')}>Open it again</Button> : <>
        <Button onClick={() => { a.clear(); setDialog('path') }}>Change the path</Button>
        <Button kind="quiet" onClick={() => setDialog('stop')}>Stop tracking</Button></>}
    </div>
    <details><summary>History</summary><ul className="upg-history">{[...(u.events ?? [])].reverse().map((e) => <li key={e.id}><time dateTime={e.at}>{when(e.at)}</time><span>{e.userId ? name(e.userId) : 'The plugin'} {historyLine(e, u)}</span></li>)}</ul></details>
    {dialog === 'path' && <PathDialog u={u} busy={a.busy} error={a.error} onClose={() => { a.clear(); setDialog(null) }} save={(versions) => send('path', '', { versions })} />}
    {dialog === 'stop' && <Confirm title={`Stop tracking ${u.app} ${target(u)}?`} body="Its history is kept under Past, and you can open it again. Nothing changes on any cluster." action="Stop tracking" onClose={() => setDialog(null)} onYes={() => void send('cancel')} />}
  </section>
}

function Ticket({ name, outside }: { name: string; outside?: boolean }) {
  if (name.includes(':')) return <Ext href={name}>{ticketName(name)}</Ext>
  if (outside) return <span>{name}</span>
  return <Button kind="link" onClick={() => openTicket(name)}>{name}</Button>
}

function StageTicket({ id, name, value, busy, save }: { id: string; name: string; value: string; busy: boolean; save: (t: string) => Promise<boolean> }) {
  const [t, setT, clear] = useDraft<string | null>(id, null)
  if (t === null) return <div><Button kind="link" onClick={() => setT(value)}>{value ? `Change the ${name} ticket` : `Add a separate ${name} ticket`}</Button></div>
  return <form className="upg-row" onSubmit={async (e) => { e.preventDefault(); if (await save(t)) clear() }}><input autoFocus aria-label={`${name} ticket`} placeholder={`The ${name} ticket: its key or address`} value={t} onChange={(e) => setT(e.target.value)} /><Button type="submit" busy={busy}>{t.trim() || !value ? 'Link' : 'Remove'}</Button><Button kind="quiet" onClick={() => clear()}>Cancel</Button></form>
}
