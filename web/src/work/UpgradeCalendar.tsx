// Two weeks of pauses, one row a stage. A pause can belong to an upgrade, or to something else such as a demo.
import { useState } from 'react'
import { api } from '@/api/client'
import type { ID, Pause, UpgradeBoard } from '@/api/types'
import { displayName, useStore } from '@/state/store'
import { Button, Dialog, Field, Input, Select, ask, cx } from '@/ui'
import { errText, failed, toLocalInput } from './common'
import { isOn, overlaps, pauseEnd, span, when } from './upgrades'

const DAY = 864e5
export function Calendar({ teamId, board, now, reload }: { teamId: ID; board: UpgradeBoard; now: number; reload: () => unknown }) {
  const [week, setWeek] = useState(0); const [edit, setEdit] = useState<Pause | 'new' | null>(null); const users = useStore((s) => s.users)
  const t = new Date(now); const start = new Date(t.getFullYear(), t.getMonth(), t.getDate() - ((t.getDay() + 6) % 7) + week * 7); const days = Array.from({ length: 14 }, (_, i) => new Date(start.getFullYear(), start.getMonth(), start.getDate() + i)); const a = +start, b = +new Date(start.getFullYear(), start.getMonth(), start.getDate() + 14)
  const shown = board.pauses.filter((p) => +new Date(p.from) < b && pauseEnd(p) > a).sort((x, y) => +new Date(x.from) - +new Date(y.from)); const pct = (x: number) => ((Math.min(Math.max(x, a), b) - a) / (b - a)) * 100
  const stage = (id: string) => board.flow.stages.find((s) => s.id === id)
  return <section className="up-cal" aria-label="Pause calendar">
    <div className="up-bar"><h2 style={{ border: 0, padding: 0 }}>{days[0].toLocaleDateString([], { month: 'long', day: 'numeric' })} to {days[13].toLocaleDateString([], { month: 'long', day: 'numeric' })}</h2><span className="grow" />
      <Button small kind="quiet" onClick={() => setWeek(week - 1)}>Earlier</Button>{week !== 0 && <Button small kind="quiet" onClick={() => setWeek(0)}>This week</Button>}<Button small kind="quiet" onClick={() => setWeek(week + 1)}>Later</Button><Button small onClick={() => setEdit('new')}>New pause</Button></div>
    <div className="up-cal-scroll" aria-hidden><div className="up-cal-grid"><span /><div className="up-days">{days.map((d) => <span key={+d} className={cx((d.getDay() + 6) % 7 > 4 && 'off', d.toDateString() === t.toDateString() && 'today')}>{d.toLocaleDateString([], { weekday: 'short' })} {d.getDate()}</span>)}</div>
      {board.flow.stages.map((s) => { const rows: number[] = []; const l = shown.filter((p) => p.stageId === s.id).map((p) => { const from = +new Date(p.from); let r = rows.findIndex((e) => e <= from); if (r < 0) r = rows.push(0) - 1; rows[r] = pauseEnd(p); return { p, r } })
        return [<span key={s.id} className="up-stage">{s.name}</span>, <div key={s.id + 'l'} className="up-lane" style={{ height: Math.max(40, 14 + l.reduce((m, x) => Math.max(m, x.r + 1), 1) * 30) }}>{now >= a && now < b && <i className="up-now" style={{ left: pct(now) + '%' }} />}
          {l.map(({ p, r }) => <span key={p.id} className={cx('up-span', pauseEnd(p) === Infinity && 'open', pauseEnd(p) <= now && 'over')} style={{ left: pct(+new Date(p.from)) + '%', width: `max(10px, ${pct(pauseEnd(p)) - pct(+new Date(p.from))}%)`, top: 7 + r * 30 }} title={`${p.text}, ${span(p.from, p.to)}`}>{p.text}</span>)}</div>] })}</div></div>
    {!shown.length ? <p className="small muted">No pauses in these two weeks.</p> : <ul className="wk-plainlist">{shown.map((p) => { const over = pauseEnd(p) <= now, clash = overlaps(p, board.pauses, now)
      return <li key={p.id} className="wk-row"><span className="wk-rowmain" style={{ flexWrap: 'wrap', padding: '4px 0' }}><strong>{stage(p.stageId)?.name ?? p.stageId}</strong><span>{p.text}</span><span className="muted small">{p.liftedAt ? `lifted ${when(p.liftedAt)}` : p.to ? span(p.from, p.to) : `from ${when(p.from)} until lifted`}, set by {displayName(p.userId ? users[p.userId] : null)}</span>{clash.length > 0 && <span className="small up-warn">▲ Same time as {clash.map((c) => c.text).join(', ')}</span>}</span>
        {!over && !p.upgradeId && <span className="wk-rowend"><Button small kind="quiet" onClick={() => setEdit(p)}>Change</Button><Button small kind="quiet" onClick={async () => { const on = isOn(p, now); if (on || await ask({ title: 'Take this pause off?', body: `${p.text}, ${span(p.from, p.to)}`, action: 'Take it off' })) try { await api.post(`/pauses/${p.id}/lift`); await reload() } catch (e) { failed(e) } }}>{isOn(p, now) ? 'Lift' : 'Take it off'}</Button></span>}</li> })}</ul>}
    {edit && <PauseDialog teamId={teamId} board={board} p={edit === 'new' ? null : edit} onClose={(s) => { setEdit(null); if (s) void reload() }} />}
  </section>
}
function PauseDialog({ teamId, board, p, onClose }: { teamId: ID; board: UpgradeBoard; p: Pause | null; onClose: (saved: boolean) => void }) {
  const [f, setF] = useState({ stageId: p?.stageId ?? board.flow.stages[0].id, text: p?.text ?? '', from: toLocalInput(p?.from ?? null), to: toLocalInput(p?.to ?? null) }); const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const iso = (v: string) => (v ? new Date(v).toISOString() : null); const go = async () => { setBusy(true); setErr(''); try { const body = { ...f, from: iso(f.from), to: iso(f.to) }; await (p ? api.patch('/pauses/' + p.id, body) : api.post(`/teams/${teamId}/pauses`, body)); onClose(true) } catch (e) { setErr(errText(e)) } finally { setBusy(false) } }
  return <Dialog open onClose={() => onClose(false)} title={p ? 'Change the pause' : 'New pause'} onSubmit={() => void go()} footer={<><Button onClick={() => onClose(false)}>Cancel</Button><Button type="submit" kind="primary" busy={busy} disabled={!f.text.trim()}>{p ? 'Save' : 'Set the pause'}</Button></>}>
    {!p && <><Field label="Where">{(a) => <Select {...a} value={f.stageId} onChange={(e) => setF({ ...f, stageId: e.target.value })}>{board.flow.stages.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</Select>}</Field><Field label="What it is for" hint="The whole team can read this.">{(a) => <Input {...a} autoFocus maxLength={300} placeholder="Demo for the program office" value={f.text} onChange={(e) => setF({ ...f, text: e.target.value })} />}</Field></>}
    <div className="wk-two"><Field label="From" hint="Empty: now">{(a) => <Input {...a} type="datetime-local" value={f.from} onChange={(e) => setF({ ...f, from: e.target.value })} />}</Field><Field label="Until" hint="Empty: until somebody lifts it">{(a) => <Input {...a} type="datetime-local" value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} />}</Field></div>
    <p className="small muted">This tells people to leave the environment alone. It pauses nothing itself.</p>{err && <p className="wk-bad" role="alert">{err}</p>}
  </Dialog>
}
