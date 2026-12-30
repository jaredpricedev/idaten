// What runs where: apps down the side, environments across, in the order of the upgrade stages. Muster keeps the record
// from what the clusters report and what people write beside it. It deploys, approves and pauses nothing.
import { Copy, Search } from 'lucide-react'
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useSearch } from 'wouter'
import { api } from '@/api/client'
import type { ID, RunningVersion, UpgradeBoard } from '@/api/types'
import { openPanel, usePanel } from '@/state/panel'
import { displayName, useShared, useStore } from '@/state/store'
import { full } from '@/lib/time'
import { Avatar, Button, Empty, Input, Select, Skeleton, cx } from '@/ui'
import { ErrorBox, copy, useLoad, useNow, useReloadOn } from './common'
import { APP_COLUMN, STATE, STATES, column, environments, key, readFilters, reportCommand, rows, shortDigest, versionText, writeFilters, type Filters, type Row } from './running'
import { useRunning } from './runningData'
import { elapsed, isOld, reportAge } from './upgrades'
import './running.css'

/** Where the keyboard goes back to when the panel closes. */
export let opener: HTMLElement | null = null
const NARROW = 640

export function State({ r, now }: { r: RunningVersion; now: number }) {
  const since = r.state === 'healthy' ? r.healthySince : r.stateSince
  return <span className="rn-state" data-state={r.state} title={since ? `${STATE[r.state]} since ${full(since)}` : undefined}>
    <span className="rn-dot" aria-hidden />{r.state === 'unknown' ? 'State unknown' : <><b>{STATE[r.state]}</b>{since && <span className="muted">for {elapsed(since, now)}</span>}</>}
  </span>
}

export function Running({ teamId }: { teamId: ID }) {
  const q = useRunning(teamId); const now = useNow()
  // Only the order of the environments is read from the upgrade screen.
  const flow = useLoad('flow' + teamId, async () => (await api.get<UpgradeBoard>(`/teams/${teamId}/upgrades`)).flow)
  useReloadOn(['upgrade.changed'], flow.reload, (d) => d.teamId === teamId && !d.upgradeId)
  const search = useSearch(); const [, nav] = useLocation(); const f = readFilters(search)
  const put = (p: Partial<Filters>) => nav('/work/running' + writeFilters(search, { ...f, ...p }), { replace: true })
  const me = useStore((s) => s.me!.id)
  const panel = usePanel((s) => s.panel); const open = panel?.kind === 'running' && panel.teamId === teamId ? key(panel) : ''
  const box = useRef<HTMLDivElement>(null); const [narrow, setNarrow] = useState(() => matchMedia('(max-width: 760px)').matches)
  useLayoutEffect(() => {
    const el = box.current; if (!el) return
    const see = () => setNarrow(el.clientWidth < NARROW); see()
    const o = new ResizeObserver(see); o.observe(el); return () => o.disconnect()
  }, [])
  const items = q.data?.items
  const envs = useMemo(() => environments(items ?? [], flow.data?.stages ?? []), [items, flow.data])
  // Only the owners' names: news about anybody else does not redraw the grid.
  const names = useShared((s) => Object.fromEntries((items ?? []).flatMap((r) => (r.ownerId ? [[r.ownerId, displayName(s.users[r.ownerId])]] : []))))
  const name = (id: ID | null) => (id ? (names[id] ?? '') : '')
  const shown = rows(items ?? [], f, me, name)
  const owners = [...new Set((items ?? []).map((r) => r.ownerId).filter((i): i is ID => !!i && i !== me))].sort((a, b) => name(a).localeCompare(name(b)))
  const filtered = !!(f.owner || f.state || f.q || f.differ)
  const select = (r: RunningVersion, el: HTMLElement) => { opener = el; openPanel({ kind: 'running', teamId, environment: r.environment, app: r.app }) }
  // The order of the columns has to be known before they are drawn, so that nothing moves afterwards.
  const ready = !!items && (!!flow.data || !!flow.error)
  return <div className="rn" ref={box} onKeyDown={(e) => { if (e.key === 'Escape' && open && !e.defaultPrevented) { e.preventDefault(); openPanel(null) } }}>
    {q.error && <ErrorBox error={q.error} retry={q.reload} />}
    {!ready ? !q.error && <Skeleton /> : !items.length ? <Start teamId={teamId} env={flow.data?.stages.flatMap((s) => s.environments)[0] ?? 'dev1'} /> : <>
      <div className="rn-bar">
        <label className="rn-search"><Search size={15} aria-hidden /><Input type="search" aria-label="Search apps, environments, versions, digests and owners" placeholder="App, version, digest, owner" value={f.q} onChange={(e) => put({ q: e.target.value })} /></label>
        <Select aria-label="Owner" value={f.owner} onChange={(e) => put({ owner: e.target.value })}>
          <option value="">Any owner</option><option value="me">Mine</option><option value="none">Nobody</option>
          {owners.map((i) => <option key={i} value={i}>{name(i)}</option>)}
        </Select>
        <Select aria-label="State" value={f.state} onChange={(e) => put({ state: e.target.value as Filters['state'] })}>
          <option value="">Any state</option>{STATES.map((s) => <option key={s} value={s}>{STATE[s]}</option>)}
        </Select>
        <label className="wk-check"><input type="checkbox" checked={f.differ} onChange={(e) => put({ differ: e.target.checked })} />Only where environments differ</label>
        {filtered && <Button small kind="quiet" onClick={() => put({ owner: '', state: '', q: '', differ: false })}>Clear</Button>}
        <span className="rn-count muted small" role="status">{shown.length} {shown.length === 1 ? 'app' : 'apps'}, {envs.length} {envs.length === 1 ? 'environment' : 'environments'}</span>
      </div>
      {!shown.length ? <p className="muted small">Nothing matches these filters.</p>
        : narrow ? <ByEnvironment envs={envs} rows={shown} open={open} now={now} name={name} onPick={select} />
        : <Matrix envs={envs} rows={shown} open={open} now={now} name={name} onPick={select} />}
      <details className="wk-more"><summary>How this is filled</summary><div className="col" style={{ gap: 'var(--s3)' }}>
        <p className="small muted">A bot in this team reports what each cluster runs. People set the owner and the decision. Muster only keeps the record: it deploys, approves and pauses nothing. An entry with no report for a day is marked as old.</p>
        <Command teamId={teamId} env={envs[0]?.name ?? 'dev1'} />
      </div></details>
    </>}
  </div>
}

function Command({ teamId, env }: { teamId: ID; env: string }) {
  const cmd = reportCommand(location.origin, teamId, env)
  return <><pre className="up-snippet"><code>{cmd}</code></pre><div><Button small onClick={() => void copy(cmd)}><Copy size={14} aria-hidden />Copy</Button></div></>
}
function Start({ teamId, env }: { teamId: ID; env: string }) {
  return <div className="rn-start">
    <h2>Nothing reports to this team yet</h2>
    <p>This page shows the version, image digest and state of each app in each environment, who looks after it and the decision behind it. It fills from reports. Muster has no access to your clusters and deploys nothing.</p>
    <ol>
      <li>Create a bot with a token, and add the bot to this team.</li>
      <li>Send what runs, from a pipeline or a CronJob. Set <code>DIGEST</code> to the 64 hex digits of the image.</li>
    </ol>
    <Command teamId={teamId} env={env} />
    <p className="small muted">For a script that reads a cluster with kubectl and reports all of it, see “What runs where” in the integrations guide.</p>
  </div>
}

type Env = { name: string; stage: string }
interface ViewProps { envs: Env[]; rows: Row[]; open: string; now: number; name: (id: ID | null) => string; onPick: (r: RunningVersion, el: HTMLElement) => void }

function describe(r: RunningVersion, row: Row, owner: string, now: number) {
  const since = r.state === 'healthy' ? r.healthySince : r.stateSince
  return [`${r.app} in ${r.environment}`, `version ${versionText(r.versions)}${row.spread.behind.has(r.environment) ? ', behind the newest' : ''}`,
    row.spread.images.has(r.environment) && 'its image differs from other environments with this version', `${STATE[r.state].toLowerCase()}${since ? ` for ${elapsed(since, now)}` : ''}`,
    owner ? `looked after by ${owner}` : 'no owner', isOld(r, now) && `old report, ${reportAge(r)}`].filter(Boolean).join(', ')
}

function Version({ r, row }: { r: RunningVersion; row: Row }) {
  return <span className="rn-version">
    <b className={cx('mono', row.spread.behind.has(r.environment) && 'rn-behind')}>{versionText(r.versions)}</b>
    {r.digests.length > 0 && <span className={cx('mono rn-digest', row.spread.images.has(r.environment) && 'rn-odd')}>{shortDigest(r.digests[0])}{r.digests.length > 1 && ` +${r.digests.length - 1}`}</span>}
  </span>
}
function Owner({ id }: { id: ID | null }) {
  const u = useStore((s) => (id ? s.users[id] : undefined))
  return id ? <span className="rn-owner"><Avatar user={u} size={16} /><span className="truncate">{displayName(u)}</span></span> : <span className="rn-owner muted">No owner</span>
}
const Old = ({ r, now }: { r: RunningVersion; now: number }) => (isOld(r, now) ? <span className="rn-old">Old report, {reportAge(r)}</span> : null)
const differs = (r: Row) => [r.spread.versions > 1 && `${r.spread.versions} versions`, r.spread.images.size > 0 && 'same tag, different images'].filter(Boolean).join(', ')

/** A grid for the keyboard: one tab stop, arrows move between the cells that are there. */
function Matrix({ envs, rows, open, now, name, onPick }: ViewProps) {
  const [at, setAt] = useState<[number, number]>([0, 0]); const body = useRef<HTMLTableSectionElement>(null)
  const view = useRef<HTMLDivElement>(null); const [room, setRoom] = useState(0)
  useLayoutEffect(() => { const el = view.current!; const see = () => setRoom(el.clientWidth); see(); const o = new ResizeObserver(see); o.observe(el); return () => o.disconnect() }, [])
  const col = room ? column(room, envs.length) : 0
  // The panel takes room from the grid; the chosen cell stays in sight.
  useEffect(() => { if (open) body.current?.querySelector('[aria-pressed="true"]')?.closest('td')?.scrollIntoView({ block: 'nearest', inline: 'nearest' }) }, [open, col])
  const there = (y: number, x: number) => !!rows[y]?.cells.has(envs[x]?.name)
  const first = (): [number, number] => [0, Math.max(0, envs.findIndex((e) => rows[0].cells.has(e.name)))]
  const stop = there(...at) ? at : first()
  const move = (e: React.KeyboardEvent) => {
    const d: Record<string, [number, number]> = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1], Home: [0, -1], End: [0, 1] }
    const step = d[e.key]; if (!step || e.altKey || e.ctrlKey || e.metaKey) return
    e.preventDefault()
    let [y, x] = stop
    if (e.key === 'Home' || e.key === 'End') x = e.key === 'Home' ? -1 : envs.length
    for (;;) {
      if (e.key === 'Home') x += 1; else if (e.key === 'End') x -= 1; else { y += step[0]; x += step[1] }
      if (y < 0 || y >= rows.length || x < 0 || x >= envs.length) return
      if (there(y, x)) break
    }
    setAt([y, x]); body.current?.querySelector<HTMLElement>(`[data-at="${y}.${x}"]`)?.focus()
  }
  // Scrolled sideways, the column of names gets an edge, so that what passes under it does not look cut off.
  return <div className="rn-scroll" ref={view} onScroll={(e) => e.currentTarget.toggleAttribute('data-scrolled', e.currentTarget.scrollLeft > 0)}><table className="rn-table" style={col ? { width: APP_COLUMN + envs.length * col } : { maxWidth: 220 + envs.length * 300 }}>
    <caption className="sr">What runs where. Use the arrow keys to move between cells.</caption>
    <thead><tr><th scope="col" className="rn-app">App</th>{envs.map((e) => <th key={e.name} scope="col">{e.name}{e.stage && e.stage !== e.name && <small>{e.stage}</small>}</th>)}</tr></thead>
    <tbody ref={body} onKeyDown={move}>{rows.map((row, y) => <tr key={row.app}>
      <th scope="row" className="rn-app"><span>{row.app}</span>{differs(row) && <small>{differs(row)}</small>}</th>
      {envs.map((e, x) => { const r = row.cells.get(e.name); return <td key={e.name}>{r ? <button type="button" className={cx('rn-cell', !row.hit.has(e.name) && 'rn-dim')} data-at={`${y}.${x}`} tabIndex={stop[0] === y && stop[1] === x ? 0 : -1}
        aria-pressed={open === key(r)} aria-label={describe(r, row, name(r.ownerId), now)} onFocus={() => setAt([y, x])} onClick={(ev) => onPick(r, ev.currentTarget)}>
        <Version r={r} row={row} /><State r={r} now={now} /><Owner id={r.ownerId} /><Old r={r} now={now} /></button> : <span className="rn-none"><span aria-hidden>–</span><span className="sr">Not reported</span></span>}</td> })}
    </tr>)}</tbody>
  </table></div>
}

function ByEnvironment({ envs, rows, open, now, name, onPick }: ViewProps) {
  return <div className="rn-byenv">{envs.map((e) => { const l = rows.filter((row) => row.hit.has(e.name)); return l.length > 0 && <section key={e.name} aria-label={e.name}>
    <h2>{e.name}{e.stage && e.stage !== e.name && <small>{e.stage}</small>}</h2>
    <ul>{l.map((row) => { const r = row.cells.get(e.name)!; return <li key={row.app}><button type="button" className="rn-item" aria-pressed={open === key(r)} aria-label={describe(r, row, name(r.ownerId), now)} onClick={(ev) => onPick(r, ev.currentTarget)}>
      <span className="rn-name truncate">{row.app}</span><Version r={r} row={row} /><State r={r} now={now} /><Owner id={r.ownerId} /><Old r={r} now={now} /></button></li> })}</ul>
  </section> })}</div>
}
