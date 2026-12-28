// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { asTable, inFence, pastedTable } from './insert'
import { regroup } from './Timeline'

describe('typing', () => {
  it('knows when the caret is inside a code block', () => { const t = 'a\n```yaml\nb: 1\n```\nc'; expect(inFence(t, t.indexOf('b:'))).toBe(true); expect(inFence(t, t.length)).toBe(false); expect(inFence('````\n```\nx', 10)).toBe(true) })
  it('reads cells from a spreadsheet and leaves ordinary text alone', () => { expect(pastedTable('', 'a\tb\n1\t2\n')).toEqual([['a', 'b'], ['1', '2']]); expect(pastedTable('', 'one line\tonly')).toBeNull(); expect(pastedTable('', 'a\tb\nno tab')).toBeNull(); expect(pastedTable('<p>intro</p><table><tr><td>a</td><td>b</td></tr><tr><td>1</td><td>2</td></tr></table>', 'x')).toBeNull(); expect(asTable([['a|b', 'c'], ['1', '']])).toBe('| a\\|b | c |\n| --- | --- |\n| 1 |   |') })
})
describe('row groups', () => {
  const l = (a: number, b: number) => Array.from({ length: b - a }, (_, i) => String(a + i))
  it('keeps full groups when older pages and new messages arrive', () => {
    const one = regroup(l(100, 200), []); const two = regroup(l(50, 201), one); expect(two.flat()).toEqual(l(50, 201)); expect(two).toContain(one[0]); expect(two).toContain(one[1])
    let g = two; for (let n = 202; n < 260; n++) { g = regroup(l(50, n), g); expect(g.flat()).toEqual(l(50, n)) } expect(g.length).toBeLessThan(7)
  })
  it('survives a removal in the middle', () => { const a = regroup(l(0, 120), []); const ids = l(0, 120).filter((x) => x !== '60'); expect(regroup(ids, a).flat()).toEqual(ids) })
})
