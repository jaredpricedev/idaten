// Subsequence match with a score: starts of words and runs of letters win, so "opsal" finds "ops-alerts" first.
const start = (t: string, i: number) => i === 0 || /[\s._\-/@#]/.test(t[i - 1])
export function score(query: string, text: string): number {
  const q = query.toLowerCase().trim(), t = text.toLowerCase(); if (!q) return 1; if (!t) return 0
  if (t === q) return 1000
  const at = t.indexOf(q); if (at >= 0) return (start(t, at) ? 700 : 400) - Math.min(at, 60) - Math.min(t.length - q.length, 60)
  const words = q.split(/\s+/); if (words.length > 1) { const s = words.map((w) => score(w, text)); return s.every(Boolean) ? Math.min(...s) * 0.8 : 0 }
  let n = 0, from = 0, run = 0
  for (const c of q) { const i = t.indexOf(c, from); if (i < 0) return 0; run = i === from && from > 0 ? run + 1 : 0; n += 4 + (start(t, i) ? 12 : 0) + run * 5 - Math.min(i - from, 8); from = i + 1 }
  return n > q.length * 6 ? n : 0
}
export function rank<T>(query: string, list: T[], text: (x: T) => string[], boost: (x: T) => number = () => 0, max = 20, min = 0): T[] {
  return list.map((x) => ({ x, s: Math.max(0, ...text(x).map((t) => score(query, t))) })).filter((r) => r.s > min).map((r) => ({ ...r, s: r.s + boost(r.x) })).sort((a, b) => b.s - a.s).slice(0, max).map((r) => r.x)
}
