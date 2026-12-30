import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight, CircleCheck, CircleStop, ClipboardCopy, Flag, Hand, Pause, Play, RefreshCw, Siren } from 'lucide-react'
import { Link, useLocation, useSearch } from 'wouter'
import { api } from '@/api/client'
import type { MyChannel } from '@/api/types'
import { clock, dayName, dayTime, full } from '@/lib/time'
import { useTeamId } from '@/shell/nav'
import { inTeam, useShared, useStore } from '@/state/store'
import { Button, Empty, IconButton, Select, TextArea } from '@/ui'
import { copy, ErrorBox, Loading, useLoad, useReloadOn } from './common'
import { draft, handover, limitNotice, replay, type Moment, type Shift } from './shift'
import './shift.css'

const kinds = { fired: Siren, resolved: CircleCheck, owner: Hand, decision: Flag, ended: CircleStop }
type Mode = 'replay' | 'handover'

export function ShiftView({ mode }: { mode: Mode }) {
  const [path, navigate] = useLocation(), asked = new URLSearchParams(useSearch()).get('channel')
  const team = useTeamId(), teams = useStore((s) => s.teams)
  const channels = useShared((s) => Object.values(s.channels).filter((c) => c.role && c.teamId && !c.archivedAt)
    .sort((a, b) => Number(inTeam(b, team)) - Number(inTeam(a, team)) || a.name.localeCompare(b.name)))
  const local = channels.filter((c) => inTeam(c, team))
  const preferred = mode === 'replay' ? ['alerts', 'incidents'] : ['incidents', 'alerts']
  const channel = asked ? channels.find((c) => c.id === asked) : preferred.map((slug) => local.find((c) => c.slug === slug)).find(Boolean) ?? channels[0]
  if (!channels.length) return <Empty title="No channels to show">Join a team channel to review its alerts and decisions.</Empty>
  return <div className="shift">
    <div className="shift-head">
      <h2>{mode === 'replay' ? 'Incident replay' : 'Shift handover'}</h2>
      <Select aria-label="Channel to review" value={channel?.id ?? ''} onChange={(e) => navigate(path + '?channel=' + e.target.value, { replace: true })}>
        {!channel && <option value="" disabled>Choose a channel</option>}
        {channels.map((c) => <option key={c.id} value={c.id}>#{c.name}{!inTeam(c, team) ? ' · ' + (teams[c.teamId!]?.name || 'Shared channel') : ''}</option>)}
      </Select>
    </div>
    {channel ? <Snapshot key={channel.id + mode} mode={mode} channel={channel} /> :
      <Empty title="Channel unavailable">Select a channel you still belong to.</Empty>}
  </div>
}

function Snapshot({ mode, channel }: { mode: Mode; channel: MyChannel }) {
  const q = useLoad(channel.id, () => api.get<Shift>(`/channels/${channel.id}/shift`))
  const [editing, setEditing] = useState(false)
  // Keep a stable point in time while reviewing, but invalidate removed or moved messages.
  useReloadOn(['message.deleted', 'messages.moved', 'message.updated'], q.reload, (d) => {
    if (d.message && !d.message.props?.dataRemoved) return false
    if ((d.channelId ?? d.message?.channelId) !== channel.id) return false
    const ids = new Set(d.messageIds ?? [d.id ?? d.message?.id])
    return !q.data || q.data.alerts.some((a) => ids.has(a.messageId)) || q.data.decisions.some((a) => ids.has(a.messageId))
  })
  useEffect(() => { setEditing(false) }, [q.data])
  if (q.error) return <ErrorBox error={q.error} retry={q.reload} />
  return <Loading q={q}>{(s) => <>
    <div className="shift-meta small muted">
      <span>Snapshot from {dayTime(s.at)}</span>
      <Button small kind="quiet" busy={q.loading} disabled={editing} onClick={() => void q.reload()}><RefreshCw size={14} aria-hidden />Refresh</Button>
      <Link href={'/work/' + (mode === 'replay' ? 'handover' : 'replay') + '?channel=' + channel.id}>{mode === 'replay' ? 'Prepare handover' : 'Replay events'}</Link>
    </div>
    {s.limited && <p className="wk-note" role="status">{limitNotice}</p>}
    {mode === 'replay' ? <Replay key={s.at} s={s} /> :
      <Handover key={s.at} s={s} channel={channel} onEdit={setEditing} />}
  </>}</Loading>
}

function momentText(m: Moment) { return dayTime(m.at) + ' · ' + m.detail + ' · ' + m.title }

function Replay({ s }: { s: Shift }) {
  const [filter, setFilter] = useState(''), [step, setStep] = useState(0), [playing, setPlaying] = useState(false)
  const items = useMemo(() => replay(s, filter), [s, filter])
  const options = useMemo(() => s.alerts.map((a) =>
    <option key={a.messageId} value={a.messageId}>{a.title || 'Alert'} · {dayTime(a.firedAt)}</option>), [s])
  const list = useRef<HTMLOListElement>(null)
  const current = items[step], last = items.length - 1
  const change = useCallback((next: number) => {
    setPlaying(false)
    setStep(Math.min(last, Math.max(0, next)))
  }, [last])
  useEffect(() => {
    if (!playing) return
    const pause = () => setPlaying(false)
    const timer = window.setTimeout(() => {
      setStep(step + 1)
      if (step + 1 === last) pause()
    }, 3000)
    document.addEventListener('visibilitychange', pause)
    return () => { window.clearTimeout(timer); document.removeEventListener('visibilitychange', pause) }
  }, [playing, step, last])
  useEffect(() => {
    const el = list.current, row = el?.children[step] as HTMLLIElement | undefined
    if (!el || !row) return
    // Scroll only the event list so the focused scrubber stays put.
    const y = row.offsetTop
    if (y < el.scrollTop || y + row.offsetHeight > el.scrollTop + el.clientHeight) el.scrollTop = y - el.clientHeight / 2 + row.offsetHeight / 2
  }, [step, filter])
  if (!current) return <Empty title="No alerts or decisions here yet">Choose a different channel or mark a message as a decision to add it to the timeline.</Empty>
  const Icon = kinds[current.kind]
  return <>
    {s.alerts.length > 0 && <div className="shift-filter">
      <Select aria-label="Filter replay by alert" value={filter} onChange={(e) => { setFilter(e.target.value); change(0) }}>
        <option value="">All channel events</option>
        {options}
      </Select>
      {filter && <span className="small muted">Includes channel decisions made or ended while the alert was active.</span>}
    </div>}
    <div className="shift-replay">
      <div className="shift-player">
        <div className="shift-controls">
          <IconButton label={playing ? 'Pause replay' : 'Play events'} disabled={!last} onClick={() => {
            if (step === last) setStep(0)
            setPlaying(!playing)
          }}>{playing ? <Pause size={18} /> : <Play size={18} />}</IconButton>
          <IconButton label="Previous event" disabled={!step} onClick={() => change(step - 1)}><ChevronLeft size={20} /></IconButton>
          <input aria-label="Replay timeline" type="range" min={0} max={last} value={step} disabled={!last}
            aria-valuetext={momentText(current)} onPointerDown={() => setPlaying(false)} onChange={(e) => change(e.target.valueAsNumber)} />
          <IconButton label="Next event" disabled={step === last} onClick={() => change(step + 1)}><ChevronRight size={20} /></IconButton>
        </div>
        <section aria-live="polite" aria-atomic="true" data-kind={current.kind}>
          <div className="shift-stamp small muted">
            <time dateTime={current.at} title={full(current.at)}>{dayTime(current.at)}</time>
            <span className="num">{step + 1} of {items.length}</span>
          </div>
          <h3><Icon size={21} aria-hidden />{current.detail}</h3>
          <p>{current.title}</p>
          <Link href={'/m/' + current.messageId}>Open original message</Link>
        </section>
      </div>
      <ol className="shift-events scroll" ref={list} aria-label="Events in time order" onFocus={() => setPlaying(false)}
        onKeyDown={(e) => {
          const next = e.key === 'ArrowUp' ? step - 1 : e.key === 'ArrowDown' ? step + 1 : e.key === 'Home' ? 0 : e.key === 'End' ? last : null
          if (next === null) return
          e.preventDefault()
          change(next)
          list.current?.children[next]?.querySelector('button')?.focus({ preventScroll: true })
        }}>
        {items.map((m, i) => <ReplayEvent key={i} event={m} before={items[i - 1]} index={i} active={step === i} change={change} />)}
      </ol>
    </div>
  </>
}

// During a scrub only the old and new selection need reformatting.
const ReplayEvent = memo(function ReplayEvent({ event: m, before, index, active, change }: {
  event: Moment; before?: Moment; index: number; active: boolean; change: (n: number) => void
}) {
  const Glyph = kinds[m.kind], day = dayName(m.at)
  return <li>
    {(!before || day !== dayName(before.at)) && <p className="small muted">{day}</p>}
    <button type="button" data-kind={m.kind} aria-current={active ? 'step' : undefined} tabIndex={active ? 0 : -1} onClick={() => change(index)}>
      <Glyph size={17} aria-hidden />
      <span><b>{m.detail}</b><span className="truncate small muted">{m.title}</span></span>
      <time className="small muted" dateTime={m.at} title={full(m.at)}>{clock(m.at)}</time>
    </button>
  </li>
})

function Handover({ s, channel, onEdit }: { s: Shift; channel: MyChannel; onEdit: (v: boolean) => void }) {
  const [hours, setHours] = useState(24)
  const [text, setText] = useState<string | null>(null)
  const [omitted, setOmitted] = useState(new Set<string>())
  const report = () => {
    const label = ['#' + channel.name, channel.classification].filter(Boolean).join(' · ')
    // Copied notes can be read on another day or in another time zone.
    setText(draft(label, full(s.at), location.origin, handover(s, hours, full), s.limited, omitted))
    onEdit(true)
  }
  if (text !== null) return <div className="shift-review">
    <label htmlFor="shift-draft"><b>Review and edit</b></label>
    <p className="small muted">Check names, links and channel restrictions before sharing. Copy your draft before leaving this screen. Nothing is sent automatically.</p>
    <TextArea id="shift-draft" autoFocus spellCheck rows={15} value={text} onChange={(e) => setText(e.target.value)} />
    <div className="shift-filter">
      <Button kind="primary" disabled={!text.trim()} onClick={() => void copy(text, 'Handover copied')}><ClipboardCopy size={16} aria-hidden />Copy handover</Button>
      <Button kind="quiet" onClick={() => { setText(null); onEdit(false) }}>Discard draft</Button>
    </div>
  </div>
  const groups = handover(s, hours, dayTime)
  return <>
    <div className="shift-filter">
      <Select aria-label="Include decisions from" value={hours} onChange={(e) => setHours(Number(e.target.value))}>
        {[8, 12, 24, 48, 168].map((n) => <option key={n} value={n}>Decisions · last {n === 168 ? '7 days' : n + ' hours'}</option>)}
      </Select>
      <Button kind="primary" onClick={report}>Review handover</Button>
    </div>
    <p className="small muted">Choose what to include. Open alerts, active run tasks and local board cards carry over across shifts.</p>
    {groups.map((g) => <section className="shift-section" key={g.title}>
      <h3>{g.title} <span className="num small muted">{g.items.length}</span></h3>
      {!g.items.length && <p className="small muted">None in this channel.</p>}
      {g.items.map((item) => <div key={item.key}>
        <label><input type="checkbox" checked={!omitted.has(item.key)} onChange={(e) => {
          const next = new Set(omitted)
          if (e.target.checked) next.delete(item.key)
          else next.add(item.key)
          setOmitted(next)
        }} />
          <span>{item.title}<span className="small muted">{item.detail}</span></span>
        </label>
        <Link className="small" href={item.href} aria-label={'Open ' + item.title}>Open</Link>
      </div>)}
    </section>)}
  </>
}
