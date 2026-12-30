import { describe, expect, it } from 'vitest'
import { macros, parked, pins, plan } from './shortcuts'

describe('personal commands', () => {
  it('combines at most one step per group and makes no changes to an invalid plan', () => {
    expect(plan(['focus-on-call', 'incident', 'ultra', 'dark', 'compact', 'all', 'work/replay'])).toEqual({
      patch: { focusProfile: 'on-call', incidentMode: true, ultra: true, theme: 'dark', density: 'compact' },
      unread: false, to: '/work/replay',
    })
    for (const a of [[], ['ultra'], ['incident', 'normal'], ['dark', 'dark'], ['saved', 'work'], ['dark', '__proto__'], ['toString', 'all'], ['dark', 'https://example.org']]) expect(plan(a)).toBeNull()
    expect(plan(['unread', 'saved'])).toEqual({ patch: {}, unread: true, to: '/saved' })
  })
  it('validates synced preferences and keeps query scopes intact', () => {
    const ok = { name: 'Review', actions: ['comfortable', 'saved'] }
    expect(macros({ macros: [ok, { ...ok, name: ' ' }, { ...ok, actions: ['dark', 'delete'] }] })).toEqual([ok])
    const q = { q: 'from:me has:file', teamId: 'b' }
    expect(pins({ pinnedQueries: [q, { q: '' }] })).toEqual([q])
    expect(parked({ parked: [{ channelId: 'a', rootId: 'reply-1' }, { channelId: '../b' }, { channelId: 'a', messageId: '??' }] })).toEqual([{ channelId: 'a', rootId: 'reply-1' }])
    expect(pins({ pinnedQueries: Array(30).fill(q) })).toHaveLength(10)
  })
})
