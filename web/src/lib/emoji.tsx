// Emoji by shortcode: built-in names (Slack, Mattermost and GitHub sets) plus the site's own pictures.
import { API } from '@/lib/host'
import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import github from 'emojibase-data/en/shortcodes/github.json'
import iamcal from 'emojibase-data/en/shortcodes/iamcal.json'
import { get, useStore } from '@/state/store'
import './emoji.css'

export interface EmojiHit { name: string; char?: string; label: string }
const char = (hex: string) => { const p = hex.split('-').map((x) => parseInt(x, 16)); return String.fromCodePoint(...p) + (p.length === 1 ? '\uFE0F' : '') }
const byName = new Map<string, string>(), first = new Map<string, string>() // name → hex, hex → the name we write
for (const set of [github, iamcal] as Record<string, string | string[]>[]) for (const [hex, v] of Object.entries(set)) for (const n of Array.isArray(v) ? v : [v]) byName.set(n, hex)
for (const [hex, v] of Object.entries(iamcal as Record<string, string | string[]>)) first.set(hex, Array.isArray(v) ? v[0] : v)
for (const [hex, n] of [['1F44D', 'thumbsup'], ['1F44E', 'thumbsdown']]) first.set(hex, n)
const names = [...byName.keys()]
const TONES = ['1F3FB', '1F3FC', '1F3FD', '1F3FE', '1F3FF'], TONE_NAMES = ['light', 'medium_light', 'medium', 'medium_dark', 'dark']

/** The character for a built-in shortcode, or undefined. Understands Mattermost's _dark_skin_tone endings. */
export function emojiChar(name: string): string | undefined {
  const hex = byName.get(name); if (hex) return char(hex)
  const m = /^(.+?)_(medium_light|medium_dark|light|medium|dark)_skin_tone$/.exec(name); const base = m && byName.get(m[1])
  if (!base) return
  const p = base.split('-').filter((x) => x !== 'FE0F'); p.splice(1, 0, TONES[TONE_NAMES.indexOf(m[2])]); return String.fromCodePoint(...p.map((x) => parseInt(x, 16)))
}
export const emojiKnown = (name: string) => name in get().emoji || !!emojiChar(name)

/** Plain function for lists and strings: the character, or :name: when it is a picture or unknown. */
export const renderEmoji = (name: string) => emojiChar(name) ?? `:${name}:`
export function Emoji({ name, size = 18 }: { name: string; size?: number }) {
  const custom = useStore((s) => s.emoji[name]); const c = custom ? undefined : emojiChar(name)
  if (c) return <span className="emoji" role="img" aria-label={name} style={{ fontSize: size, width: size * 1.25 }}>{c}</span>
  return custom ? <img className="emoji-img" src={`${API}/emoji/${encodeURIComponent(name)}?v=${custom}`} alt={`:${name}:`} style={{ width: size * 1.2, height: size * 1.2 }} /> : <span className="emoji-text">:{name}:</span>
}

const RECENT = 'idaten.emoji.recent', TONE = 'idaten.emoji.tone'
const read = (k: string) => { try { return localStorage.getItem(k) ?? '' } catch { return '' } }
const write = (k: string, v: string) => { try { localStorage.setItem(k, v) } catch { /* private window */ } }
export const recentEmoji = (n = 3) => [...new Set([...read(RECENT).split(' ').filter((x) => x && emojiKnown(x)), 'thumbsup', 'eyes', 'white_check_mark'])].slice(0, n)
export const usedEmoji = (name: string) => write(RECENT, [name, ...read(RECENT).split(' ').filter((x) => x && x !== name)].slice(0, 24).join(' '))

/** Shortcode search for the composer's autocomplete: starts-with first, then contains. */
export function searchEmoji(q: string, limit = 8): EmojiHit[] {
  q = q.toLowerCase(); const a: string[] = [], b: string[] = []; const custom = Object.keys(get().emoji); const recent = recentEmoji(24)
  for (const n of [...custom, ...names]) if (n.startsWith(q)) a.push(n); else if (q.length > 1 && n.includes(q)) b.push(n)
  const rank = (n: string) => { const i = recent.indexOf(n); return i < 0 ? 100 + n.length : i }
  const seen = new Set<string>(), out: EmojiHit[] = []
  for (const n of [...a.sort((x, y) => rank(x) - rank(y)), ...b.sort((x, y) => rank(x) - rank(y))]) { const key = n in get().emoji ? n : byName.get(n)!; if (seen.has(key)) continue; seen.add(key); out.push({ name: n, char: n in get().emoji ? undefined : emojiChar(n), label: n }); if (out.length >= limit) break }
  return out
}

interface Entry { name: string; char: string; label: string; words: string; group: number; tones: boolean }
let book: Entry[] | null = null
async function loadBook() {
  if (book) return book
  const { default: l } = await import('emojibase-data/en/compact.json') as unknown as { default: { hexcode: string; label: string; unicode: string; group?: number; order?: number; tags?: string[]; skins?: unknown[] }[] }
  return (book = l.filter((e) => e.group !== undefined && e.group !== 2 && first.has(e.hexcode)).sort((a, b) => a.order! - b.order!).map((e) => ({ name: first.get(e.hexcode)!, char: e.unicode, label: e.label, group: e.group!, tones: !!e.skins, words: [e.label, ...(e.tags ?? []), ...[(iamcal as Record<string, string | string[]>)[e.hexcode]].flat(), ...[(github as Record<string, string | string[]>)[e.hexcode] ?? []].flat()].join(' ').toLowerCase() })))
}
const GROUPS: [number, string][] = [[0, 'Smileys'], [1, 'People'], [3, 'Nature'], [4, 'Food'], [5, 'Travel'], [6, 'Activities'], [7, 'Objects'], [8, 'Symbols'], [9, 'Flags']]

/** Search box and grid. Arrow keys move, Enter picks. Put it inside a Popover. */
export function EmojiPicker({ onPick }: { onPick: (name: string) => void }) {
  const [q, setQ] = useState(''), [all, setAll] = useState<Entry[]>(book ?? []), [at, setAt] = useState(0), [tone, setTone] = useState(() => read(TONE))
  const custom = useStore((s) => s.emoji), grid = useRef<HTMLDivElement>(null)
  useEffect(() => { let live = true; void loadBook().then((b) => live && setAll(b)); return () => { live = false } }, [])
  const sections = useMemo(() => {
    const words = q.toLowerCase().replaceAll(':', '').split(/\s+/).filter(Boolean)
    const mine: Entry[] = Object.keys(custom).sort().map((n) => ({ name: n, char: '', label: n, words: n, group: -1, tones: false }))
    if (words.length) { const hit = [...mine, ...all].filter((e) => words.every((w) => e.words.includes(w))); const w = words[0]; return [{ title: hit.length ? 'Results' : 'No emoji has that name', list: hit.sort((a, b) => Number(b.name.startsWith(w)) - Number(a.name.startsWith(w))).slice(0, 90) }] }
    const find = new Map([...mine, ...all].map((e) => [e.name, e]))
    return [{ title: 'Recent', list: recentEmoji(16).flatMap((n) => find.get(n) ?? []) }, { title: 'This site', list: mine }, ...GROUPS.map(([g, title]) => ({ title, list: all.filter((e) => e.group === g) }))].filter((s) => s.list.length)
  }, [q, all, custom])
  const flat = useMemo(() => sections.flatMap((s) => s.list), [sections])
  useEffect(() => setAt(0), [q])
  const pick = (e: Entry) => { const n = e.name + (e.tones && tone ? `_${tone}_skin_tone` : ''); usedEmoji(n); onPick(n) }
  const key = (e: KeyboardEvent) => {
    const d = { ArrowRight: 1, ArrowLeft: -1, ArrowDown: 8, ArrowUp: -8 }[e.key]
    if (d && !(Math.abs(d) === 1 && q && (e.target as HTMLInputElement).selectionStart !== q.length)) { e.preventDefault(); const n = Math.max(0, Math.min(flat.length - 1, at + d)); setAt(n); grid.current?.querySelector(`[data-i="${n}"]`)?.scrollIntoView({ block: 'nearest' }) }
    else if (e.key === 'Enter' && flat[at]) { e.preventDefault(); e.stopPropagation(); pick(flat[at]) }
  }
  let i = -1; const cur = flat[at]
  return <div className="emoji-picker" onKeyDown={key}>
    <input className="input" autoFocus placeholder="Search emoji" aria-label="Search emoji" role="combobox" aria-expanded aria-controls="emoji-grid" aria-activedescendant={cur ? 'emoji-' + at : undefined} value={q} onChange={(e) => setQ(e.target.value)} />
    <div className="emoji-grid scroll" ref={grid} id="emoji-grid" role="listbox" aria-label="Emoji">{sections.map((s) => <div key={s.title} role="group" aria-label={s.title}><div className="menu-label">{s.title}</div><div className="emoji-cells">{s.list.map((e) => { const n = ++i
      return <button key={e.name} type="button" id={'emoji-' + n} data-i={n} tabIndex={-1} role="option" aria-selected={n === at} aria-label={e.label} onMouseMove={() => at !== n && setAt(n)} onClick={() => pick(e)}>{e.char ? <span aria-hidden>{(e.tones && tone && emojiChar(`${e.name}_${tone}_skin_tone`)) || e.char}</span> : <Emoji name={e.name} size={20} />}</button> })}</div></div>)}</div>
    <div className="emoji-foot"><span className="truncate grow">{cur ? `:${cur.name}:` : ''}</span><label className="sr" htmlFor="emoji-tone">Skin tone</label>
      <select id="emoji-tone" value={tone} onChange={(e) => { setTone(e.target.value); write(TONE, e.target.value) }}><option value="">✋ Default</option>{TONE_NAMES.map((t) => <option key={t} value={t}>{emojiChar(`raised_hand_${t}_skin_tone`)} {t[0].toUpperCase() + t.slice(1).replace('_', ' ')}</option>)}</select></div>
  </div>
}
