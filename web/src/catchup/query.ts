// The search box's own understanding of operators, for chips and suggestions. The server parses the text again.
export const OPS = [
  { op: 'from', hint: 'who wrote it' }, { op: 'in', hint: 'a channel, or a conversation with @someone' }, { op: 'before', hint: 'earlier than a date' }, { op: 'after', hint: 'later than a date' }, { op: 'on', hint: 'one day' }, { op: 'has', hint: 'a file, link, pin or reaction' }, { op: 'is', hint: 'in a thread, saved or unread' },
] as const
export type Op = (typeof OPS)[number]['op']
export const VALUES: Partial<Record<Op, [string, string][]>> = { has: [['file', 'has a file'], ['link', 'has a link'], ['pin', 'is pinned'], ['reaction', 'has a reaction']], is: [['thread', 'is part of a thread'], ['saved', 'is saved by me'], ['unread', 'is unread']] }
export interface Token { text: string; start: number; end: number; op?: Op; value?: string }
export function tokens(q: string): Token[] {
  const out: Token[] = []; let start = -1, quoted = false
  const push = (end: number) => { const text = q.slice(start, end); const m = /^([a-z]+):(.*)$/is.exec(text); const op = m && OPS.find((o) => o.op === m[1].toLowerCase())?.op; out.push({ text, start, end, ...(op ? { op, value: m![2].replace(/^"|"$/g, '') } : {}) }); start = -1 }
  for (let i = 0; i < q.length; i++) { const c = q[i]; if (/\s/.test(c) && !quoted) { if (start >= 0) push(i) } else { if (start < 0) start = i; if (c === '"') quoted = !quoted } }
  if (start >= 0) push(q.length); return out
}
export const chips = (q: string) => tokens(q).filter((t) => t.op && t.value)
export const without = (q: string, t: Token) => (q.slice(0, t.start) + q.slice(t.end)).replace(/\s+/g, ' ').trim()
/** Replace the word under the caret. An operator without a value keeps the caret right after its colon. */
export function complete(q: string, caret: number, text: string): { q: string; caret: number } { const t = tokens(q).find((x) => x.start <= caret && caret <= x.end); const a = t?.start ?? caret, b = t?.end ?? caret; const add = text.endsWith(':') ? text : text + ' '; return { q: q.slice(0, a) + add + (add.endsWith(' ') ? q.slice(b).trimStart() : q.slice(b)), caret: a + add.length } }
export const at = (q: string, caret: number) => tokens(q).find((x) => x.start < caret && caret <= x.end)
/** Local calendar day as YYYY-MM-DD. */
export const day = (back: number, now = new Date()) => { const d = new Date(now.getFullYear(), now.getMonth(), now.getDate() - back); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}` }
