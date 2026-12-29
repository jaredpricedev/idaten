import { describe, expect, it } from 'vitest'
import type { ChannelEdits, Message } from '@/api/types'
import { changedLine, countNew, fromPage, mergeEdits, newestFirst, newReplies, seenThrough, tellsMe, unseen, withReply } from './changes'

const at = (min: number) => new Date(Date.UTC(2026, 0, 5, 9, min)).toISOString()
const reply = (seq: number, p: Partial<Message> = {}) => ({ id: 'r' + seq, seq, userId: 'alice', kind: 'user', deletedAt: null, ...p }) as Message

describe('new replies', () => {
  it('counts what others wrote after the place I have read to, and points at the first of them', () => {
    const l = [reply(12), reply(10), reply(11, { userId: 'me' }), reply(9), reply(13, { kind: 'system' }), reply(14, { deletedAt: at(1) })]
    expect(countNew(l, 'me', 9)).toEqual({ count: 2, first: 'r10' })
    expect(countNew(l, 'me', 12)).toBeUndefined()
  })
  it('counts up as replies arrive and keeps the first', () => {
    const one = withReply(undefined, reply(10), 'me', 0); expect(one).toEqual({ count: 1, first: 'r10' })
    expect(withReply(one, reply(11), 'me', 0)).toEqual({ count: 2, first: 'r10' })
    expect(withReply(one, reply(11, { userId: 'me' }), 'me', 0)).toBe(one)
    expect(withReply(one, reply(11, { kind: 'system' }), 'me', 0)).toBe(one)
    expect(withReply(undefined, reply(11), 'me', 11)).toBeUndefined() // read on another device already
  })
  it('stops at a hundred', () => { const l = Array.from({ length: 130 }, (_, i) => reply(i + 1)); expect(countNew(l, 'me', 0)!.count).toBe(100); expect(withReply({ count: 100, first: 'r1' }, reply(200), 'me', 0)!.count).toBe(100); expect(newReplies(100)).toBe('100+ new replies'); expect(newReplies(1)).toBe('1 new reply') })
})

describe('what a page says', () => {
  const old = { a: { count: 3, first: 'x' }, b: { count: 1, first: 'y' } }
  it('replaces what was known about its own messages only', () => expect(fromPage(old, { a: { count: 1, first: 'z' } }, ['a', 'c'])).toEqual({ a: { count: 1, first: 'z' }, b: old.b }))
  it('clears a message it says nothing about', () => expect(fromPage(old, {}, ['a'])).toEqual({ b: old.b }))
  it('gives back the same object when nothing changed, and leaves everything alone when the server does not say', () => { expect(fromPage(old, { a: { count: 3, first: 'x' } }, ['a'])).toBe(old); expect(fromPage(old, undefined, ['a'])).toBe(old) })
})

describe('edits I am told about', () => {
  const m = (p: Partial<Message> = {}) => reply(20, { createdAt: at(0), editedAt: at(10), ...p }), before = { editedAt: null }
  it('somebody else changed what I had read', () => expect(tellsMe(m(), before, 'me', 20)).toBe(true))
  it('not my own, not one I have still to read, not a deleted one', () => { expect(tellsMe(m({ userId: 'me' }), before, 'me', 20)).toBe(false); expect(tellsMe(m(), before, 'me', 19)).toBe(false); expect(tellsMe(m({ deletedAt: at(11) }), before, 'me', 20)).toBe(false) })
  it('not a correction within two minutes of posting', () => { expect(tellsMe(m({ editedAt: at(2) }), before, 'me', 20)).toBe(false); expect(tellsMe(m({ editedAt: new Date(+new Date(at(2)) + 1).toISOString() }), before, 'me', 20)).toBe(true) })
  it('not a pin or a mark on something edited earlier', () => expect(tellsMe(m(), { editedAt: at(10) }, 'me', 20)).toBe(false))
  it('again when it is changed again', () => expect(tellsMe(m({ editedAt: at(30) }), { editedAt: at(10) }, 'me', 20)).toBe(true))
  it('for a message that is not here, only when the edit is happening now', () => { expect(tellsMe(m(), undefined, 'me', 20, +new Date(at(10)) + 900)).toBe(true); expect(tellsMe(m(), undefined, 'me', 20, +new Date(at(40)))).toBe(false) })
})

describe('the list of changes', () => {
  const item = (id: string, position: number, min: number) => ({ message: { id, editedAt: at(min) }, root: null, position, at: at(min) }) as unknown as ChannelEdits['items'][number]
  const items = [item('c', 130, 30), item('b', 120, 20), item('a', 110, 10)]
  it('leaves out what I saw on an earlier visit and keeps what I saw on this one', () => {
    const e = mergeEdits(items, { b: { id: 'b', at: at(20), seen: true } }, new Map([['a', at(10)], ['b', at(20)]]), 0)
    expect(newestFirst(e).map((x) => [x.id, x.seen])).toEqual([['c', false], ['b', true]]); expect(unseen(e)).toBe(1)
  })
  it('names a change the same whether it came by socket or from the server', () => expect(newestFirst(mergeEdits([{ ...item('a', 110, 10), at: at(11) }], undefined, new Map(), 0))[0].at).toBe(at(10)))
  it('lists a message again when it changed after I saw it', () => expect(unseen(mergeEdits([item('a', 140, 40)], undefined, new Map([['a', at(10)]]), 0))).toBe(1))
  it('keeps an edit that came by socket after the server was asked, and drops one from before that', () => {
    const live = (id: string, came: number) => ({ id, at: at(50), seen: false, came })
    expect(Object.keys(mergeEdits(items, { x: live('x', 1000), y: live('y', 900) }, new Map(), 950)).sort()).toEqual(['a', 'b', 'c', 'x'])
  })
  it('keeps what I saw on this visit after the server has taken it off my list', () => expect(Object.keys(mergeEdits([], { a: { id: 'a', at: at(10), seen: true }, b: { id: 'b', at: at(20), seen: false } }, new Map(), 5))).toEqual(['a']))
  it('clears the server only as far as there is no gap', () => {
    const saw = (...l: string[]) => new Map(l.map((i) => [i, at({ a: 10, b: 20, c: 30 }[i]!)]))
    expect(seenThrough(items, saw('c'), 200)).toBe(0); expect(seenThrough(items, saw('a'), 200)).toBe(110); expect(seenThrough(items, saw('a', 'c'), 200)).toBe(110)
    expect(seenThrough(items, saw('a', 'b', 'c'), 200)).toBe(200); expect(seenThrough([], saw(), 200)).toBe(0)
  })
  it('does not clear a full list by reading it, since more may be behind it', () => { const l = Array.from({ length: 20 }, (_, i) => item('m' + i, 100 + i, i)); expect(seenThrough(l, new Map(l.map((x) => [x.message.id, x.at])), 200)).toBe(0) })
  it('says it in words', () => { expect(changedLine(1)).toBe('1 message changed since you read it'); expect(changedLine(2)).toBe('2 messages changed since you read them'); expect(changedLine(20)).toBe('20 or more messages changed since you read them') })
})
