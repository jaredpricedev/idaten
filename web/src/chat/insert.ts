// Edits to a text box that keep the browser's undo history.
export function replace(el: HTMLTextAreaElement, start: number, end: number, text: string, from?: number, to?: number) {
  el.focus(); el.setSelectionRange(start, end)
  if (!(text ? document.execCommand('insertText', false, text) : start === end || document.execCommand('delete'))) { el.setRangeText(text, start, end, 'end'); el.dispatchEvent(new Event('input', { bubbles: true })) }
  if (from !== undefined) el.setSelectionRange(start + from, start + (to ?? from))
}
/** Is this position inside a ``` block that has not ended? */
export function inFence(text: string, at: number) { let open = ''; for (const l of text.slice(0, at).split('\n')) { const m = /^\s{0,3}(`{3,}|~{3,})/.exec(l); if (!m) continue; if (!open) open = m[1]; else if (m[1][0] === open[0] && m[1].length >= open.length && !l.trim().slice(m[1].length)) open = '' } return !!open }

export type Mark = 'bold' | 'italic' | 'strike' | 'code' | 'block' | 'quote' | 'list' | 'numbers' | 'link'
const WRAP: Partial<Record<Mark, string>> = { bold: '**', italic: '*', strike: '~~', code: '`' }
export function format(el: HTMLTextAreaElement, kind: Mark) {
  const { value: v, selectionStart: a, selectionEnd: b } = el, sel = v.slice(a, b), w = WRAP[kind]
  if (w) {
    if (v.slice(a - w.length, a) === w && v.slice(b, b + w.length) === w && !(w === '*' && v[a - 2] === '*' && v[a - 3] !== '*')) return replace(el, a - w.length, b + w.length, sel, 0, sel.length)
    return replace(el, a, b, w + sel + w, w.length, w.length + sel.length)
  }
  if (kind === 'link') return /^https?:\/\/\S+$/.test(sel) ? replace(el, a, b, `[](${sel})`, 1) : replace(el, a, b, `[${sel}](https://)`, sel ? sel.length + 3 : 1, sel ? sel.length + 11 : 1)
  if (kind === 'block') { const lead = a && v[a - 1] !== '\n' ? '\n' : ''; return replace(el, a, b, `${lead}\`\`\`\n${sel}\n\`\`\`${v[b] && v[b] !== '\n' ? '\n' : ''}`, lead.length + 4, lead.length + 4 + sel.length) }
  const s = v.lastIndexOf('\n', a - 1) + 1; let e = v.indexOf('\n', b); if (e < 0) e = v.length; const lines = v.slice(s, e).split('\n'); const re = kind === 'quote' ? /^> ?/ : kind === 'list' ? /^\s*[-*] / : /^\s*\d+[.)] /
  const on = lines.every((l) => re.test(l)); const out = lines.map((l, i) => (on ? l.replace(re, '') : (kind === 'quote' ? '> ' : kind === 'list' ? '- ' : `${i + 1}. `) + l)).join('\n'); replace(el, s, e, out, out.length)
}
/** A new line inside a list starts the next item; on an empty item it ends the list. */
export function newline(el: HTMLTextAreaElement) {
  const { value: v, selectionStart: a, selectionEnd: b } = el; const s = v.lastIndexOf('\n', a - 1) + 1, line = v.slice(s, a); const m = !inFence(v, a) && /^(\s*)([-*]|(\d+)([.)])|>)( +)(\[[ xX]\] )?/.exec(line)
  if (!m) return replace(el, a, b, '\n'); if (line.length === m[0].length && a === b) return replace(el, s, a, '')
  replace(el, a, b, `\n${m[1]}${m[3] ? Number(m[3]) + 1 + m[4] : m[2]}${m[5]}${m[6] ? '[ ] ' : ''}`)
}
/** Rows of cells from a spreadsheet or a web page, or null. */
export function pastedTable(html: string, text: string): string[][] | null {
  if (/<table[\s>]/i.test(html)) { const d = new DOMParser().parseFromString(html, 'text/html'); const t = d.querySelectorAll('table'); if (t.length === 1 && d.body.textContent!.trim() === t[0].textContent!.trim()) { const r = [...t[0].rows].map((x) => [...x.cells].map((c) => c.textContent!.replace(/\s+/g, ' ').trim())); if (r.length > 1 && r[0].length > 1) return r } }
  const r = text.replace(/\n$/, '').split('\n').map((l) => l.split('\t')); return r.length > 1 && r[0].length > 1 && r.every((x) => x.length === r[0].length) ? r : null
}
export const asTable = (r: string[][]) => { const n = Math.max(...r.map((x) => x.length)); const row = (x: string[]) => '| ' + Array.from({ length: n }, (_, i) => (x[i] ?? '').replaceAll('|', '\\|') || ' ').join(' | ') + ' |'; return [row(r[0]), '|' + ' --- |'.repeat(n), ...r.slice(1).map(row)].join('\n') }
