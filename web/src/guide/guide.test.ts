import { describe, expect, it } from 'vitest'
import { BAR, PANELS, PLACES, SIDEBAR, nextStop, placeFor, type Spot } from './spots'
import { placeTags, rectOf, type Box } from './tags'
import { WALKS, type Target } from './walks'

const files = import.meta.glob(['../**/*.tsx', '!./**'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const source = Object.values(files).join('\n')
const groups: [string, readonly Spot[]][] = [['sidebar', SIDEBAR], ['bar', BAR], ...PANELS.map((p): [string, readonly Spot[]] => [p.name, p.spots]), ...PLACES.map((p): [string, readonly Spot[]] => [p.id, p.spots])]
const selectors = [...groups.flatMap(([, l]) => l.flatMap((s) => [s.at, ...(s.act ? [s.act] : [])])), ...PANELS.map((p) => p.root)]
const texts = [...groups.flatMap(([, l]) => l.flatMap((s) => [s.say, s.touch, s.when])), ...PLACES.map((p) => p.say)].filter((t): t is string => !!t)

describe('the spots', () => {
  it('name only classes and labels the interface has', () => {
    const gone: string[] = []
    for (const s of new Set(selectors)) {
      const bare = s.replace(/\[[^\]]*\]/g, '')
      for (const [, c] of bare.matchAll(/\.([a-z][\w-]*)/g)) if (!new RegExp(`(?<![\\w-])${c}(?![\\w-])`).test(source)) gone.push(`${s}: .${c}`)
      for (const [, label] of s.matchAll(/="([^"]+)"/g)) if (!source.includes(label)) gone.push(`${s}: ${label}`)
    }
    expect(gone).toEqual([])
  })
  it('are each said once per screen', () => {
    for (const [name, l] of groups) { expect(new Set(l.map((s) => s.at)).size, name).toBe(l.length); expect(new Set(l.map((s) => s.name)).size, name).toBe(l.length) }
    expect(new Set(PLACES.map((p) => p.id)).size).toBe(PLACES.length)
  })
  it('are written the way the rest of the interface is', () => {
    for (const t of texts) { expect(t).toMatch(/[.]$/); expect(t).not.toMatch(/[!—·→]/); expect(t.split(/\.\s/).length, t).toBeLessThanOrEqual(3) }
    for (const [, l] of groups) for (const s of l) expect(s.name).not.toMatch(/[.!]$/)
  })
})

describe('the walkthroughs', () => {
  const targets = WALKS.flatMap((w) => w.steps.flatMap((x) => [x.at, ...(x.or ? [x.or] : [])]))
  it('point only at classes, labels and words the interface has', () => {
    const gone: string[] = [], made = new Set(['Maya', 'Theo', 'Start work', 'network']) // these come from the practice team
    for (const { css, text } of targets as Target[]) {
      for (const [, c] of css.replace(/\[[^\]]*\]/g, '').matchAll(/\.([a-z][\w-]*)/g)) if (!new RegExp(`(?<![\\w-])${c}(?![\\w-])`).test(source)) gone.push(`${css}: .${c}`)
      for (const [, label] of css.matchAll(/aria-label="([^"]+)"/g)) if (!source.includes(label.replace('Options for Channels', 'Options for '))) gone.push(`${css}: ${label}`)
      if (typeof text === 'string' && text && !made.has(text) && !source.includes(text) && !/^Tomorrow at/.test(text)) gone.push(`${css}: ${text}`)
    }
    expect(gone).toEqual([])
  })
  it('lead from one to the next through all of them, and are written like the rest', () => {
    const seen = new Set<string>(); for (let w: string | undefined = WALKS[0].id; w && !seen.has(w); w = WALKS.find((x) => x.id === w)!.next) seen.add(w)
    expect(seen.size).toBe(WALKS.length)
    for (const w of WALKS) for (const t of [w.say, w.end, ...w.steps.map((x) => x.say)]) { expect(t).toMatch(/[.?]$/); expect(t).not.toMatch(/[!—·→]/) }
    for (const w of WALKS) expect(new Set(w.steps.map((x) => x.name)).size, w.id).toBe(w.steps.length)
  })
})

describe('the screens', () => {
  it('cover every address the app has', () => {
    const app = Object.entries(files).find(([k]) => k.endsWith('/shell/App.tsx'))![1], work = Object.entries(files).find(([k]) => k.endsWith('/work/index.tsx'))![1]
    const paths = [...(app + work).matchAll(/<Route path="([^"]+)"/g)].map((m) => m[1]).filter((p) => p !== '/' && p !== '/m/:id').map((p) => p.replace(/\/:\w+\?|\/\*\?/, '').replace(/:\w+/g, 'x1'))
    expect(paths.length).toBeGreaterThan(18)
    for (const p of paths) expect(placeFor(p)?.id, p).toBeTruthy()
    for (const p of PLACES) if (p.path) expect(placeFor(p.path)?.id).toBe(p.id)
    expect(placeFor('/c/1')?.id).toBe('channel'); expect(placeFor('/c/1/pages')?.id).toBe('pages'); expect(placeFor('/c/1/pages/2')?.id).toBe('page'); expect(placeFor('/nowhere')).toBeNull()
  })
  it('are visited once each, starting anywhere', () => {
    const stops = ['a', 'b', 'c', 'd'].map((id) => ({ id })); const seen = new Set<string>(['c']); const way: string[] = []
    for (let at: string | undefined = 'c'; at;) { at = nextStop(stops, at, seen)?.id; if (at) { seen.add(at); way.push(at) } }
    expect(way).toEqual(['d', 'a', 'b'])
    expect(nextStop(stops, 'elsewhere', new Set())?.id).toBe('a')
  })
})

describe('the numbers', () => {
  const meet = (a: Box, b: Box) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h
  it('stay apart and on the screen when controls are side by side at the edge', () => {
    const row = Array.from({ length: 6 }, (_, i): Box => ({ x: 844 + i * 36, y: 11, w: 34, h: 34 })), side: Box[] = [{ x: 0, y: 11, w: 230, h: 34 }, { x: 11, y: 50, w: 252, h: 36 }, { x: 0, y: 92, w: 264, h: 168 }, { x: 28, y: 265, w: 78, h: 26 }, { x: 0, y: 294, w: 262, h: 30 }]
    const tags = placeTags([...row, ...side], 1080, 900).map(rectOf)
    for (const [i, a] of tags.entries()) { expect(a.x).toBeGreaterThanOrEqual(0); expect(a.y).toBeGreaterThanOrEqual(0); expect(a.x + a.w).toBeLessThanOrEqual(1080); for (const b of tags.slice(i + 1)) expect(meet(a, b)).toBe(false) }
  })
  it('leave the middle of a small control free', () => {
    const b = { x: 500, y: 11, w: 34, h: 34 }, [t] = placeTags([b], 1080, 900)
    expect(meet(rectOf(t), { x: b.x + 8, y: b.y + 8, w: 18, h: 18 })).toBe(false)
  })
})
