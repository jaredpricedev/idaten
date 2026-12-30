// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Message, MyChannel, User } from '@/api/types'

type Socket = { onmessage: (m: { data: string }) => unknown }
let sockets: Socket[] = []
class FakeSocket { readyState = 1; onmessage = () => {}; constructor() { sockets.push(this as unknown as Socket) } send() {} close() {} }
let answer: (method: string, path: string, body: any) => unknown
const reply = (v: unknown, status = 200) => new Response(status === 204 ? null : JSON.stringify(v), { status })

const msg = (seq: number, p: Partial<Message> = {}): Message => ({ id: 'm' + seq, seq, channelId: 'c1', userId: 'u2', rootId: null, kind: 'user', body: 'text ' + seq, props: {}, priority: '', ackRequested: false, persistent: false, burnSeconds: null, burned: false, expiresAt: null, clientId: null, pinnedAt: null, replyCount: 0, lastReplyAt: null, repliers: [], editedAt: null, deletedAt: null, createdAt: new Date(1e12 + seq * 1000).toISOString(), files: [], reactions: [], acks: [], saved: false, ...p })
const channel = (p: Partial<MyChannel> = {}) => ({ id: 'c1', teamId: 't1', kind: 'public', slug: 'ops', name: 'Ops', lastReadSeq: 3, lastSeq: 3, unread: 0, mentionCount: 0, edited: 0, memberIds: [], role: 'member', canPost: true, ...p }) as MyChannel
const page = (messages: Message[], hasOlder = false, hasNewer = false) => ({ messages, users: [], hasOlder, hasNewer })
let S: typeof import('./store'), eventId = 10
const event = (t: string, d: unknown) => sockets.at(-1)!.onmessage({ data: JSON.stringify({ id: ++eventId, t, d }) })
const ids = () => S.get().timelines.c1.ids

beforeEach(async () => {
  vi.resetModules(); sockets = []; eventId = 10; vi.stubGlobal('WebSocket', FakeSocket); window.matchMedia ??= (() => ({ matches: false, addEventListener() {}, removeEventListener() {} })) as never
  answer = (_, p) => { if (p.startsWith('/channels/c1/messages')) return page([msg(1), msg(2), msg(3)]); return {} }
  vi.stubGlobal('fetch', async (u: string, o: RequestInit = {}) => { const path = u.replace('/api/v1', ''); const r = path === '/public' ? {} : path === '/bootstrap' ? { me: { id: 'u1', username: 'jared', prefs: {} }, teams: [], channels: [channel()], sections: {}, users: [{ id: 'u2', username: 'maya' } as User], drafts: [], groups: [], emoji: [], eventId, threadUnread: 0, catchUpCount: 0 } : await answer(o.method ?? 'GET', path, o.body ? JSON.parse(o.body as string) : undefined); return r instanceof Response ? r : reply(r) })
  S = await import('./store'); await S.start(); await S.loadTimeline('c1')
})

describe('sending', () => {
  it('shows a message once, whichever of the reply and the event comes first', async () => {
    for (const first of ['event', 'reply'] as const) {
      const seq = first === 'event' ? 4 : 5; let release = () => {}, cid = ''
      answer = (m, p, b) => { if (m === 'POST' && p.endsWith('/messages')) { cid = b.clientId; return new Promise((ok) => { release = () => ok(msg(seq, { userId: 'u1', clientId: cid, body: b.body })) }) } return {} }
      const sent = S.sendMessage({ channelId: 'c1', body: 'hello' }); expect(ids().at(-1)).toBe(cid); expect(S.get().messages[cid].pending).toBe(true)
      const real = { message: msg(seq, { userId: 'u1', clientId: cid, body: 'hello' }), mentions: [], user: { id: 'u1' } }
      if (first === 'event') await event('message.new', real); release(); await sent; if (first === 'reply') await event('message.new', real)
      expect(ids().filter((i) => S.get().messages[i].clientId === cid)).toEqual(['m' + seq]); expect(S.get().messages[cid]).toBeUndefined()
    }
  })
  it('keeps unsent messages last, in the order they were written', async () => {
    answer = (m) => (m === 'POST' ? new Promise(() => {}) : {}); const now = vi.spyOn(Date.prototype, 'toISOString'); const bodies = ['one', 'two', 'three', 'four']
    bodies.forEach((body, i) => { now.mockReturnValue(`2030-01-01T00:00:0${i}.000Z`); void S.sendMessage({ channelId: 'c1', body }) }); now.mockRestore()
    await event('message.new', { message: msg(9), mentions: [], user: { id: 'u2' } })
    expect(ids().map((i) => S.get().messages[i].body)).toEqual(['text 1', 'text 2', 'text 3', 'text 9', ...bodies])
  })
  it('retries a refused message with the same key and lets it be discarded', async () => {
    const keys: string[] = []; answer = (m, _, b) => { if (m === 'POST') { keys.push(b.clientId); return reply({ error: { code: 'forbidden', message: 'This channel is archived.' } }, 403) } return {} }
    await S.sendMessage({ channelId: 'c1', body: 'x' }); const id = ids().at(-1)!; expect(S.get().messages[id].failed).toBe('This channel is archived.')
    S.retrySend(id); await vi.waitFor(() => expect(S.get().messages[id].failed).toBeTruthy()); expect(keys).toEqual([id, id]); S.discardFailed(id); expect(ids()).toEqual(['m1', 'm2', 'm3'])
  })
})

describe('people', () => {
  it('stay the same object when an event names their fields in another order', () => {
    const u = { id: 'u7', username: 'ann', displayName: 'Ann', roles: ['a'], presence: 'online' } as unknown as User; S.addUsers([u]); const was = S.get().users
    S.addUsers([{ presence: 'online', roles: ['a'], displayName: 'Ann', username: 'ann', id: 'u7' } as unknown as User]); expect(S.get().users).toBe(was)
    S.addUsers([{ ...u, displayName: 'Ann B' }]); expect(S.get().users.u7.displayName).toBe('Ann B')
  })
})

describe('order and gaps', () => {
  it('ignores an event that is replayed', async () => { const d = { message: msg(4), mentions: [], user: { id: 'u2' } }; await event('message.new', d); eventId--; await event('message.new', d); expect(ids()).toEqual(['m1', 'm2', 'm3', 'm4']); expect(S.get().channels.c1.unread).toBe(1) })
  it('sorts by sequence, not by arrival', async () => { await event('message.new', { message: msg(6), mentions: [], user: { id: 'u2' } }); await event('message.new', { message: msg(5), mentions: [], user: { id: 'u2' } }); expect(ids().slice(-2)).toEqual(['m5', 'm6']) })
  it('keeps a message that arrives while a page is loading', async () => {
    S.set({ timelines: {} }); let release = () => {}; answer = () => new Promise((ok) => { release = () => ok(page([msg(1), msg(2), msg(3)])) }); const loading = S.loadTimeline('c1'); await vi.waitFor(() => expect(S.get().timelines.c1.loading).toBe(true)); await Promise.resolve()
    await event('message.new', { message: msg(4), mentions: [], user: { id: 'u2' } }); release(); await loading; expect(ids()).toEqual(['m1', 'm2', 'm3', 'm4'])
  })
  it('does not put new messages at the end of an old page', async () => { answer = () => page([msg(1), msg(2)], false, true); await S.loadTimeline('c1', 1); await event('message.new', { message: msg(9), mentions: [], user: { id: 'u2' } }); expect(ids()).toEqual(['m1', 'm2']) })
  it('keeps replies out of the channel unless they are shared to it', async () => { await event('message.new', { message: msg(4, { rootId: 'm1' }), mentions: [], user: { id: 'u2' } }); await event('message.new', { message: msg(5, { rootId: 'm1', props: { broadcast: true } }), mentions: [], user: { id: 'u2' } }); expect(ids()).toEqual(['m1', 'm2', 'm3', 'm5']) })
})

describe('replies I have not read', () => {
  const live = (seq: number, p: Partial<Message> = {}) => event('message.new', { message: msg(seq, { rootId: 'm1', ...p }), mentions: [], user: { id: p.userId ?? 'u2' } })
  const now = () => S.get().newReplies.m1
  it('count up live, without mine, and clear when the thread is read', async () => {
    await live(4); await live(5); expect(now()).toEqual({ count: 2, first: 'm4' }); expect(S.get().channels.c1.unread).toBe(0)
    S.set({ threadInfo: { m1: { following: true, lastReadSeq: 3 } } }); S.markThreadRead('m1', 5); expect(now()).toBeUndefined()
    await live(6); expect(now()).toEqual({ count: 1, first: 'm6' })
  })
  it('clear when I answer, also from another device, but not what came after my answer', async () => {
    await live(4); await live(5, { userId: 'u1' }); expect(now()).toBeUndefined(); await live(6); expect(now()).toEqual({ count: 1, first: 'm6' })
  })
  it('are not counted twice when the page already had the reply', async () => {
    S.set({ timelines: {} }); answer = (_, p) => (p.startsWith('/channels/c1/messages') ? { ...page([msg(1, { replyCount: 3, lastReplyAt: msg(5).createdAt })]), newReplies: { m1: { count: 3, first: 'x' } } } : {})
    await S.loadTimeline('c1'); await live(5); expect(now()?.count).toBe(3); await live(6); expect(now()?.count).toBe(4)
  })
  it('read elsewhere in part: asks the server for what is left', async () => {
    let asked = ''; S.set({ timelines: {} }); answer = (_, p) => { asked = p; return p.startsWith('/channels/c1/messages') ? { ...page([msg(1)]), newReplies: { m1: { count: p.includes('around') ? 1 : 3, first: 'x' } } } : {} }
    await S.loadTimeline('c1'); await event('thread.read', { rootId: 'm1', seq: 4 }); expect(now()?.count).toBe(3); await vi.waitFor(() => expect(now()?.count).toBe(1)); expect(asked).toContain('around=1')
  })
  it('in a thread I do not follow are settled after I leave, with one question, and only if I read on', async () => {
    vi.useFakeTimers(); try {
      const asked: string[] = []; answer = (_, p) => { asked.push(p); return p.startsWith('/channels/c1/messages') ? { ...page([msg(1, { replyCount: 1, lastReplyAt: msg(4).createdAt })]), newReplies: {} } : {} }
      S.openChannel('c1'); await live(4); S.openChannel(null); await vi.advanceTimersByTimeAsync(2000); expect(asked).toEqual([]); expect(now()?.count).toBe(1)
      S.openChannel('c1'); await event('message.new', { message: msg(5), mentions: [], user: { id: 'u2' } }); S.markRead('c1', 5); expect(now()?.count).toBe(1); S.openChannel(null); await vi.advanceTimersByTimeAsync(2000)
      expect(asked.filter((p) => p.includes('/messages'))).toHaveLength(1); expect(now()).toBeUndefined()
    } finally { vi.useRealTimers() }
  })
  it('one that is deleted no longer counts', async () => {
    answer = (_, p) => (p.startsWith('/messages/m1/thread') ? { ...page([msg(1)]), thread: { following: true, lastReadSeq: 1 } } : {}); await S.loadThread('m1'); await live(4); await live(5)
    await event('message.deleted', { id: 'm4', channelId: 'c1', rootId: 'm1' }); await Promise.resolve(); expect(now()).toEqual({ count: 1, first: 'm5' })
  })
})

describe('edits to what I have read', () => {
  const old = (seq: number, p: Partial<Message> = {}) => msg(seq, { createdAt: new Date(Date.now() - 3600000).toISOString(), ...p })
  const edited = (seq: number, p: Partial<Message> = {}) => event('message.updated', { message: old(seq, { body: 'new text', editedAt: new Date().toISOString(), ...p }) })
  const count = () => S.get().channels.c1.edited, pause = () => new Promise((r) => setTimeout(r, 5))
  beforeEach(() => { S.set((s) => ({ channels: { c1: { ...s.channels.c1, edited: 0 } } })); S.putMessages([old(1), old(2), old(3)]) })
  it('count once for each message in a channel that is not open', async () => { await edited(1); await pause(); await edited(1); expect(count()).toBe(1); await edited(2); expect(count()).toBe(2); expect(S.get().edits.c1).toBeUndefined() })
  it('leave out mine, new messages I have still to read, and corrections within two minutes', async () => {
    await edited(1, { userId: 'u1' }); await edited(9); await edited(2, { createdAt: new Date(Date.now() - 60000).toISOString() }); expect(count()).toBe(0)
  })
  it('a reply is measured by its thread if I follow it', async () => {
    S.set({ threadInfo: { m1: { following: true, lastReadSeq: 1 } } }); await edited(2, { rootId: 'm1' }); expect(count()).toBe(0)
    S.set({ threadInfo: { m1: { following: true, lastReadSeq: 2 } } }); await pause(); await edited(2, { rootId: 'm1' }); expect(count()).toBe(1)
  })
  it('are listed while the channel is open; putting the list away tells the server how far', async () => {
    const sent: unknown[] = [], stop = S.watchEdits('c1'); await edited(1); expect(Object.keys(S.get().edits.c1)).toEqual(['m1']); expect(count()).toBe(1)
    answer = (m, p, b) => { if (m === 'POST') { sent.push([p, b]); return reply(null, 204) } return p.endsWith('/edits') ? { items: [{ message: S.get().messages.m1, root: null, position: 40, at: S.get().messages.m1.editedAt }], users: [], position: 44 } : {} }
    await S.sawAllEdits('c1', true); expect(count()).toBe(0); expect(S.get().edits.c1).toBeUndefined(); expect(sent).toEqual([['/channels/c1/edits/seen', { position: 44 }]]); stop()
    await S.sawAllEdits('c1'); expect(S.get().edits.c1).toBeUndefined() // nobody looks at it any more
  })
  it('marked as seen in another window of mine: the line goes here too', async () => {
    const stop = S.watchEdits('c1'), read = (edited?: number) => event('channel.read', { channelId: 'c1', seq: 3, unread: 0, mentionCount: 0, edited })
    await edited(1); await edited(2); S.sawEdit(S.get().messages.m2); await read(); expect(count()).toBe(1); await read(0); expect(count()).toBe(0); expect(Object.keys(S.get().edits.c1)).toEqual(['m2']); stop()
    await read(3); expect(count()).toBe(3)
  })
  it('one that is deleted leaves the list', async () => { const stop = S.watchEdits('c1'); await edited(1); await edited(2); await event('message.deleted', { id: 'm1', channelId: 'c1', rootId: null }); expect(Object.keys(S.get().edits.c1)).toEqual(['m2']); expect(count()).toBe(1); stop() })
  it('after a long gap the server says it again', async () => {
    const stop = S.watchEdits('c1'); S.openChannel('c1'); await edited(1); expect(count()).toBe(1); await event('refetch', {}); await vi.waitFor(() => expect(S.get().edits.c1).toBeUndefined()); expect(count()).toBe(0); expect(ids()).toEqual(['m1', 'm2', 'm3']); stop()
  })
})

describe('burn after reading', () => {
  it('an update without the text does not blank what the reader opened, and a removal does', async () => {
    S.putMessages([msg(3, { burnSeconds: 60, body: 'secret', burned: false })]); await event('message.updated', { message: msg(3, { burnSeconds: 60, body: '', burned: true, pinnedAt: 'x' }) }); expect(S.get().messages.m3).toMatchObject({ body: 'secret', burned: false, pinnedAt: 'x' })
    await event('message.deleted', { id: 'm3', channelId: 'c1' }); expect(ids()).toEqual(['m1', 'm2'])
  })
})

describe('drafts', () => {
  it('a late copy from the server does not replace newer typing', async () => { S.setDraft('c1', null, 'newer text'); await event('draft.changed', { draft: { channelId: 'c1', rootId: null, body: 'old', props: {}, updatedAt: '' } }); expect(S.get().drafts.c1.body).toBe('newer text') })
  it('saves in order and tries again after a failure', async () => {
    vi.useFakeTimers(); try {
      const saved: string[] = []; let up = false; answer = (_, p, b) => { if (p !== '/drafts') return {}; if (!up) return reply({ error: { code: 'x', message: 'x' } }, 503); saved.push(b.body); return reply(null, 204) }
      S.setDraft('c1', null, 'keep me'); await vi.advanceTimersByTimeAsync(1000); expect(saved).toEqual([]); up = true; S.saveDrafts(); await vi.advanceTimersByTimeAsync(10); expect(saved).toEqual(['keep me']); S.saveDrafts(); await vi.advanceTimersByTimeAsync(10); expect(saved).toEqual(['keep me'])
    } finally { vi.useRealTimers() }
  })
})
