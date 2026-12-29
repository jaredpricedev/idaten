// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import type { CatchUp, Message, MyChannel } from '@/api/types'
import { onlyChanged, rowsOf } from './queue'

const ch = (id: string, p: Partial<MyChannel>) => ({ id, unread: 0, edited: 0, lastReadSeq: 10, ...p }) as MyChannel
const latest = (seq: number) => ({ id: 'm' + seq, seq, kind: 'user' }) as Message
const list = (channels: CatchUp['channels']): CatchUp => ({ items: [], users: [], channels })
describe('channels in Catch up', () => {
  it('a channel with only changes comes after those with unread messages', () => {
    const rows = rowsOf(list([{ channelId: 'a', unread: 0, edited: 2, latest: null }, { channelId: 'b', unread: 3, edited: 1, latest: latest(20) }]), {}, { a: ch('a', { edited: 2 }), b: ch('b', { unread: 3, edited: 1 }) })
    expect(rows.map((r) => [r.key, r.kind === 'channel' && r.edited, onlyChanged(r)])).toEqual([['cb', 1, false], ['ca', 2, true]])
  })
  it('stays for its changes after its messages were read, and goes when they are seen', () => {
    const l = list([{ channelId: 'b', unread: 3, edited: 1, latest: latest(20) }])
    expect(rowsOf(l, {}, { b: ch('b', { lastReadSeq: 20, edited: 1 }) }).map(onlyChanged)).toEqual([true]); expect(rowsOf(l, {}, { b: ch('b', { lastReadSeq: 20 }) })).toEqual([])
  })
  it('unread messages that have an entry of their own do not make it an unread channel', () => expect(rowsOf(list([{ channelId: 'a', unread: 0, edited: 1, latest: null }]), {}, { a: ch('a', { unread: 4, edited: 1 }) }).map(onlyChanged)).toEqual([true]))
})
