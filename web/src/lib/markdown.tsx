// The only path from user-written text to HTML. markdown-it runs with raw HTML off, and DOMPurify checks its output again.
import { API, host } from '@/lib/host'
import DOMPurify, { type Config } from 'dompurify'
import MarkdownIt from 'markdown-it'
import { memo, useEffect, useMemo, type KeyboardEvent, type MouseEvent } from 'react'
import { navigate } from 'wouter/use-browser-location'
import { api } from '@/api/client'
import type { ID, User } from '@/api/types'
import { openPanel } from '@/state/panel'
import { addUsers, displayName, get, useStore, type State } from '@/state/store'
import { toast } from '@/ui'
import { emojiChar } from './emoji'
import { highlight, languageLabel, useHighlight } from './highlight'
import './markdown.css'

// ───── names in text
const AT = /@([A-Za-z0-9][A-Za-z0-9._-]*)/y, TILDE = /~([a-z0-9][a-z0-9-]*)/y, COLON = /:([a-z0-9_+-]{1,64}):/y
const WIDE = new Set(['channel', 'here', 'all'])
const before = (s: string, i: number) => i === 0 || !/[\p{L}\p{N}_@./~-]/u.test(s[i - 1]) // a@b.mil and a/~b are not names
let index: { users: State['users']; map: Map<string, User> } | null = null
export function userByName(name: string, s = get()): User | undefined { if (index?.users !== s.users) index = { users: s.users, map: new Map(Object.values(s.users).map((u) => [u.username.toLowerCase(), u])) }; return index.map.get(name.toLowerCase()) }
let groupIndex: { groups: State['groups']; map: Map<string, string> } | null = null
const groupByName = (name: string, s: State) => { if (groupIndex?.groups !== s.groups) groupIndex = { groups: s.groups, map: new Map(Object.values(s.groups).filter((g) => g.mentionable).map((g) => [g.name.toLowerCase(), g.displayName || g.name])) }; return groupIndex.map.get(name.toLowerCase()) }
export function channelBySlug(slug: string, s = get()) { const team = (s.viewing && s.channels[s.viewing]?.teamId) || s.me?.prefs?.lastTeamId; const l = Object.values(s.channels).filter((c) => c.slug === slug && c.teamId); return l.find((c) => c.teamId === team) ?? l[0] }

interface Name { label: string; me: boolean; kind: 'user' | 'group' | 'wide' }
function resolve(name: string, s: State): Name | null {
  if (WIDE.has(name.toLowerCase())) return { label: name.toLowerCase(), me: true, kind: 'wide' }
  const u = userByName(name, s); if (u) return { label: displayName(u), me: u.id === s.me?.id, kind: 'user' }
  const g = groupByName(name, s); return g ? { label: g, me: false, kind: 'group' } : null
}
/** The name as written, without the punctuation that ends a sentence, when it means something here. */
function match(raw: string, s: State): [string, Name] | null { for (const n of new Set([raw, raw.replace(/[._-]+$/, '')])) { const r = n && resolve(n, s); if (r) return [n, r] } return null }

/** Every @name in Markdown outside code, lower case. */
export function mentionsIn(text: string): string[] { if (!text.includes('@')) return []; const out = new Set<string>(); walk(md.parse(text, {}), (t) => { if (t.type === 'text') scan(t.content, out) }); return [...out] }
function scan(s: string, out: Set<string>) { for (let i = s.indexOf('@'); i >= 0; i = s.indexOf('@', i + 1)) { AT.lastIndex = i; const m = AT.exec(s); if (m && before(s, i)) out.add(m[1].replace(/[._-]+$/, '').toLowerCase()) } }

// ───── parser
const md = new MarkdownIt({ html: false, linkify: true, breaks: true, typographer: false })
md.linkify.set({ fuzzyLink: false, fuzzyEmail: true, fuzzyIP: false }) // deploy.sh and main.rs are files, not web sites
type Tokens = ReturnType<typeof md.parse>; type Token = Tokens[number]
const esc = md.utils.escapeHtml
interface Env { s?: State }

// Names and emoji are found in finished text tokens, so they never appear inside code, links' addresses or escaped text.
md.core.ruler.push('names', (st) => {
  const s = (st.env as Env).s; if (!s) return
  for (const b of st.tokens) if (b.type === 'inline' && b.children) {
    const out: Tokens = []; let link = 0
    for (const t of b.children) {
      if (t.type === 'link_open') link++; else if (t.type === 'link_close') link--
      if (t.type !== 'text' || !/[@~:]/.test(t.content)) { out.push(t); continue }
      const c = t.content; let from = 0
      const put = (upTo: number, html: string, len: number) => { if (upTo > from) { const x = new st.Token('text', '', 0); x.content = c.slice(from, upTo); out.push(x) } const h = new st.Token('name', '', 0); h.content = html;  out.push(h); from = upTo + len }
      for (let i = 0; i < c.length; i++) {
        const ch = c[i]
        if (ch === ':') { COLON.lastIndex = i; const m = COLON.exec(c); if (!m) continue; const u = emojiChar(m[1]), pic = s.emoji[m[1]]; if (pic || u) { put(i, pic ? `<img class="emoji-img md-emoji" src={API + "/emoji/${encodeURIComponent(m[1])}?v=${pic}"} alt=":${m[1]}:" title=":${m[1]}:">` : `<span class="emoji" role="img" aria-label="${m[1]}" title=":${m[1]}:" data-emoji="${m[1]}">${u}</span>`, m[0].length); i = from - 1 } }
        else if (link) continue
        else if (ch === '@' && before(c, i)) { AT.lastIndex = i; const m = AT.exec(c); const r = m && match(m[1], s); if (r) { put(i, `<span class="md-at${r[1].me ? ' me' : ''}" data-at="${esc(r[0])}"${r[1].kind === 'user' ? ' role="button" tabindex="0"' : ''} title="@${esc(r[0])}">@${esc(r[1].label)}</span>`, r[0].length + 1); i = from - 1 } }
        else if (ch === '~' && before(c, i)) { TILDE.lastIndex = i; const m = TILDE.exec(c); const k = m && channelBySlug(m[1], s); if (k) { put(i, `<a class="md-ch" href="/c/${k.id}" data-ch="${esc(k.slug)}">~${esc(k.name)}</a>`, m[0].length); i = from - 1 } }
      }
      if (!from) out.push(t); else if (from < c.length) { const x = new st.Token('text', '', 0); x.content = c.slice(from); out.push(x) }
    }
    b.children = out
  }
})
// "- [x] done"
md.core.ruler.push('tasks', (st) => { st.tokens.forEach((b, i) => { const t = b.type === 'inline' && st.tokens[i - 2]?.type === 'list_item_open' && b.children?.[0]; const m = t && t.type === 'text' && /^\[([ xX])\] /.exec(t.content); if (t && m) { t.content = t.content.slice(4); const x = new st.Token('name', '', 0); const on = m[1] !== ' '; x.content = `<span class="md-check${on ? ' on' : ''}" role="img" aria-label="${on ? 'Done' : 'Not done'}"></span>`; b.children!.unshift(x); st.tokens[i - 2].attrJoin('class', 'md-task') } }) })
md.renderer.rules.name = (t, i) => t[i].content
const code = (text: string, lang: string) => `<div class="md-code"><div class="md-code-head"><span>${esc(lang ? languageLabel(lang) : 'Text')}</span><button type="button" data-act="wrap" aria-pressed="false">Wrap</button><button type="button" data-act="copy">Copy</button></div><pre tabindex="0"${lang ? ` data-lang="${esc(lang)}"` : ''}><code>${(lang && highlight(text, lang)) || esc(text)}</code></pre></div>`
md.renderer.rules.fence = (t, i) => code(t[i].content, md.utils.unescapeAll(t[i].info).trim().split(/\s+/)[0])
md.renderer.rules.code_block = (t, i) => code(t[i].content, '')
md.renderer.rules.table_open = () => '<div class="md-table" tabindex="0" role="region" aria-label="Table"><table>'; md.renderer.rules.table_close = () => '</table></div>'
// The site's content policy blocks pictures from elsewhere (they would tell another server who read the message), so those become links.
md.renderer.rules.image = (t, i) => { const src = String(t[i].attrGet('src') ?? ''), alt = t[i].content; return local(src) ? `<img class="md-img" loading="lazy" src="${esc(src)}" alt="${esc(alt)}">` : `<a href="${esc(src)}">${esc(alt || src)}</a>` }

const here = () => (typeof location === 'undefined' ? 'http://localhost' : location.origin)
const parsed = (href: string) => { try { return new URL(href, here()) } catch { return null } }
const local = (href: string) => parsed(href)?.origin === here()
/** The path inside the app for a link to this site, or null. */
export function appPath(href: string) { const u = parsed(href); if (!u || u.origin !== here()) return null; const at = host && u.pathname.startsWith(host.base + '/') ? u.pathname.slice(host.base.length) : u.pathname; return /^\/(api|hooks|auth)(\/|$)/.test(at) || (host && at === u.pathname && href.startsWith('http')) ? null : at + u.search + u.hash }

// ───── sanitiser
const TAGS = ['a', 'b', 'blockquote', 'br', 'code', 'del', 'div', 'em', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'hr', 'i', 'img', 'li', 'mark', 'ol', 'p', 'pre', 's', 'span', 'strong', 'sub', 'sup', 'table', 'tbody', 'td', 'th', 'thead', 'tr', 'u', 'ul']
const plain: Config = { ALLOWED_TAGS: TAGS, ALLOWED_ATTR: ['href', 'src', 'alt', 'title', 'start', 'colspan', 'rowspan'], ALLOW_DATA_ATTR: false, ALLOW_ARIA_ATTR: false }
const own: Config = { ALLOWED_TAGS: [...TAGS, 'button'], ALLOWED_ATTR: [...(plain.ALLOWED_ATTR as string[]), 'class', 'role', 'tabindex', 'type', 'loading', 'style', 'data-at', 'data-ch', 'data-emoji', 'data-act', 'data-lang'], ALLOW_DATA_ATTR: false, ALLOW_ARIA_ATTR: true }
const purify = typeof window === 'undefined' ? null : DOMPurify(window)
purify?.addHook('uponSanitizeAttribute', (_, d) => { if (d.attrName === 'style' && !/^text-align:(left|right|center)$/.test(d.attrValue)) d.keepAttr = false })
purify?.addHook('afterSanitizeAttributes', (n) => {
  if (n.tagName === 'A' && n.hasAttribute('href') && !local(n.getAttribute('href')!)) { n.setAttribute('target', '_blank'); n.setAttribute('rel', 'noopener noreferrer nofollow') }
  if (n.tagName === 'IMG' && !local(n.getAttribute('src') ?? '')) n.remove()
})
/** For HTML from the server, such as search snippets: formatting, links and same-site pictures only. */
export const sanitize = (html: string) => (purify ? String(purify.sanitize(html, plain)) : '')

// ───── output
const cache = new Map<string, string>()
export function renderMarkdown(text: string, s: State = get(), sig = signature(text, s)): string {
  const k = sig + '\0' + text; let h = cache.get(k)
  if (h === undefined) { h = purify ? String(purify.sanitize(md.render(text, { s } satisfies Env), own)) : ''; if (cache.size > 3000) for (const x of [...cache.keys()].slice(0, 1000)) cache.delete(x) } else cache.delete(k)
  cache.set(k, h); return h
}
const found = new Map<string, { at: string[]; ch: string[]; em: string[] }>()
function namesIn(text: string) {
  let f = found.get(text); if (f) return f
  const at = new Set<string>(); scan(text, at)
  f = { at: [...at], ch: [...new Set([...text.matchAll(/~([a-z0-9][a-z0-9-]*)/g)].map((m) => m[1]))], em: [...new Set([...text.matchAll(/:([a-z0-9_+-]{1,64}):/g)].map((m) => m[1]))].filter((n) => !emojiChar(n)) }
  if (found.size > 5000) found.clear(); found.set(text, f); return f
}
/** Everything outside the text that changes how it looks. */
function signature(text: string, s: State): string {
  if (!/[@~:`]/.test(text)) return ''
  const f = namesIn(text); let r = text.includes('```') || text.includes('~~~') ? 'h' + shown : ''
  for (const n of f.at) { const x = resolve(n, s); if (x) r += `@${n}=${x.label}${x.me ? '!' : ''}|` }
  for (const n of f.ch) { const c = channelBySlug(n, s); if (c) r += `~${n}=${c.id}${c.name}|` }
  for (const n of f.em) if (s.emoji[n]) r += `:${n}=${s.emoji[n]}|`
  return r
}
let shown = 0; useHighlight.subscribe(() => { shown++ })

// People mentioned in text we have never seen are looked up once by name.
const asked = new Set<string>()
function lookUp(text: string) { const s = get(); if (s.phase !== 'ready') return; for (const n of namesIn(text).at) if (!asked.has(n) && !resolve(n, s)) { asked.add(n); api.get<{ items: User[] }>('/users', { q: n, limit: 5 }).then((r) => addUsers(r.items.filter((u) => u.username.toLowerCase() === n))).catch(() => asked.delete(n)) } }

/** User-written Markdown. compact is for one- or two-line previews. */
export const Markdown = memo(function Markdown({ text, className, compact }: { text: string; className?: string; compact?: boolean }) {
  const hl = useHighlight((h) => (text.includes('```') || text.includes('~~~') ? h.hljs : null))
  const sig = useStore((s) => signature(text, s))
  const html = useMemo(() => renderMarkdown(text, get(), sig), [text, sig, hl])
  useEffect(() => lookUp(text), [text])
  return <div className={['md', compact && 'compact', !compact && jumbo(text) && 'jumbo', className].filter(Boolean).join(' ')} onClick={act} onKeyDown={key} dangerouslySetInnerHTML={{ __html: html }} />
})
const jumbo = (t: string) => t.length < 90 && /^\s*((:[a-z0-9_+-]+:|\p{Extended_Pictographic}[\p{Emoji_Modifier}\u200d\ufe0f\p{Extended_Pictographic}]*)\s*){1,3}$/u.test(t)
function key(e: KeyboardEvent) { if ((e.key === 'Enter' || e.key === ' ') && (e.target as HTMLElement).dataset.at) { e.preventDefault(); e.stopPropagation(); act(e) } }
function act(e: MouseEvent | KeyboardEvent) {
  const t = e.target as HTMLElement
  const b = t.closest<HTMLElement>('[data-act]')
  if (b) { const box = b.closest('.md-code')!; if (b.dataset.act === 'copy') { void copyText(box.querySelector('code')!.textContent!.replace(/\n$/, '')).then((ok) => { if (ok) { b.textContent = 'Copied'; setTimeout(() => { b.textContent = 'Copy' }, 1600) } }) } else b.setAttribute('aria-pressed', String(box.classList.toggle('wrap'))); return }
  const at = t.closest<HTMLElement>('.md-at[role]'); if (at) { const u = userByName(at.dataset.at!); if (u) openPanel({ kind: 'user', userId: u.id as ID }); return }
  const a = t.closest('a'); if (!a || !('button' in e) || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
  const p = appPath(a.getAttribute('href') ?? ''); if (p) { e.preventDefault(); navigate(p) }
}
/** Works on plain http too, where the clipboard API is missing. */
export async function copyText(text: string): Promise<boolean> {
  try { await navigator.clipboard.writeText(text); return true } catch { /* fall through */ }
  const a = document.createElement('textarea'), was = document.activeElement as HTMLElement | null; a.value = text; a.style.cssText = 'position:fixed;opacity:0'; document.body.append(a); a.select(); const ok = document.execCommand('copy'); a.remove(); was?.focus?.({ preventScroll: true }); if (!ok) toast('The browser did not allow copying. Select the text and copy it yourself.', { error: true }); return ok
}

// ───── text out
function walk(l: Tokens, f: (t: Token) => void) { for (const t of l) { f(t); if (t.children) walk(t.children, f) } }
/** The words without the marks, for notifications, previews and search. Lines are kept. */
export function plainText(text: string): string {
  let out = ''; const nl = () => { if (out && !out.endsWith('\n')) out += '\n' }
  walk(md.parse(text, {}), (t) => {
    if (t.type === 'text' || t.type === 'code_inline') out += t.type === 'text' ? t.content.replace(/:([a-z0-9_+-]{1,64}):/g, (m, n) => emojiChar(n) ?? m) : t.content
    else if (t.type === 'fence' || t.type === 'code_block') { nl(); out += t.content }
    else if (t.type === 'softbreak' || t.type === 'hardbreak') nl()
    else if (t.type === 'td_close' || t.type === 'th_close') out += ' '
    else if (t.block && (t.nesting < 0)) nl()
  })
  return out.trim()
}

/** Turns a selected piece of a rendered message back into Markdown, so a copy pastes cleanly anywhere. */
export function toMarkdown(n: Node, list = ''): string {
  if (n.nodeType === 3) { const t = n.textContent ?? ''; return n.parentElement?.closest('pre') ? t : t === '\n' ? '' : n.previousSibling?.nodeName === 'BR' ? t.replace(/^\n/, '') : t }
  const kids = (l = list) => [...n.childNodes].map((c) => toMarkdown(c, l)).join('')
  if (!(n instanceof Element)) return kids()
  const line = (s: string) => s.replace(/^\n+|\n+$/g, '')
  if (n.matches('.md-code-head, button, .sr')) return ''
  if (n.hasAttribute('data-at')) return '@' + n.getAttribute('data-at'); if (n.hasAttribute('data-ch')) return '~' + n.getAttribute('data-ch'); if (n.hasAttribute('data-emoji')) return `:${n.getAttribute('data-emoji')}:`
  if (n.matches('.md-check')) return n.matches('.on') ? '[x] ' : '[ ] '
  switch (n.tagName) {
    case 'IMG': return n.getAttribute('alt') ?? ''
    case 'BR': return '\n'
    case 'STRONG': case 'B': return n.textContent ? `**${kids()}**` : ''
    case 'EM': case 'I': return n.textContent ? `*${kids()}*` : ''
    case 'S': case 'DEL': return n.textContent ? `~~${kids()}~~` : ''
    case 'PRE': { const c = n.textContent ?? ''; const f = '`'.repeat(Math.max(3, ...[...c.matchAll(/^`{3,}/gm)].map((m) => m[0].length + 1))); return `\n${f}${n.getAttribute('data-lang') ?? ''}\n${c.replace(/\n$/, '')}\n${f}\n` }
    case 'CODE': return n.closest('pre') ? kids() : `\`${n.textContent}\``
    case 'A': { const t = kids(), h = n.getAttribute('href') ?? ''; return !h || t === h || 'mailto:' + t === h ? t : `[${t}](${h})` }
    case 'H1': case 'H2': case 'H3': case 'H4': case 'H5': case 'H6': return `\n${'#'.repeat(+n.tagName[1])} ${kids()}\n\n`
    case 'P': return kids() + '\n\n'
    case 'HR': return '\n---\n\n'
    case 'BLOCKQUOTE': return line(kids()).split('\n').map((l) => ('> ' + l).trimEnd()).join('\n') + '\n\n'
    case 'UL': case 'OL': { const start = Number(n.getAttribute('start') ?? 1); let i = 0; return [...n.childNodes].map((c) => { if (!(c instanceof Element)) return ''; const mark = n.tagName === 'UL' ? '- ' : `${start + i++}. `; return list + mark + line(toMarkdown(c, list + ' '.repeat(mark.length))).replace(/\n{2,}/g, '\n') + '\n' }).join('').replace(/^/, list ? '\n' : '') + (list ? '' : '\n') }
    case 'TABLE': { const rows = [...n.querySelectorAll('tr')].map((r) => '| ' + [...r.children].map((c) => line([...c.childNodes].map((x) => toMarkdown(x)).join('')).replaceAll('|', '\\|')).join(' | ') + ' |'); if (rows[0]) rows.splice(1, 0, '|' + ' --- |'.repeat(n.querySelector('tr')!.children.length)); return rows.join('\n') + '\n\n' }
  }
  return kids()
}
