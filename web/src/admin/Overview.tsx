import { useState } from 'react'
import { CircleAlert, CircleCheck, CircleMinus, RefreshCw } from 'lucide-react'
import { api } from '@/api/client'
import type { SystemOverview } from '@/api/types'
import { IconButton } from '@/ui'
import { Load, useLoad } from '@/shell/hooks'
import { bytes } from '@/lib/bytes'
import { ago, full } from '@/lib/time'
import { Section, Table } from './lib'

const num = (n: number) => n.toLocaleString()

export function Overview() {
  const q = useLoad(() => api.get<SystemOverview>('/admin/overview'), [])
  return <Section title="Overview" actions={<IconButton label="Refresh" onClick={q.reload}><RefreshCw size={16} /></IconButton>}>
    <Load from={q}>{(o) => <>
      <h3>Health checks</h3>
      <ul className="adm-health">{[...o.health].sort((a, b) => Number(a.ok) - Number(b.ok) || Number(a.off) - Number(b.off)).map((h) => <li key={h.name} className={h.off ? 'off' : h.ok ? 'ok' : 'bad'}>
        {h.off ? <CircleMinus size={16} aria-hidden /> : h.ok ? <CircleCheck size={16} aria-hidden /> : <CircleAlert size={16} aria-hidden />}<strong>{h.name}</strong><span className="sr">{h.off ? 'not in use' : h.ok ? 'healthy' : 'problem'}</span><span>{!h.ok && 'Problem: '}{h.detail}</span></li>)}</ul>

      <h3>Pods in use</h3>
      <p className="muted small">A pod is listed while people are connected to it.</p>
      <Table label="Pods" head={['Pod', 'People connected', 'Last report']} empty={!o.pods.length && 'No pod has reported yet.'}>
        {o.pods.map((p) => <tr key={p.name}><td className="mono">{p.name}</td><td className="num">{num(p.users)}</td><td title={full(p.updatedAt)}>{ago(p.updatedAt)}</td></tr>)}
      </Table>

      <h3>Totals</h3>
      <dl className="adm-counts">
        {([['People', num(o.counts.users)], ['Active today', num(o.counts.activeToday)], ['Teams', num(o.counts.teams)], ['Channels', num(o.counts.channels)], ['Messages', num(o.counts.messages)], ['Messages today', num(o.counts.messagesToday)], ['Files', num(o.counts.files)], ['File storage', bytes(o.counts.storageBytes)], ['Database', bytes(o.counts.databaseBytes)], ['Version', o.version], ['FIPS mode', o.fips ? 'On' : 'Off']] as const)
          .map(([k, v]) => <div key={k}><dt>{k}</dt><dd className="num">{v}</dd></div>)}
      </dl>

      <h3>Messages by day</h3>
      <DayChart days={o.messagesByDay} />

      <h3>Background jobs</h3>
      <Table label="Background jobs" head={['Job', 'Last run', 'Last error']} empty={!o.jobs.length && 'No job has run yet.'}>
        {o.jobs.map((j) => <tr key={j.name}><td className="mono">{j.name}</td><td>{j.lastRunAt ? <span title={full(j.lastRunAt)}>{ago(j.lastRunAt)}</span> : 'Not yet'}</td><td className={j.lastError ? 'adm-bad' : 'muted'}>{j.lastError || 'None'}</td></tr>)}
      </Table>
    </>}</Load>
  </Section>
}

const day = (d: string, o: Intl.DateTimeFormatOptions) => new Date(d.slice(0, 10) + 'T12:00:00').toLocaleDateString([], o)
/** A round number at or above n, for the axis. */
const ceiling = (n: number) => { if (n <= 4) return 4; const p = 10 ** Math.floor(Math.log10(n)); return [1, 2, 4, 5, 10].map((m) => m * p).find((v) => v >= n)! }

/** One series, one colour: bars from a common baseline, the value on hover or arrow keys, and a table behind it. */
function DayChart({ days }: { days: SystemOverview['messagesByDay'] }) {
  const [at, setAt] = useState<number | null>(null)
  if (!days.length) return <p className="muted small">No messages yet.</p>
  const max = ceiling(Math.max(...days.map((d) => d.count)))
  const W = 720, H = 150, L = 44, B = 20, T = 8
  const step = (W - L) / days.length, bar = Math.max(2, Math.min(24, step - 2))
  const y = (v: number) => T + (H - T - B) * (1 - v / max)
  const shown = at === null ? days.length - 1 : at
  const path = (i: number) => {
    const x = L + i * step + (step - bar) / 2, top = y(days[i].count), base = y(0), h = base - top
    if (!days[i].count) return ''
    const r = Math.min(4, bar / 2, h)
    return `M${x} ${base}V${top + r}Q${x} ${top} ${x + r} ${top}H${x + bar - r}Q${x + bar} ${top} ${x + bar} ${top + r}V${base}Z`
  }
  return <figure className="adm-chart">
    <figcaption className="small" aria-live="polite"><strong className="num">{num(days[shown].count)}</strong> <span className="muted">on {day(days[shown].day, { weekday: 'short', month: 'short', day: 'numeric' })}</span></figcaption>
    <svg viewBox={`0 0 ${W} ${H}`} role="img" tabIndex={0} aria-label={`Messages per day over the last ${days.length} days. Use the left and right arrow keys to read a day; the table below lists every value.`}
      onMouseLeave={() => setAt(null)} onBlur={() => setAt(null)}
      onKeyDown={(e) => { if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') { e.preventDefault(); setAt(Math.max(0, Math.min(days.length - 1, shown + (e.key === 'ArrowLeft' ? -1 : 1)))) } }}>
      {[0, max / 2, max].map((v) => <g key={v}><line x1={L} x2={W} y1={y(v)} y2={y(v)} className={v ? 'grid' : 'base'} /><text x={L - 6} y={y(v) + 4} textAnchor="end">{v >= 10000 ? v / 1000 + 'k' : num(v)}</text></g>)}
      {days.map((d, i) => <g key={d.day} onMouseEnter={() => setAt(i)}>
        <rect x={L + i * step} y={T} width={step} height={H - T - B} fill="transparent"><title>{`${day(d.day, { month: 'short', day: 'numeric' })}: ${num(d.count)}`}</title></rect>
        <path d={path(i)} className={at === i ? 'bar on' : 'bar'} />
      </g>)}
      {[0, Math.floor((days.length - 1) / 2), days.length - 1].filter((v, i, l) => l.indexOf(v) === i).map((i) => <text key={i} x={L + i * step + step / 2} y={H - 5} textAnchor={i === 0 ? 'start' : i === days.length - 1 ? 'end' : 'middle'}>{day(days[i].day, { month: 'short', day: 'numeric' })}</text>)}
    </svg>
    <details><summary className="small">Show as a table</summary>
      <Table label="Messages by day" head={['Day', 'Messages']}>{[...days].reverse().map((d) => <tr key={d.day}><td>{day(d.day, { weekday: 'short', month: 'short', day: 'numeric' })}</td><td className="num">{num(d.count)}</td></tr>)}</Table>
    </details>
  </figure>
}
