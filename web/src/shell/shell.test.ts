// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest'
import type { MyChannel, SidebarSection } from '@/api/types'
vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }))
const { buildLayout, layoutSelector, moveChannel, moveSection, nudge } = await import('./sections')
const { rank, score } = await import('./fuzzy')
const { isQuiet } = await import('./notify')
const { chips, complete, tokens, without } = await import('@/catchup/query')
const { keyOf, rowsOf } = await import('@/catchup/queue')
const { strip } = await import('@/catchup/text')

const ch = (id: string, p: Partial<MyChannel> = {}) => ({ id, teamId: 't', kind: 'public', name: id, slug: id, memberIds: [], unread: 0, mentionCount: 0, muted: false, hidden: false, archivedAt: null, createdAt: '2026-01-01', lastMessageAt: null, lastSeq: 9, lastReadSeq: 0, ...p }) as MyChannel
const sec = (id: string, channelIds: string[], p: Partial<SidebarSection> = {}): SidebarSection => ({ id, name: id, position: 0, collapsed: false, sort: 'manual', channelIds, ...p })
const src = (list: MyChannel[], sections: SidebarSection[] = []) => ({ channels: Object.fromEntries(list.map((c) => [c.id, c])), sections: { t: sections }, users: {}, me: { id: 'me' } as never, viewing: null as string | null })
const ui = { unreadOnly: false, folded: {}, sort: {} }

describe('sidebar layout', () => {
  it('keeps a parked channel in its section while hiding it from the list until resumed', () => {
    const f = layoutSelector('t', ui), state = src([ch('a'), ch('b')], [sec('ops', ['a', 'b'])])
    expect(f(state)[0].ids).toEqual(['a', 'b'])
    const parked = { ...state, me: { id: 'me', prefs: { parked: [{ channelId: 'a' }] } } as never }
    expect(f(parked)[0]).toMatchObject({ ids: ['b'], all: ['a', 'b'] })
    expect(f({ ...parked, viewing: 'a' })[0].ids).toEqual(['a', 'b'])
    expect(f(state)[0].ids).toEqual(['a', 'b'])
  })
  it('shows each channel once, and only channels of this team plus conversations', () => {
    const l = buildLayout(src([ch('a'), ch('b'), ch('x', { teamId: 'other' }), ch('d', { kind: 'dm', teamId: null })], [sec('s1', ['b', 'gone']), sec('s2', ['b'], { position: 1 })]), 't', ui)
    expect(l.map((s) => [s.key, s.ids])).toEqual([['s1', ['b']], ['s2', []], ['channels', ['a']], ['direct', ['d']]])
  })
  it('lists a shared channel in every team that has it', () => {
    const s = src([ch('a', { sharedTeamIds: ['u'] }), ch('b')]); expect(buildLayout(s, 't', ui)[1].ids).toEqual([]); expect(buildLayout(s, 'u', ui)[0].ids).toEqual(['a'])
  })
  it('keeps mentions visible in a folded section and in a hidden or muted conversation', () => {
    const l = buildLayout(src([ch('a', { mentionCount: 1 }), ch('b'), ch('m', { muted: true, unread: 5 }), ch('d', { kind: 'dm', teamId: null, hidden: true, mentionCount: 1 }), ch('e', { kind: 'dm', teamId: null, hidden: true })], [sec('s1', ['a', 'b', 'm'], { collapsed: true })]), 't', ui)
    expect(l[0].ids).toEqual(['a']); expect(l.at(-1)!.ids).toEqual(['d'])
  })
  it('returns the same array while a message changes only counts, so the list does not re-render', () => {
    const f = layoutSelector('t', ui); const a = src([ch('a'), ch('b')]); const one = f(a)
    expect(f({ ...a, channels: { ...a.channels, b: ch('b', { unread: 3, lastMessageAt: '2026-02-01' }) } })).toBe(one)
  })
  it('moves channels between sections and in order', () => {
    const l = [sec('s1', ['a', 'b', 'c']), sec('s2', ['d'], { position: 1 })]
    expect(moveChannel(l, 'c', 's1', 'a')[0].channelIds).toEqual(['c', 'a', 'b']); expect(moveChannel(l, 'a', 's2', 'd').map((s) => s.channelIds)).toEqual([['b', 'c'], ['a', 'd']]); expect(moveChannel(l, 'a', null).map((s) => s.channelIds)).toEqual([['b', 'c'], ['d']])
    expect(nudge(l, 'a', 1, ['a', 'c'])[0].channelIds).toEqual(['b', 'c', 'a']); expect(nudge(l, 'a', -1, ['a', 'b', 'c'])).toBe(l)
    expect(moveSection(l, 's2', -1).map((s) => [s.id, s.position])).toEqual([['s2', 0], ['s1', 1]])
  })
})
it('ranks word starts above letters in the middle, and rejects what does not match', () => {
  expect(rank('ops', ['laptops', 'cluster-ops', 'ops'], (x) => [x])).toEqual(['ops', 'cluster-ops', 'laptops']); expect(score('clop', 'cluster-ops')).toBeGreaterThan(0); expect(score('xyz', 'cluster-ops')).toBe(0)
})
it('holds quiet hours across midnight, on the day they start', () => {
  const q = { enabled: true, from: '22:00', to: '06:00', days: [5] } // Friday night
  expect(isQuiet(q, new Date(2026, 0, 2, 23, 0))).toBe(true); expect(isQuiet(q, new Date(2026, 0, 3, 5, 59))).toBe(true); expect(isQuiet(q, new Date(2026, 0, 3, 23, 0))).toBe(false); expect(isQuiet(q, new Date(2026, 0, 2, 5, 0))).toBe(false); expect(isQuiet({ ...q, enabled: false }, new Date(2026, 0, 2, 23, 0))).toBe(false)
})
it('reads search operators, keeps quoted text whole, and edits only the word under the caret', () => {
  const q = 'pod crash from:sam in:"cluster ops" https://x.io'
  expect(chips(q).map((t) => [t.op, t.value])).toEqual([['from', 'sam'], ['in', 'cluster ops']]); expect(tokens(q)).toHaveLength(5); expect(without(q, chips(q)[0])).toBe('pod crash in:"cluster ops" https://x.io')
  expect(complete('pod fro later', 7, 'from:')).toEqual({ q: 'pod from: later', caret: 9 }); expect(complete('from:sa', 7, 'from:sam')).toEqual({ q: 'from:sam ', caret: 9 })
})
it('keeps a conversation selected when a newer reply arrives, and shows it again after it was cleared', () => {
  const item = (id: string, rootId: string | null) => ({ type: 'mention', reason: 'thread', count: 1, message: { id, rootId, seq: 5 }, root: null, channel: { id: 'c', name: 'c', kind: 'public' }, at: '' }) as never
  expect(keyOf(item('m1', 'r'))).toBe(keyOf(item('m2', 'r')))
  const list = (id: string) => ({ items: [item(id, 'r')], channels: [], users: [] }); const [row] = rowsOf(list('m1'), {}, {}, 1000); const gone = { [row.sig]: 1000 }
  expect(rowsOf(list('m1'), gone, {}, 2000)).toHaveLength(0); expect(rowsOf(list('m2'), gone, {}, 2000)).toHaveLength(1); expect(rowsOf(list('m1'), gone, {}, 60000)).toHaveLength(1)
})
it('turns Markdown into one readable line without touching identifiers', () => {
  expect(strip('**Drain** `dev_node_03`\n\n- see [the runbook](https://x.io/a)\n```sh\nkubectl get po\n```')).toBe('Drain dev_node_03 see the runbook kubectl get po'); expect(strip('1 * 2 * 3 <b>')).toBe('1 * 2 * 3 <b>')
})
