import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useLocation, useSearch } from 'wouter'
import { FileText, History, Search, X } from 'lucide-react'
import { api } from '@/api/client'
import type { SearchResult, User } from '@/api/types'
import { Avatar, Button, cx, Empty, Switch, Tabs } from '@/ui'
import { addUsers, displayName, get, need, useStore } from '@/state/store'
import { openPanel } from '@/state/panel'
import { bytes } from '@/lib/bytes'
import { full, stamp } from '@/lib/time'
import { sanitize } from '@/lib/markdown'
import { fail, Load, useDebounced, useLoad } from '@/shell/hooks'
import { inPractice } from '@/practice/on'
import { rank } from '@/shell/fuzzy'
import { go, useNav, useTeamId } from '@/shell/nav'
import { ChannelIcon, placeName } from './CatchUp'
import { PinSearch, PinnedSearches } from './PinnedSearch'
import { useListKeys } from './List'
import { at as tokenAt, chips, complete, day, OPS, VALUES, without, type Op } from './query'

const RECENT = 'idaten.searches'
const recents = (): string[] => { if (inPractice) return []; try { const l = JSON.parse(localStorage.getItem(RECENT) ?? '[]'); return Array.isArray(l) ? l.filter((x) => typeof x === 'string') : [] } catch { return [] } }
const remember = (q: string) => inPractice || localStorage.setItem(RECENT, JSON.stringify([q, ...recents().filter((x) => x !== q)].slice(0, 8)))
type Tab = 'all' | 'messages' | 'files' | 'pages' | 'people'

export function SearchView() {
  const params = new URLSearchParams(useSearch()), q = params.get('q') ?? ''; const [, nav] = useLocation(); const team = useTeamId(); const many = useStore((s) => Object.values(s.teams).filter((t) => t.role).length > 1); const here = !!team && params.get('team') === team;
  const setHere = (yes: boolean) => { if (yes && team) params.set('team', team); else params.delete('team'); nav('/search?' + params, { replace: true }) }; const [tab, setTab] = useState<Tab>('all'); const [old, setOld] = useState(recents); const box = useRef<HTMLDivElement>(null); const [busy, setBusy] = useState(false)
  const run = (v: string) => { v = v.trim(); if (v) { remember(v); setOld(recents()) } nav('/search' + (v ? '?q=' + encodeURIComponent(v) + (here ? '&team=' + team : '') : ''), { replace: !q }) }
  const get1 = (cursor?: string, signal?: AbortSignal) => api.get<SearchResult>('/search', { q, teamId: here ? team : undefined, cursor }, signal).then((r) => { addUsers(r.users); need([...r.messages.map((m) => m.message.userId), ...r.files.map((f) => f.userId)]); return r })
  const l = useLoad((s) => (q ? get1(undefined, s) : Promise.resolve(null)), [q, here, team]); useEffect(() => setTab('all'), [q]); useListKeys(box)
  const more = async () => { setBusy(true); try { const r = await get1(l.data!.nextCursor); l.setData((d) => d && { ...d, nextCursor: r.nextCursor, messages: [...d.messages, ...r.messages.filter((m) => !d.messages.some((x) => x.message.id === m.message.id))] }) } catch (e) { fail(e) } finally { setBusy(false) } }
  const show = (t: Tab) => tab === 'all' || tab === t; const cut = <T,>(x: T[], n: number) => (tab === 'all' ? x.slice(0, n) : x)
  return <><header className="view-head find-head"><h1 className="sr">Search</h1><Box key={q} q={q} run={run} /></header>
    {q && <PinSearch key={q + ':' + here + ':' + team} q={q} teamId={here ? team : undefined} box={box} reload={l.reload} paged={busy || (l.data?.messages.length ?? 0) > 20} />}
    <div className="view-body scroll" ref={box}>
      {q && chips(q).length > 0 && <div className="find-chips" aria-label="Filters">{chips(q).map((t) => <button key={t.start} className="find-chip" onClick={() => run(without(q, t))} aria-label={`Remove filter ${t.text}`}><span className="muted">{t.op}</span> {t.value}<X size={13} aria-hidden /></button>)}</div>}
      {!q ? <div className="find-start"><PinnedSearches />{old.length > 0 && <section><h2>Recent searches</h2>{old.map((x) => <div key={x} className="find-old"><button className="sh-pick grow" onClick={() => run(x)}><History size={16} aria-hidden /><span className="truncate">{x}</span></button><button className="icon-btn sm" aria-label={`Forget ${x}`} onClick={() => { localStorage.setItem(RECENT, JSON.stringify(old.filter((y) => y !== x))); setOld(recents()) }}><X size={14} /></button></div>)}</section>}
        <section><h2>Narrow it down</h2><dl className="find-help">{OPS.map((o) => <div key={o.op}><dt className="mono">{o.op}:</dt><dd>{o.hint}</dd></div>)}<div><dt className="mono">"exact words"</dt><dd>in this order</dd></div><div><dt className="mono">-word</dt><dd>without this word</dd></div></dl></section></div>
        : <Load from={l} lines={8}>{(d) => { if (!d) return null
          const n = { messages: d.messages.length, files: d.files.length, pages: d.pages.length, people: d.users.filter((u) => isHit(u, q)).length }; const people = d.users.filter((u) => isHit(u, q))
          return <><div className="sh-list-tabs find-tabs"><Tabs label="Kinds of result" value={tab} onChange={setTab} items={([['all', 'All'], ['messages', 'Messages'], ['files', 'Files'], ['pages', 'Pages'], ['people', 'People']] as [Tab, string][]).filter(([k]) => k === 'all' || n[k as 'files'] > 0).map(([id, name]) => ({ id, label: id === 'all' ? name : `${name} (${n[id as 'files']}${id === 'messages' && d.nextCursor ? '+' : ''})` }))} />{many && <label className="row small"><Switch label="Only this team" checked={here} onChange={setHere} />Only {get().teams[team ?? '']?.name}</label>}</div>
            {!n.messages && !n.files && !n.pages && !n.people ? <Empty title="No results" action={chips(q).length > 0 && <Button onClick={() => run(chips(q).reduceRight((s, t) => without(s, t), q))}>Search without the filters</Button>}>{chips(q).some((t) => t.op === 'in') ? 'Check the channel name, or search everywhere.' : 'Try fewer or shorter words. Part of a word is enough.'}</Empty> : <>
              {show('people') && people.length > 0 && <Group name="People" all={tab === 'all' && people.length > 3 ? () => setTab('people') : undefined}>{cut(people, 3).map((u) => <li key={u.id} className="sh-list-row" data-list-row={u.id}><Avatar user={u} size={30} presence={u.presence} /><button className="sh-list-main" data-open-row onClick={() => openPanel({ kind: 'user', userId: u.id })}><b>{displayName(u)}</b><span className="small muted">@{u.username}{u.title && `, ${u.title}`}</span></button></li>)}</Group>}
              {show('pages') && d.pages.length > 0 && <Group name="Pages" all={tab === 'all' && d.pages.length > 3 ? () => setTab('pages') : undefined}>{cut(d.pages, 3).map((p) => <li key={p.id} className="sh-list-row" data-list-row={p.id}><span className="cu-face"><FileText size={19} aria-hidden /></span><button className="sh-list-main" data-open-row onClick={() => go(`/c/${p.channelId}/pages/${p.id}`)}><b>{p.title || 'Untitled'}</b><Snippet html={p.snippet} /></button></li>)}</Group>}
              {show('files') && d.files.length > 0 && <Group name="Files" all={tab === 'all' && d.files.length > 3 ? () => setTab('files') : undefined}>{cut(d.files, 3).map((f) => <li key={f.file.id} className="sh-list-row" data-list-row={f.file.id}><span className="cu-face">{f.file.hasThumb ? <img className="find-thumb" src={`/api/v1/files/${f.file.id}/thumb`} alt="" loading="lazy" /> : <FileText size={19} aria-hidden />}</span><button className="sh-list-main" data-open-row onClick={() => go('/m/' + f.messageId)}><b className="truncate">{f.file.name}</b><span className="small muted num">{bytes(f.file.size)} from <Who id={f.userId} />, {stamp(f.createdAt)}</span></button><a className="btn sm" href={`/api/v1/files/${f.file.id}`} download={f.file.name}>Download</a></li>)}</Group>}
              {show('messages') && d.messages.length > 0 && <Group name={tab === 'messages' || (!n.files && !n.pages && !n.people) ? '' : 'Messages'}>{d.messages.map(({ message: m, channel, snippet }) => <li key={m.id} className="sh-list-row" data-list-row={m.id}><Face id={m.userId} /><button className="sh-list-main" data-open-row onClick={() => go('/m/' + m.id)}><span className="cu-line"><span className="cu-who truncate"><b>{m.props?.overrideName || <Who id={m.userId} />}</b> <span className="cu-where in"><ChannelIcon kind={channel.kind} size={13} />{placeName(channel)}{m.rootId && ', in a thread'}</span></span><time className="cu-at num" title={full(m.createdAt)}>{stamp(m.createdAt)}</time></span><Snippet html={snippet} /></button></li>)}{d.nextCursor && <li className="sh-list-more"><Button busy={busy} onClick={() => void more()}>Show more</Button></li>}</Group>}
            </>}</> }}</Load>}
    </div></>
}
/** The people list also carries authors of the results; only those who match the words are results themselves. */
const isHit = (u: User, q: string) => { const w = q.toLowerCase().split(/\s+/).filter((x) => x && !/^-|:/.test(x)).map((x) => x.replace(/"/g, '')); const t = `${u.displayName} ${u.username} ${u.email} ${u.title}`.toLowerCase(); return w.length > 0 && w.every((x) => t.includes(x)) }
function Group({ name, all, children }: { name: string; all?: () => void; children: ReactNode }) { return <section>{name && <div className="cu-sub"><h2>{name}</h2>{all && <Button small kind="quiet" onClick={all}>Show all</Button>}</div>}<ul className="sh-list">{children}</ul></section> }
function Who({ id }: { id: string }) { const u = useStore((s) => s.users[id]); return <>{displayName(u)}</> }
function Face({ id }: { id: string }) { const u = useStore((s) => s.users[id]); return <Avatar user={u} size={32} /> }
/** The server escapes the text and adds only <mark>; the sanitiser makes sure of it. Markdown marks are noise in a one-line extract. */
function Snippet({ html }: { html: string }) { const safe = useMemo(() => sanitize(html.replace(/\*\*|~~|`+/g, '')), [html]); return safe ? <span className="cu-snip find-snip" dangerouslySetInnerHTML={{ __html: safe }} /> : null }

interface Sug { key: string; text: string; name: string; note?: string; user?: User }
function Box({ q, run }: { q: string; run: (q: string) => void }) {
  const [v, setV] = useState(q); const [caret, setCaret] = useState(q.length); const [i, setI] = useState(-1); const [open, setOpen] = useState(false); const el = useRef<HTMLInputElement>(null); const put = useRef<number | null>(null)
  const t = tokenAt(v, caret); const who = t?.op === 'from' || (t?.op === 'in' && t.value?.startsWith('@')) ? (t.value ?? '').replace(/^@/, '') : null; const dw = useDebounced(who, 130); const [people, setPeople] = useState<User[]>([])
  useEffect(() => { if (dw === null) return; const c = new AbortController(); api.get<{ items: User[] }>('/users', { q: dw, limit: 8 }, c.signal).then((r) => { addUsers(r.items); setPeople(r.items) }).catch(() => {}); return () => c.abort() }, [dw])
  useEffect(() => { if (put.current !== null) { el.current?.setSelectionRange(put.current, put.current); put.current = null } })
  const sug = useMemo<Sug[]>(() => {
    const s = get(); if (!t) return v.trim() ? [] : OPS.map((o) => ({ key: o.op, text: o.op + ':', name: o.op + ':', note: o.hint }))
    if (!t.op) { const w = t.text.toLowerCase(); return /^[a-z]+$/.test(w) ? OPS.filter((o) => o.op.startsWith(w)).map((o) => ({ key: o.op, text: o.op + ':', name: o.op + ':', note: o.hint })) : [] }
    const val = t.value ?? ''; if (who !== null) { const pre = t.op === 'from' ? 'from:' : 'in:@'; const l = [...new Map([...Object.values(s.users).filter((u) => !who || u.displayName.toLowerCase().includes(who.toLowerCase()) || u.username.includes(who.toLowerCase())), ...people].map((u) => [u.id, u])).values()]; const me: Sug[] = t.op === 'from' && 'me'.startsWith(who) ? [{ key: 'me', text: 'from:me', name: 'Me' }] : []; return [...me, ...(who ? rank(who, l, (u) => [u.displayName, u.username], undefined, 7) : l.filter((u) => u.id !== s.me?.id).slice(0, 7)).map((u) => ({ key: u.id, text: pre + u.username, name: displayName(u), note: '@' + u.username, user: u }))] }
    if (t.op === 'in') { const r = useNav.getState().recent, l = Object.values(s.channels).filter((c) => c.teamId); return (val ? rank(val, l, (c) => [c.name, c.slug], undefined, 8) : l.sort((a, b) => (r.indexOf(a.id) + 1 || 99) - (r.indexOf(b.id) + 1 || 99)).slice(0, 8)).map((c) => ({ key: c.id, text: 'in:' + c.slug, name: c.name, note: s.teams[c.teamId!]?.name })) }
    const fixed = VALUES[t.op as Op]; if (fixed) return fixed.filter(([k]) => k.startsWith(val.toLowerCase())).map(([k, d]) => ({ key: k, text: `${t.op}:${k}`, name: k, note: d }))
    return ([['Today', day(0)], ['Yesterday', day(1)], ['7 days ago', day(7)], ['30 days ago', day(30)]] as const).filter(([, d]) => d.startsWith(val)).map(([name, d]) => ({ key: d, text: `${t.op}:${d}`, name, note: d }))
  }, [v, caret, people]) // eslint-disable-line react-hooks/exhaustive-deps
  const list = sug.filter((x) => x.text !== t?.text); const shown = open && list.length > 0; const cur = i < list.length ? i : -1
  const choose = (x: Sug) => { const r = complete(v, caret, x.text); setV(r.q); setCaret(r.caret); put.current = r.caret; setI(-1); el.current?.focus() }
  const see = () => setCaret(el.current?.selectionStart ?? 0)
  return <form className="find-box" role="search" onSubmit={(e) => { e.preventDefault(); setOpen(false); run(v) }}><Search size={18} aria-hidden /><input ref={el} type="text" autoFocus={!q} value={v} placeholder="Search messages, files, pages and people" aria-label="Search" role="combobox" aria-expanded={shown} aria-controls="find-sug" aria-activedescendant={shown && cur >= 0 ? 'sug-' + list[cur].key : undefined} autoComplete="off" spellCheck={false}
    onChange={(e) => { setV(e.target.value); setCaret(e.target.selectionStart ?? 0); setI(-1); setOpen(true) }} onSelect={see} onFocus={() => setOpen(true)} onBlur={() => setOpen(false)}
    onKeyDown={(e) => { if (e.key === 'ArrowDown' && !shown) { e.preventDefault(); document.querySelector<HTMLElement>('[data-open-row]')?.focus() } else if (shown && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) { e.preventDefault(); setI((cur + (e.key === 'ArrowDown' ? 1 : -1) + list.length) % list.length) } else if (shown && (e.key === 'Tab' || e.key === 'Enter') && (cur >= 0 || (e.key === 'Tab' && !!t))) { e.preventDefault(); choose(list[Math.max(0, cur)]) } else if (e.key === 'Escape' && shown) { e.preventDefault(); setOpen(false) } }} />
    {v && <button type="button" className="icon-btn sm" aria-label="Clear search" onClick={() => { setV(''); setCaret(0); run(''); el.current?.focus() }}><X size={16} /></button>}
    {shown && <div id="find-sug" role="listbox" aria-label="Suggestions" className="menu find-sug">{list.map((x, k) => <div key={x.key} id={'sug-' + x.key} role="option" aria-selected={k === cur} className={cx('sh-pick', k === cur && 'on')} onMouseDown={(e) => { e.preventDefault(); choose(x) }}>{x.user && <Avatar user={x.user} size={22} />}<span className={x.text.endsWith(':') ? 'mono' : undefined}>{x.name}</span>{x.note && <span className="muted small truncate">{x.note}</span>}</div>)}</div>}</form>
}
