// @vitest-environment jsdom
// The service worker is plain script, so it is run here as one, against a stand-in for the browser.
import { beforeEach, describe, expect, it, vi } from 'vitest'
import source from '../../public/sw.js?raw'
import type { AlertState } from '@/api/types'

vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }))
const { actionFor, covered, acceptsNotification, extraOnCall } = await import('./notify')
const { lasted, outcome } = await import('@/chat/AlertBar')

type Shown = { title: string; body: string; tag: string; data: Record<string, unknown>; actions?: { action: string }[] }
function worker(fetcher: (url: string, init?: RequestInit) => Promise<unknown>) {
  const on: Record<string, (e: unknown) => void> = {}; const shown: Shown[] = []; const opened: string[] = []
  const self = { addEventListener: (t: string, f: (e: unknown) => void) => { on[t] = f }, skipWaiting() {}, registration: { showNotification: async (title: string, o: object) => { shown.push({ title, ...o } as Shown) } }, clients: { matchAll: async () => [], openWindow: async (u: string) => { opened.push(u) } } }
  new Function('self', 'location', 'fetch', 'caches', 'Notification', source)(self, { origin: 'https://idaten.test' }, fetcher, {}, { maxActions: 2 })
  const fire = async (type: string, e: object) => { let done: Promise<unknown> = Promise.resolve(); on[type]({ ...e, waitUntil: (p: Promise<unknown>) => { done = p } }); await done }
  return { shown, opened, push: (d: object) => fire('push', { data: { json: () => d } }), click: (n: Shown, action = '') => fire('notificationclick', { action, notification: { ...n, close() {} } }) }
}
const message = { userId: 'u', channelId: 'c', body: 'Deploy is waiting on you', props: {}, files: [] }
const answer = (body: unknown, status = 200) => ({ ok: status < 300, status, json: async () => body })

describe('desktop focus profiles', () => {
  const post = { priority: '' as const, persistent: false, ackRequested: false, props: {} }
  const alert = { ...post, props: { alert: { state: 'firing' as const, owner: null, takenAt: null, firstTakenAt: null, firedAt: '', resolvedAt: null } } }
  it('filters only routine alerts in Deep Work', () => {
    expect(acceptsNotification(undefined, post)).toBe(true)
    expect(acceptsNotification('available', post)).toBe(true)
    expect(acceptsNotification('deep', post)).toBe(false)
    for (const m of [alert, { ...post, priority: 'urgent' as const }, { ...post, ackRequested: true }, { ...post, persistent: true }]) expect(acceptsNotification('deep', m)).toBe(true)
  })
  it('adds urgent messages and firing alerts only in unmuted channels while On Call', () => {
    expect(extraOnCall('on-call', alert, false)).toBe(true)
    expect(extraOnCall('on-call', { ...post, priority: 'urgent' }, false)).toBe(true)
    expect(extraOnCall('on-call', { ...post, ackRequested: true }, false)).toBe(false)
    expect(extraOnCall('on-call', alert, true)).toBe(false)
    expect(extraOnCall('available', alert, false)).toBe(false)
  })
})

describe('service worker', () => {
  let calls: [string, RequestInit | undefined][]
  const server = (post: () => Promise<unknown>) => async (url: string, init?: RequestInit) => { calls.push([url, init]); if (init?.method === 'POST') return post(); return answer(url.includes('/messages/') ? message : url.includes('/users/') ? { displayName: 'Dana' } : { name: 'ops', teamId: 't' }) }
  beforeEach(() => { calls = [] })
  const posts = () => calls.filter(([, i]) => i?.method === 'POST').map(([u]) => u)

  it('offers "Mark read" and does it from the id alone, without opening anything', async () => {
    const w = worker(server(async () => answer(null, 204)))
    await w.push({ title: 'Idaten', body: 'New message', messageId: 'm1', channelId: 'c', seq: 4 })
    expect(w.shown[0]).toMatchObject({ title: 'Dana in ops', actions: [{ action: 'read' }], data: { id: 'm1', seq: 4, url: '/m/m1' } })
    await w.click(w.shown[0], 'read')
    expect(posts()).toEqual(['/api/v1/messages/m1/read'])
    expect(w.shown).toHaveLength(1); expect(w.opened).toEqual([])
  })
  it('acknowledges only by the word "Acknowledge", and only with the words on screen', async () => {
    const w = worker(server(async () => answer(null, 204)))
    await w.push({ title: 'Idaten', body: 'New message', messageId: 'm1', ask: true })
    expect(w.shown[0].actions).toMatchObject([{ action: 'ack', title: 'Acknowledge' }])
    await w.click(w.shown[0]); expect(posts()).toEqual([]); expect(w.opened).toEqual(['/m/m1']) // the body of the notification only opens
    await w.click(w.shown[0], 'ack'); expect(posts()).toEqual(['/api/v1/messages/m1/ack'])
    const blind = worker(async () => answer(null, 401)) // the words cannot be fetched
    await blind.push({ title: 'Idaten', body: 'New message', messageId: 'm2', ask: true })
    expect(blind.shown[0].actions).toBeUndefined()
  })
  it('brings the notification back when the server cannot be told', async () => {
    for (const [post, why] of [[async () => answer(null, 401), 'you are signed out'], [async () => { throw new Error('offline') }, 'could not be reached']] as const) {
      const w = worker(server(post))
      await w.push({ title: 'Dana in ops', body: 'The words', messageId: 'm1' })
      await w.click(w.shown[0], 'read')
      expect(w.shown).toHaveLength(2)
      expect(w.shown[1].body).toContain('Could not mark as read'); expect(w.shown[1].body).toContain(why); expect(w.shown[1].body).toContain('The words')
      await w.click(w.shown[1], 'read'); expect(w.shown[2].body.match(/Could not/g)).toHaveLength(1)
    }
  })
  it('puts no button on the test notification', async () => {
    const w = worker(server(async () => answer(null)))
    await w.push({ title: 'Idaten', body: 'Notifications work in this browser.', url: 'https://idaten.test/' })
    expect(w.shown[0].actions).toBeUndefined()
  })
})

describe('closing notifications that have been read', () => {
  const d = { id: 'm5', channelId: 'c', rootId: null, seq: 5, threadOnly: false }
  it('closes what the position covers and nothing else', () => {
    expect(covered(d, { channelId: 'c', seq: 5 })).toBe(true)
    expect(covered(d, { channelId: 'c', seq: 4 })).toBe(false)
    expect(covered(d, { channelId: 'x', seq: 9 })).toBe(false)
    const reply = { ...d, rootId: 'r', threadOnly: true }
    expect(covered(reply, { channelId: 'c', seq: 9 })).toBe(false)
    expect(covered(reply, { rootId: 'r', seq: 9 })).toBe(true)
    expect(covered({ ...d, keep: true }, { channelId: 'c', seq: 9 })).toBe(false)
    expect(covered(undefined, { channelId: 'c', seq: 9 })).toBe(false)
  })
  it('never offers "Mark read" for an acknowledgement that is owed', () => {
    const m = { ackRequested: true, userId: 'other', acks: [], burned: false, burnSeconds: null }
    expect(actionFor(m, 'direct', 'me')).toBe('ack')
    expect(actionFor({ ...m, burnSeconds: 30 }, 'direct', 'me')).toBe('')
    expect(actionFor(m, 'all', 'me')).toBe('read')
    expect(actionFor({ ...m, acks: [{ userId: 'me', at: '' }] as never }, 'direct', 'me')).toBe('read')
  })
})

describe('a resolved alert', () => {
  const a: AlertState = { state: 'resolved', owner: 'u', takenAt: '2026-01-01T10:03:00Z', firstTakenAt: '2026-01-01T10:03:00Z', firedAt: '2026-01-01T10:00:00Z', resolvedAt: '2026-01-01T12:05:00Z' }
  it('says how long it took and who had it', () => {
    expect(outcome(a, 'Dana')).toBe('Resolved in 2 h 5 min. Dana had it.')
    expect(outcome({ ...a, owner: null, firstTakenAt: null }, '')).toBe('Resolved in 2 h 5 min. Nobody took it.')
    expect(lasted(a.firedAt, a.firedAt)).toBe('less than a minute')
  })
})
