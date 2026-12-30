// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest'
import type { CatchUp, MyChannel } from '@/api/types'
vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }))
const { busiest, chunks, flagText, muteChange, muteDiff, mutedSaid, sectionMute, startText } = await import('./mute')
const { arrive, rowsOf, waitingIn } = await import('@/catchup/queue')

const ch = (id: string, p: Partial<MyChannel> = {}) => ({ id, name: id, muted: false, unread: 0, lastSeq: 9, lastReadSeq: 0, ...p }) as MyChannel
const map = (...l: MyChannel[]) => Object.fromEntries(l.map((c) => [c.id, c]))

describe('muting several channels', () => {
  const channels = map(ch('a'), ch('b', { muted: true }), ch('c'))
  it('sends only what would change, so Undo puts back exactly that', () => {
    expect(muteChange(channels, ['a', 'b', 'c', 'gone'], true)).toEqual(['a', 'c'])
    expect(muteChange(channels, ['a', 'b', 'c'], false)).toEqual(['b'])
  })
  it('offers to unmute only when all are muted', () => {
    expect(sectionMute(channels, ['a', 'b', 'c'], false)).toEqual({ muted: true, label: 'Mute these 3 channels' })
    expect(sectionMute(channels, ['b', 'gone'], false)).toEqual({ muted: false, label: 'Unmute this channel' })
    expect(sectionMute(channels, ['a', 'c'], true)!.label).toBe('Mute these 2 conversations')
    expect(sectionMute(channels, [], false)).toBeNull()
  })
  it('lists the busiest first, then by name', () => {
    const l = [{ id: '1', name: 'team-10', unread: 0 }, { id: '2', name: 'zeta', unread: 4 }, { id: '3', name: 'team-2', unread: 0 }, { id: '4', name: 'alpha', unread: 4 }]
    expect(busiest(l).map((c) => c.name)).toEqual(['alpha', 'zeta', 'team-2', 'team-10'])
  })
  it('saves the difference from what was ticked on opening', () => {
    expect(muteDiff(new Set(['a', 'b']), new Set(['b', 'c']))).toEqual({ mute: ['c'], unmute: ['a'] })
    expect(muteDiff(new Set(['a']), new Set(['a']))).toEqual({ mute: [], unmute: [] })
  })
  it('says what happened', () => {
    expect([mutedSaid(1, 0), mutedSaid(0, 3), mutedSaid(2, 1)]).toEqual(['Muted 1 channel.', 'Unmuted 3 channels.', 'Muted 2 channels and unmuted 1.'])
    expect(chunks([1, 2, 3, 4, 5], 2)).toEqual([[1, 2], [3, 4], [5]])
  })
  it('counts in words', () => {
    expect(flagText(3)).toBe('3 messages wait for you here. Show them in Catch up')
    expect(flagText(1)).toBe('1 message waits for you here. Show it in Catch up')
    expect([startText(1), startText(3)]).toEqual(['1 thing waits for you.', '3 things wait for you.'])
  })
})

describe('a link to what waits in a channel', () => {
  const mention = (id: string, channel: string) => ({ type: 'mention', reason: 'direct', count: 1, message: { id, rootId: null, seq: 3 }, root: null, channel: { id: channel, kind: 'public', name: channel }, at: '' })
  const data = { items: [{ type: 'task', taskId: 't', runId: 'r' }, mention('m1', 'x'), mention('m2', 'y'), mention('m3', 'y')], channels: [{ channelId: 'z', unread: 2, edited: 0, latest: null }], users: [] } as unknown as CatchUp
  const rows = rowsOf(data, {}, map(ch('z', { unread: 2 })))
  it('takes the first, most pressing entry of that channel', () => expect(arrive(rows, 'y', null, true)).toEqual({ choose: 'mm2' }))
  it('says nothing waits, also when the channel is merely unread', () => {
    expect(arrive(rows, 'gone', null, true)).toEqual({ nothing: true })
    expect(arrive(rows, 'z', null, true)).toEqual({ nothing: true })
    expect(waitingIn(rows, 'z')).toBeUndefined()
  })
  it('keeps the entry a person was on when they come back, and chooses again when it is gone', () => {
    expect(arrive(rows, 'y', 'mm3', false)).toEqual({ keep: true })
    expect(arrive(rows, 'y', 'cleared', false)).toEqual({ choose: 'mm2' })
    expect(arrive(rows, 'y', 'mm3', true)).toEqual({ choose: 'mm2' })
  })
})
