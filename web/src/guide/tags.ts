// Where the numbers go: on the edge of what they belong to, clear of each other and of their neighbours.
export interface Box { x: number; y: number; w: number; h: number }
export interface Tag { x: number; y: number; end: boolean /* its name opens to the left */ }
export const TAG = { w: 24, h: 20 }
const OUT = 5 // most of a number lies outside, off the words and icons it belongs to
const SMALL = 64 // a control up to this wide has its number in the middle, so it is plain which one it means

const meet = (a: Box, b: Box) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h
const holds = (a: Box, b: Box) => a.x <= b.x && a.y <= b.y && a.x + a.w >= b.x + b.w && a.y + a.h >= b.y + b.h
export const rectOf = (t: Tag): Box => ({ x: t.x - TAG.w / 2, y: t.y - TAG.h / 2, ...TAG })

export function placeTags(boxes: readonly Box[], width: number, height: number, top = 0): Tag[] {
  const out: Tag[] = []; const keep = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v))
  for (const b of boxes) {
    const xs = b.w <= SMALL ? [b.x + b.w / 2] : [b.x + 12, b.x + b.w - 12], ys = [b.y - OUT, b.y + b.h + OUT]
    let best: Tag | null = null, least = Infinity
    ys.forEach((cy, i) => xs.forEach((cx, j) => {
      const t: Tag = { x: keep(cx, TAG.w / 2 + 1, width - TAG.w / 2 - 1), y: keep(cy, top + TAG.h / 2 + 1, height - TAG.h / 2 - 1), end: cx > width * 0.55 }, r = rectOf(t)
      // Another number is the worst thing to cover, then a neighbour, then the control itself, where the edge of the screen
      // pushes the number in, and there the start of its words most of all.
      const cost = 10 * out.filter((o) => meet(rectOf(o), r)).length + 3 * boxes.filter((o) => o !== b && !holds(o, b) && meet(o, r)).length + Math.abs(t.y - cy) / (j || xs.length === 1 ? 5 : 2) + i * 0.4 + j * 0.2
      if (cost < least) { least = cost; best = t }
    }))
    out.push(best!)
  }
  return out
}
