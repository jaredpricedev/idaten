// Tracking a new upgrade, changing its path, the pauses, and what the environments report.
import React, { useState } from 'react'
import { PLUGIN_ID, api, useDraft, useNames } from './api'
import { Button, Confirm, CopyButton, Dialog, ErrorText, Field, useAction } from './ui'
import { elapsed, isOn, overlaps, pauseEnd, span, when, type Board, type Pause, type Upgrade } from './words'

export const toISO = (v: string) => (v ? new Date(v).toISOString() : null)
/** A server time as a datetime-local input wants it, in this computer's zone. */
export const toLocal = (t: string | null | undefined) => (t ? new Date(+new Date(t) - new Date(t).getTimezoneOffset() * 60000).toISOString().slice(0, 16) : '')

const words = (s: string) => s.split(/[\s,]+/).filter(Boolean)
const PATH_HINT = 'From oldest to newest, separated by commas or new lines. The last one is the target. Add the stops the vendor requires on the way.'

export function PathDialog({ u, busy, error, onClose, save }: { u: Upgrade; busy: boolean; error?: Error; onClose: () => void; save: (v: string[]) => Promise<boolean> }) {
  const [v, setV, clear] = useDraft(u.id + ':path', u.versions.join('\n'))
  const close = () => { clear(); onClose() }
  return <Dialog title={`Path of ${u.app}`} onClose={close} onSubmit={async () => { if (await save(words(v))) close() }} footer={<><Button onClick={close}>Cancel</Button><Button type="submit" kind="primary" busy={busy}>Save the path</Button></>}>
    <Field label="Versions on the way" hint={PATH_HINT} error={error?.message}><textarea rows={5} value={v} onChange={(e) => setV(e.target.value)} /></Field>
  </Dialog>
}

export function TrackDialog({ teamId, board, onClose }: { teamId: string; board: Board; onClose: (u?: Upgrade) => void }) {
  const [f, setF, clear] = useDraft(teamId + ':track', { app: '', fromVersion: '', versions: '', ticket: '', text: '' })
  const put = (p: Partial<typeof f>) => setF({ ...f, ...p }); const a = useAction()
  const apps = [...new Set([...board.running.map((r) => r.app), ...board.upgrades.map((u) => u.app)])].sort(); const runs = board.running.filter((r) => r.app.toLowerCase() === f.app.trim().toLowerCase())
  const go = () => a.run(async () => { const u = await api<Upgrade>(`/teams/${teamId}/upgrades`, 'POST', { ...f, versions: words(f.versions) }); clear(); onClose(u) })
  const of = (k: string) => a.error?.fields[k]
  return <Dialog title="Track an upgrade" onClose={() => onClose()} onSubmit={() => void go()} footer={<><Button onClick={() => { clear(); onClose() }}>Cancel</Button><Button type="submit" kind="primary" busy={a.busy} disabled={!f.app.trim() || !words(f.versions).length}>Track it</Button></>}>
    <Field label="App or platform" error={of('app')}><input list="upg-apps" placeholder="GitLab, Vault, Kubernetes" value={f.app} onChange={(e) => put({ app: e.target.value })} /></Field>
    <datalist id="upg-apps">{apps.map((x) => <option key={x} value={x} />)}</datalist>
    {runs.length > 0 && <p className="upg-muted">Runs now: {runs.map((r) => `${r.environment} ${r.versions.join(' and ')}`).join(', ')}</p>}
    <Field label="From (optional)" error={of('fromVersion')}><input placeholder="17.11.4" value={f.fromVersion} onChange={(e) => put({ fromVersion: e.target.value })} /></Field>
    <Field label="Versions on the way" hint={PATH_HINT} error={of('versions')}><textarea rows={3} placeholder={'18.2.0\n18.5.0'} value={f.versions} onChange={(e) => put({ versions: e.target.value })} /></Field>
    <Field label="Ticket (optional)" error={of('ticket')}><input placeholder="OPS-120, or its address" value={f.ticket} onChange={(e) => put({ ticket: e.target.value })} /></Field>
    <Field label="Note (optional)" error={of('text')}><input maxLength={300} value={f.text} onChange={(e) => put({ text: e.target.value })} /></Field>
    {a.error && !Object.keys(a.error.fields).length && <ErrorText error={a.error} />}
  </Dialog>
}

export function Pauses({ teamId, board, now, reload }: { teamId: string; board: Board; now: number; reload: () => unknown }) {
  const [edit, setEdit] = useState<Pause | 'new' | null>(null); const [off, setOff] = useState<Pause>(); const a = useAction(); const name = useNames(board.pauses.map((p) => p.userId))
  const shown = board.pauses.filter((p) => pauseEnd(p) > now)
  const lift = (p: Pause) => void a.run(async () => { await api(`/teams/${teamId}/pauses/${p.id}/lift`, 'POST'); await reload() })
  return <details className="upg-section"><summary>Pauses ({shown.length})</summary><div className="upg-col">
    {board.flow.stages.map((s) => { const l = shown.filter((p) => p.stageId === s.id); return <section key={s.id} aria-label={s.name}><h3>{s.name}</h3>
      {!l.length && <p className="upg-muted">No current or coming pauses.</p>}
      <ul className="upg-list">{l.map((p) => { const clash = overlaps(p, board.pauses, now); return <li key={p.id}>
        <p><strong>{isOn(p, now) ? <><span className="upg-sign">■</span> On now</> : <><span className="upg-sign">○</span> Coming</>}</strong> {p.text}</p>
        <p className="upg-muted">{p.to ? span(p.from, p.to) : `from ${when(p.from)} until lifted`}, set by {name(p.userId)}</p>
        {clash.length > 0 && <p className="upg-warn"><span className="upg-sign">▲</span> Same time as {clash.map((c) => c.text).join(', ')}</p>}
        {!p.upgradeId ? <div className="upg-row"><Button onClick={() => setEdit(p)}>Change times</Button><Button busy={a.busy} onClick={() => (isOn(p, now) ? lift(p) : setOff(p))}>{isOn(p, now) ? 'Lift' : 'Take it off'}</Button></div>
          : <p className="upg-muted">Change it on its upgrade.</p>}
      </li> })}</ul></section> })}
    <ErrorText error={a.error} />
    <div><Button onClick={() => setEdit('new')}>New pause</Button></div>
    {edit && <PauseDialog teamId={teamId} board={board} p={edit === 'new' ? null : edit} onClose={(saved) => { setEdit(null); if (saved) void reload() }} />}
    {off && <Confirm title="Take this pause off?" body={`${off.text}, ${span(off.from, off.to)}`} action="Take it off" onClose={() => setOff(undefined)} onYes={() => lift(off)} />}
  </div></details>
}

function PauseDialog({ teamId, board, p, onClose }: { teamId: string; board: Board; p: Pause | null; onClose: (saved: boolean) => void }) {
  const [f, setF, clear] = useDraft(`${teamId}:pause:${p?.id ?? 'new'}`, { stageId: p?.stageId ?? board.flow.stages[0].id, text: p?.text ?? '', from: toLocal(p?.from), to: toLocal(p?.to) })
  const a = useAction(); const close = (saved: boolean) => { clear(); onClose(saved) }
  const go = () => a.run(async () => { await api(`/teams/${teamId}/pauses${p ? '/' + p.id : ''}`, p ? 'PATCH' : 'POST', { ...f, from: toISO(f.from), to: toISO(f.to) }); close(true) })
  return <Dialog title={p ? `Change the times: ${p.text}` : 'New pause'} onClose={() => close(false)} onSubmit={() => void go()} footer={<><Button onClick={() => close(false)}>Cancel</Button><Button type="submit" kind="primary" busy={a.busy} disabled={!f.text.trim()}>{p ? 'Save' : 'Set the pause'}</Button></>}>
    {!p && <><Field label="Where" error={a.error?.fields.stageId}><select value={f.stageId} onChange={(e) => setF({ ...f, stageId: e.target.value })}>{board.flow.stages.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</select></Field>
      <Field label="What it is for" hint="The whole team can read this." error={a.error?.fields.text}><input maxLength={300} placeholder="Demo for the program office" value={f.text} onChange={(e) => setF({ ...f, text: e.target.value })} /></Field></>}
    <Field label="From" hint={p ? 'Empty: as it was' : 'Empty: now'}><input type="datetime-local" value={f.from} onChange={(e) => setF({ ...f, from: e.target.value })} /></Field>
    <Field label="Until" hint="Empty: until somebody lifts it" error={a.error?.fields.to}><input type="datetime-local" value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} /></Field>
    <p className="upg-muted">This tells people to leave the environment alone. It pauses nothing itself.</p>
    <ErrorText error={a.error && !a.error.fields.to ? a.error : undefined} />
  </Dialog>
}

export function Reports({ board, teamId }: { board: Board; teamId: string }) {
  const env = (board.flow.stages.flatMap((s) => s.environments)[0] ?? 'dev1').replace(/[^\w.-]/g, '') // goes into a shell command
  const cmd = `curl -X PUT ${location.origin}${window.basename || ''}/plugins/${PLUGIN_ID}/api/v1/teams/${teamId}/running \\\n  -H "Authorization: Bearer $BOT_TOKEN" -H 'Content-Type: application/json' \\\n  -d '{"items":[{"environment":"${env}","app":"GitLab","version":"18.5.0"}]}'`
  return <details className="upg-section"><summary>What the environments report</summary><div className="upg-col">
    {board.running.length > 0 && <div className="upg-scroll"><table><thead><tr><th>Environment</th><th>App</th><th>Version</th><th>Reported</th></tr></thead><tbody>{board.running.map((r) => <tr key={r.environment + r.app}><td>{r.environment}</td><td>{r.app}</td><td>{r.versions.join(' and ')}</td><td>{elapsed(r.reportedAt, Date.now())} ago</td></tr>)}</tbody></table></div>}
    <p className="upg-muted">{board.running.length ? '' : 'Nothing reports versions yet, so people mark each upgrade. '}A bot that is in this team can send what each environment runs, from a pipeline or a CronJob. A stage then counts as upgraded once every one of its environments reports the version.</p>
    <pre><code>{cmd}</code></pre><div className="upg-row"><CopyButton label="Copy" text={cmd} /></div></div></details>
}
