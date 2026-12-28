// Just enough reading of Markdown source for the outline and the task boxes. Fenced code is skipped.
export interface Heading { level: number; text: string; line: number }
export interface Task { pos: number; done: boolean; line: number } // pos: index of the character between the brackets

export function scan(src: string): { headings: Heading[]; tasks: Task[] } {
  const headings: Heading[] = [], tasks: Task[] = []
  let fence = '', pos = 0
  src.split('\n').forEach((l, line) => {
    const f = /^\s*(```+|~~~+)/.exec(l)
    if (f) {
      if (!fence) fence = f[1]
      else if (f[1][0] === fence[0] && f[1].length >= fence.length) fence = ''
    } else if (!fence) {
      const h = /^(#{1,6})\s+(.*?)(?:\s+#+)?\s*$/.exec(l)
      if (h && h[2]) headings.push({ level: h[1].length, text: h[2].replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/[*_`~]/g, ''), line })
      const t = /^((?:\s*>)*\s*(?:[-*+]|\d{1,9}[.)])\s+\[)([ xX])\](?= )/.exec(l)
      if (t) tasks.push({ pos: pos + t[1].length, done: t[2] !== ' ', line })
    }
    pos += l.length + 1
  })
  return { headings, tasks }
}
/** Page links in a body, as written by "Share" and "Copy link". */
export function pageLinks(src: string): string[] {
  return [...new Set([...src.matchAll(/\/c\/[0-9a-f-]{36}\/pages\/([0-9a-f-]{36})/g)].map((m) => m[1]))]
}
