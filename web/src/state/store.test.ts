// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Message, MyChannel, User } from '@/api/types'

type Socket = { onmessage: (m: { data: string }) => unknown }
let sockets: Socket[] = []
class FakeSocket { readyState = 1; onmessage = () => {}; constructor() { sockets.push(this as unknown as Socket) } send() {} close() {} }
let answer: (method: string, path: string, body: any) => unknown
const reply = (v: unknown, status = 200) => new Response(status === 204 ? null : JSON.stringify(v), { status })

const msg = (seq: number, p: Partial<Message> = {}): Message => ({ id: 'm' + seq, seq, channelId: 'c1', userId: 'u2', rootId: null, kind: 'user', body: 'text ' + seq, props: {}, priority: '', ackRequested: false, persistent: false, burnSeconds: null, burned: false, expiresAt: null, clientId: null, pinnedAt: null, replyCount: 0, lastReplyAt: null, repliers: [], editedAt: null, deletedAt: null, createdAt: new Date(1e12 + seq * 1000).toISOString(), files: [], reactions: [], acks: [], saved: false, ...p })
const channel = (p: Partial<MyChannel> = {}) => ({ id: 'c1', teamId: 't1', kind: 'public', slug: 'ops', name: 'Ops', lastReadSeq: 3, lastSeq: 3, unread: 0, mentionCount: 0, memberIds: [], role: 'member', canPost: true, ...p }) as MyChannel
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
