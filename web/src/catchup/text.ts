import type { Message } from '@/api/types'
/** One line of readable text from a message, for lists and notifications. Never rendered as HTML. */
export function plain(m: Pick<Message, 'body' | 'props' | 'files'> & Partial<Pick<Message, 'burned' | 'deletedAt'>>): string {
  if (m.deletedAt) return 'This message was deleted.'
  if (m.burned) return 'A message that disappears after reading.'
  const t = strip(m.body); if (t) return t
  const a = m.props?.attachments?.[0]; const s = a && strip([a.pretext, a.title, a.text].filter(Boolean).join(' ') || a.fallback || ''); if (s) return s
  return m.files?.length ? m.files.map((f) => f.name).join(', ') : ''
}
export function strip(body: string): string {
  return body.slice(0, 4000)
    .replace(/```[^\n`]*\n([\s\S]*?)(```|$)/g, ' $1 ').replace(/`([^`]+)`/g, '$1')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^\s{0,3}(#{1,6}|>+|[-*+]|\d+[.)])\s+/gm, '').replace(/^\s*[-*_]{3,}\s*$/gm, ' ').replace(/^\s*\|?[\s:|-]+\|\s*$/gm, ' ')
    .replace(/(\*\*|__|~~)(?=\S)([\s\S]*?\S)\1/g, '$2').replace(/(^|[\s(])[*_](?=\S)([^*_\n]*\S)[*_](?=[\s).,!?:;]|$)/g, '$1$2')
    .replace(/\s+/g, ' ').trim()
}
