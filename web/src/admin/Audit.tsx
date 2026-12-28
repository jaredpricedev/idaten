import { Fragment, useState } from 'react'
import { ChevronDown, ChevronRight, Download } from 'lucide-react'
import { api } from '@/api/client'
import type { AuditEntry } from '@/api/types'
import { Input, Pill, Select } from '@/ui'
import { Failed, Wait, useDebounced } from '@/shell/hooks'
import { full } from '@/lib/time'
import { More, Section, Table, query, usePaged } from './lib'

const EMPTY = { q: '', actor: '', action: '', outcome: '', from: '', to: '' }
const stamp = (t: string) => new Date(t).toLocaleString([], { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })

export function Audit() {
  const [f, setF] = useState(EMPTY)
  const params = useDebounced(f, 300)
  const list = usePaged<AuditEntry>('/admin/audit', { ...params, limit: '100' })
  const [open, setOpen] = useState<number | null>(null)
  const input = (key: keyof typeof EMPTY, label: string, type = 'text', placeholder = '') =>
    <label className="adm-filter">{label}<Input type={type} value={f[key]} placeholder={placeholder} onChange={(e) => setF({ ...f, [key]: e.target.value })} /></label>
  const exportUrl = (format: string) => api.url('/admin/audit/export') + query({ ...params, format })
  return <Section title="Audit log" actions={<div className="adm-exports">
    <a className="btn sm" href={exportUrl('csv')} download><Download size={15} />CSV</a><a className="btn sm" href={exportUrl('jsonl')} download><Download size={15} />JSONL</a></div>}>
    <div className="adm-filters">
      {input('q', 'Search', 'search', 'Any field')}{input('actor', 'Who', 'text', 'Username')}{input('action', 'Action', 'text', 'user. or user.changed')}
      <label className="adm-filter">Outcome<Select value={f.outcome} onChange={(e) => setF({ ...f, outcome: e.target.value })}><option value="">Any</option><option value="success">Success</option><option value="denied">Denied</option><option value="failure">Failure</option></Select></label>
      {input('from', 'From', 'date')}{input('to', 'To', 'date')}
    </div>
    {list.error ? <Failed error={list.error} retry={list.reload} /> : !list.items ? <Wait /> : <>
      <Table label="Audit log" head={['', 'Time', 'Who', 'Action', 'Target', 'Outcome', 'Address']} empty={!list.items.length && 'No entries match these filters.'}>
        {list.items.map((e) => <Fragment key={e.id}>
          <tr className="adm-audit">
            <td><button type="button" className="icon-btn sm" aria-expanded={open === e.id} aria-label={`Details of ${e.action}`} onClick={() => setOpen(open === e.id ? null : e.id)}>{open === e.id ? <ChevronDown size={14} /> : <ChevronRight size={14} />}</button></td>
            <td className="num adm-nowrap">{stamp(e.at)}</td><td>{e.actorName || <span className="muted">system</span>}</td><td className="mono">{e.action}</td>
            <td>{e.targetType} <span className="mono muted" title={e.targetId}>{e.targetId.length > 12 ? '…' + e.targetId.slice(-8) : e.targetId}</span></td>
            <td>{e.outcome === 'success' ? 'Success' : <Pill tone="danger">{e.outcome === 'denied' ? 'Denied' : 'Failure'}</Pill>}</td><td className="mono">{e.ip}</td>
          </tr>
          {open === e.id && <tr><td /><td colSpan={6}><dl className="adm-facts"><div><dt>When</dt><dd>{full(e.at)}</dd></div><div><dt>Target ID</dt><dd className="mono">{e.targetId || 'None'}</dd></div><div><dt>Actor ID</dt><dd className="mono">{e.actorId ?? 'None'}</dd></div></dl>
            <pre className="adm-json">{JSON.stringify(e.detail ?? {}, null, 2)}</pre></td></tr>}
        </Fragment>)}
      </Table>
      <More next={list.next} busy={list.busy} onClick={list.more} />
    </>}
  </Section>
}
