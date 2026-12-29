// The text box for writing and editing messages: grows with its text, completes names, and knows Markdown keys.
import * as P from '@radix-ui/react-popover'
import { AtSign, Hash, Lock, SquareSlash, Users } from 'lucide-react'
import { useEffect, useId, useImperativeHandle, useRef, useState, type ClipboardEvent, type KeyboardEvent, type ReactNode, type Ref } from 'react'
import { api } from '@/api/client'
import type { ID, SlashCommand, User } from '@/api/types'
import { Emoji, searchEmoji, usedEmoji } from '@/lib/emoji'
import { addUsers, displayName, get, inTeam, myTeamIn, useMe } from '@/state/store'
import { on } from '@/state/socket'
import { Avatar, Button, cx } from '@/ui'
import { asTable, format, inFence, newline, pastedTable, replace, type Mark } from './insert'

export interface EditorHandle { focus(): void; insert(text: string): void; format(m: Mark): void; el: HTMLTextAreaElement | null }
interface Hit { key: string; insert: string; icon: ReactNode; label: string; detail?: string; note?: string }
interface Ask { kind: '@' | '~' | ':' | '/'; q: string; start: number; end: number }

const commands = new Map<ID, Promise<SlashCommand[]>>(); on('hello', () => commands.clear())
export const teamCommands = (team: ID) => { let p = commands.get(team); if (!p) { p = api.get<{ items: SlashCommand[] }>(`/teams/${team}/commands`).then((r) => r.items); p.catch(() => commands.delete(team)); commands.set(team, p) } return p }

function question(v: string, at: number, slash: boolean): Ask | null {
  const head = v.slice(Math.max(0, at - 80), at); const m = /(^|[\s([{>"'*_])([@~])([\w.-]*)$/.exec(head) ?? /(^|[\s([{>])(:)([a-z0-9_+-]{2,})$/i.exec(head)
  if (m && !inFence(v, at)) { const n = m[3].length; const start = at - n - 1; if ((v.slice(v.lastIndexOf('\n', at - 1) + 1, start).match(/`/g)?.length ?? 0) % 2) return null; return { kind: m[2] as Ask['kind'], q: m[3].toLowerCase(), start, end: at } }
  const c = slash && /^\/([\w-]*)$/.exec(v.slice(0, at)); return c ? { kind: '/', q: c[1].toLowerCase(), start: 0, end: at } : null
}
const starts = (q: string, ...s: string[]) => s.some((x) => x.toLowerCase().split(/[\s._-]+/).some((w) => w.startsWith(q)) || x.toLowerCase().startsWith(q))
function people(q: string, channelId: ID): User[] { const s = get(); const recent = new Map<ID, number>(); for (const i of s.timelines[channelId]?.ids.slice(-80) ?? []) { const m = s.messages[i]; if (m) recent.set(m.userId, m.seq) } return Object.values(s.users).filter((u) => !u.deactivatedAt && starts(q, u.username, u.displayName)).sort((a, b) => (recent.get(b.id) ?? 0) - (recent.get(a.id) ?? 0) || displayName(a).localeCompare(displayName(b))) }
const userHit = (u: User, outside: boolean): Hit => ({ key: u.id, insert: `@${u.username} `, icon: <Avatar user={u} size={22} presence={u.presence} />, label: displayName(u), detail: '@' + u.username, note: outside ? 'Not in this channel' : u.kind === 'bot' ? 'Bot' : undefined })

async function answer(a: Ask, channelId: ID, signal: AbortSignal, show: (h: Hit[]) => void) {
  const s = get(), c = s.channels[channelId], direct = c?.kind === 'dm' || c?.kind === 'group'
  if (a.kind === ':') return show(searchEmoji(a.q).map((e) => ({ key: e.name, insert: `:${e.name}: `, icon: <Emoji name={e.name} size={18} />, label: `:${e.name}:` })))
  if (a.kind === '~') return show(Object.values(s.channels).filter((x) => inTeam(x, myTeamIn(c)) && starts(a.q, x.slug, x.name)).sort((x, y) => x.name.localeCompare(y.name)).slice(0, 8).map((x) => ({ key: x.id, insert: `~${x.slug} `, icon: x.kind === 'private' ? <Lock size={16} /> : <Hash size={16} />, label: x.name, detail: x.purpose })))
  if (a.kind === '/') { if (!c?.teamId) return show([]); const l = await teamCommands(myTeamIn(c)!).catch(() => []); return show(l.filter((x) => x.trigger.startsWith(a.q)).slice(0, 30).map((x) => ({ key: x.trigger, insert: `/${x.trigger} `, icon: <SquareSlash size={16} />, label: `/${x.trigger}${x.hint ? ' ' + x.hint : ''}`, detail: x.description }))) }
  const groups: Hit[] = Object.values(s.groups).filter((g) => g.mentionable && starts(a.q, g.name, g.displayName)).slice(0, 4).map((g) => ({ key: g.id, insert: `@${g.name} `, icon: <Users size={16} />, label: g.displayName || g.name, detail: `@${g.name}, ${g.memberCount} people` }))
  const wide: Hit[] = direct ? [] : ([['channel', 'Everyone in this channel'], ['here', 'Everyone here who is online now']] as const).filter(([n]) => n.startsWith(a.q)).map(([n, d]) => ({ key: n, insert: `@${n} `, icon: <AtSign size={16} />, label: '@' + n, detail: d }))
  const merge = (inside: User[], known: boolean, others: User[] = []) => { const ids = new Set(inside.map((u) => u.id)); show([...inside.slice(0, 7).map((u) => userHit(u, false)), ...groups, ...wide, ...others.filter((u) => !ids.has(u.id)).slice(0, 4).map((u) => userHit(u, known))]) }
  const local = people(a.q, channelId); const mine = direct ? local.filter((u) => c.memberIds.includes(u.id)) : local; merge(mine, false); if (direct) return
  await new Promise((r) => setTimeout(r, 110)); if (signal.aborted) return
  const [inside, all] = await Promise.all([api.get<{ items: User[] }>('/users', { q: a.q, channelId, limit: 8 }, signal), a.q ? api.get<{ items: User[] }>('/users', { q: a.q, teamId: myTeamIn(c) ?? undefined, limit: 8 }, signal) : { items: [] }])
  addUsers([...inside.items, ...all.items]); const rank = new Map(local.map((u, i) => [u.id, i])); inside.items.sort((x, y) => (rank.get(x.id) ?? 99) - (rank.get(y.id) ?? 99)); merge(inside.items, true, all.items)
}

const LOG_LINES = 25, LOG_CHARS = 3500
export function Editor({ ref, value, onChange, onSubmit, onEscape, onUp, onFiles, channelId, label, placeholder, slash, autoFocus, enterSends, draftKey }: { ref?: Ref<EditorHandle>; value: string; onChange: (v: string) => void; onSubmit: () => void; onEscape?: () => void; onUp?: () => void; onFiles?: (f: File[]) => void; channelId: ID; label: string; placeholder?: string; slash?: boolean; autoFocus?: boolean; enterSends?: boolean; draftKey?: string }) {
  const el = useRef<HTMLTextAreaElement>(null), id = useId(), prefs = useMe().prefs
  const [ask, setAsk] = useState<Ask | null>(null), [hits, setHits] = useState<Hit[]>([]), [at, setAt] = useState(0); const dismissed = useRef(-1)
  const [pasted, setPasted] = useState<{ start: number; text: string; table: string[][] | null } | null>(null)
  useImperativeHandle(ref, () => ({ get el() { return el.current }, focus() { el.current?.focus() }, insert(t) { const e = el.current; if (e) replace(e, e.selectionStart, e.selectionEnd, t) }, format(m) { if (el.current) format(el.current, m) } }), [])
  useEffect(() => { if (autoFocus) { const e = el.current!; e.focus({ preventScroll: true }); e.setSelectionRange(e.value.length, e.value.length) } }, []) // eslint-disable-line react-hooks/exhaustive-deps
  const look = () => { const e = el.current; if (!e) return; const n = e.selectionStart === e.selectionEnd ? question(e.value, e.selectionStart, !!slash) : null; const q = n && n.start !== dismissed.current ? n : null; if (!n) dismissed.current = -1; setAsk((o) => (o && q && o.kind === q.kind && o.q === q.q && o.start === q.start ? o : q)) }
  useEffect(() => { setAt(0); if (!ask) { setHits([]); return } const c = new AbortController(); answer(ask, channelId, c.signal, (h) => { if (!c.signal.aborted) setHits(h) }).catch(() => {}); return () => c.abort() }, [ask, channelId])
  useEffect(() => { if (!value) setAsk(null) }, [value]) // sent or cleared from outside
  const open = !!ask && hits.length > 0
  const choose = (h: Hit) => { const e = el.current!, k = ask!; if (k.kind === ':') usedEmoji(h.key); replace(e, k.start, k.end, h.insert.trimEnd() + (/^\s/.test(e.value.slice(k.end)) ? '' : ' ')); setAsk(null) }
  useEffect(() => { document.getElementById(`${id}-${at}`)?.scrollIntoView({ block: 'nearest' }) }, [at, id])

  const send = enterSends ?? (prefs.enterSends !== false)
  const keys = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.nativeEvent.isComposing) return; const t = e.currentTarget, mod = e.ctrlKey || e.metaKey
    if (open) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); setAt((at + (e.key === 'ArrowDown' ? 1 : -1) + hits.length) % hits.length); return }
      if ((e.key === 'Enter' && !mod && !e.shiftKey) || e.key === 'Tab') { if (e.key === 'Tab' || hits[at].insert.trim().toLowerCase() !== t.value.slice(ask!.start, ask!.end).toLowerCase()) { /* already typed in full: Enter sends */ e.preventDefault(); choose(hits[at]); return } }
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); dismissed.current = ask!.start; setAsk(null); return }
    }
    if (e.key === 'Enter') {
      if (mod) { e.preventDefault(); onSubmit(); return }
      if (e.shiftKey || !send || matchMedia('(pointer: coarse) and (hover: none)').matches || inFence(t.value, t.selectionStart)) { e.preventDefault(); newline(t); return }
      e.preventDefault(); onSubmit(); return
    }
    if (e.key === 'Escape' && onEscape) { e.preventDefault(); e.stopPropagation(); onEscape(); return }
    if (e.key === 'ArrowUp' && !t.value && onUp && !mod && !e.altKey) { e.preventDefault(); onUp(); return }
    if (e.key === 'Tab' && !mod && !e.altKey && inFence(t.value, t.selectionStart)) { if (!e.shiftKey) { e.preventDefault(); replace(t, t.selectionStart, t.selectionEnd, '  ') } return }
    const k = e.key.toLowerCase(); const m: Mark | undefined = mod && !e.altKey ? (!e.shiftKey ? ({ b: 'bold', i: 'italic', e: 'code' } as const)[k as 'b'] : ({ x: 'strike', c: 'block', l: 'link', '7': 'numbers', '8': 'list', '9': 'quote', '&': 'numbers', '*': 'list', '(': 'quote' } as const)[k as 'x']) : undefined
    if (m) { e.preventDefault(); format(t, m) }
  }
  const paste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    const d = e.clipboardData, text = d.getData('text/plain').replace(/\r\n?/g, '\n'), html = d.getData('text/html'), t = e.currentTarget; const files = [...d.files]
    if (files.length && onFiles && !(text && html)) { e.preventDefault(); onFiles(files); return } // spreadsheets also offer a picture of the cells; the text is what is wanted
    if (!text) return; const a = t.selectionStart, b = t.selectionEnd
    if (/^https?:\/\/\S+$/.test(text.trim()) && a !== b && !/^https?:\/\//.test(t.value.slice(a, b))) { e.preventDefault(); const sel = t.value.slice(a, b); replace(t, a, b, `[${sel}](${text.trim()})`); return }
    if (inFence(t.value, a)) return
    // The address of an issue becomes its key, still a link; the message shows the issue below.
    const issue = /^https?:\/\/\S+\/browse\/([A-Z][A-Z0-9_]{1,9}-\d+)$/.exec(text.trim()); if (issue && a === b && get().settings?.jiraEnabled && t.value.slice(a - 2, a) !== '](') { e.preventDefault(); return replace(t, a, b, `[${issue[1]}](${text.trim()})`) }
    const table = pastedTable(html, text), log = text.length > LOG_CHARS || text.split('\n').length > LOG_LINES
    if (table || log) { e.preventDefault(); replace(t, a, b, text); setPasted({ start: a, text, table: table && table.length <= 200 ? table : null }) }
  }
  const still = pasted && value.slice(pasted.start, pasted.start + pasted.text.length) === pasted.text ? pasted : null
  const swap = (text: string) => { const p = still!; replace(el.current!, p.start, p.start + p.text.length, text); setPasted(null) }
  const fence = (t: string) => { const f = '`'.repeat(Math.max(3, ...[...t.matchAll(/`{3,}/g)].map((m) => m[0].length + 1))); return `${still!.start && value[still!.start - 1] !== '\n' ? '\n' : ''}${f}\n${t.replace(/\n$/, '')}\n${f}\n` }
  return <P.Root open={open}><P.Anchor asChild><div className="ed">
    {still && <div className="ed-paste" role="status"><span className="grow">{still.table ? `You pasted a table with ${still.table.length} rows.` : `You pasted ${still.text.split('\n').length.toLocaleString()} lines.`}</span>
      {still.table && <Button small onClick={() => swap(asTable(still.table!) + '\n')}>Format as a table</Button>}<Button small onClick={() => swap(fence(still.text))}>Code block</Button>{onFiles && <Button small onClick={() => { onFiles([new File([still.text], still.table ? 'pasted-table.tsv' : 'pasted.log', { type: 'text/plain' })]); swap('') }}>Attach as a file</Button>}<Button small kind="quiet" onClick={() => setPasted(null)}>Keep as text</Button></div>}
    <div className="ed-grow" data-value={value}><textarea ref={el} rows={1} value={value} aria-label={label} placeholder={placeholder} spellCheck data-draft={draftKey} aria-haspopup="listbox" aria-controls={open ? id : undefined} aria-activedescendant={open ? `${id}-${at}` : undefined} aria-autocomplete="list" aria-multiline="true"
      onChange={(e) => { onChange(e.target.value); look() }} onSelect={look} onBlur={() => setTimeout(() => document.activeElement !== el.current && setAsk(null), 120)} onKeyDown={keys} onPaste={paste} /></div>
  </div></P.Anchor>
    <P.Portal><P.Content className="menu ed-hits" side="top" align="start" sideOffset={6} collisionPadding={8} onOpenAutoFocus={(e) => e.preventDefault()} onCloseAutoFocus={(e) => e.preventDefault()} onInteractOutside={(e) => e.preventDefault()} role="listbox" id={id} aria-label="Suggestions">
      {hits.map((h, i) => <div key={h.key} id={`${id}-${i}`} role="option" aria-selected={i === at} className="menu-item" onMouseMove={() => at !== i && setAt(i)} onMouseDown={(e) => { e.preventDefault(); choose(h) }}><span className="ed-icon">{h.icon}</span><span className={cx('ed-label', !h.detail && 'grow')}>{h.label}</span>{h.detail && <span className="muted truncate grow small">{h.detail}</span>}{h.note && <span className="muted small ed-note">{h.note}</span>}</div>)}
    </P.Content></P.Portal></P.Root>
}
