import { describe, expect, it } from 'vitest'
import { CHANNELS, SAID, WORK, id } from '@/practice/ids'
import { create } from '@/practice/server'
import { draft, handover, limitNotice, replay, type Shift } from './shift'

const at = (hour: number) => new Date(Date.UTC(2026, 0, 1, hour)).toISOString()
const snapshot: Shift = {
  at: at(48), names: { a: 'Alice', b: 'Bea' }, limited: false,
  alerts: [
    { messageId: 'open', title: 'Lagging', owner: 'a', firedAt: at(0), resolvedAt: null },
    { messageId: 'disk', title: 'Disk', owner: 'b', firedAt: at(1), resolvedAt: at(7) },
    { messageId: 'new', title: 'CPU', owner: null, firedAt: at(47), resolvedAt: null },
  ],
  changes: [
    { messageId: 'disk', at: at(2), actorId: 'a', action: 'handed', userId: 'b' },
    { messageId: 'disk', at: at(2), actorId: 'a', action: 'took', userId: 'a' },
  ],
  decisions: [
    { messageId: 'freeze', text: '@channel\nStay on this version. Contact ops@example.com.', at: at(0), by: 'a', ended: at(44) },
    { messageId: 'evacuate', text: 'Drain node.', at: at(5), by: 'b', ended: at(6) },
  ],
  work: [
    { id: 'one', parentId: 'run1', kind: 'task', title: 'Verify', source: 'Recovery', owner: 'a', dueAt: at(1), dueOn: null },
    { id: 'two', parentId: 'board1', kind: 'card', title: 'Order', source: 'Ops', owner: null, dueAt: null, dueOn: '2026-01-01' },
  ],
}

describe('incident replay', () => {
  it('keeps the order of rapid handoffs and shows channel decisions only inside the selected alert window', () => {
    const timeline = replay(snapshot, 'disk')
    expect(timeline.map((m) => m.kind)).toEqual(['fired', 'owner', 'owner', 'decision', 'ended', 'resolved'])
    expect(timeline[1].detail).toBe('Alice took ownership')
    expect(timeline[2].detail).toBe('Alice handed over to Bea')
    expect(replay(snapshot).at(-1)?.messageId).toBe('new')
    expect(snapshot.changes[0].action).toBe('handed')
  })
})

describe('shift handover', () => {
  const groups = handover(snapshot, 8, String)
  it('keeps older open work, lists unassigned alerts first and calls out decisions ended this shift', () => {
    expect(groups[0].items.map((item) => item.title)).toEqual(['CPU', 'Lagging'])
    expect(groups[1].items).toHaveLength(1)
    expect(groups[1].items[0].detail).toContain('No longer in effect')
    expect(groups[2].items.map((item) => item.href)).toEqual(['/work/runs/run1', '/work/boards/board1?card=two'])
  })
  it('carries the partial snapshot warning through to the editable note and distinguishes omissions from empty sections', () => {
    const text = draft('#alerts', snapshot.at, 'https://local', groups, true, new Set(['alert/open', 'alert/new', 'task/one']))
    expect(text).toContain(limitNotice)
    expect(text).toContain('None selected.')
    expect(text).not.toMatch(/CPU|Lagging|Verify|@channel/)
    expect(text).toContain('＠channel Stay on this version. Contact ops@example.com.')
    expect(text).toContain('https://local/m/freeze')
    expect(text).toContain('https://local/work/boards/board1?card=two')
  })
})

it('replays real actions in the practice team and removes work once the run finishes', async () => {
  const me = id(10)
  const team = create({ me: { id: me, username: 'sam', displayName: 'Sam Hill' }, settings: null, live: false })
  const read = (ch: string) => team.handle('GET', '/channels/' + ch + '/shift', undefined, undefined) as Promise<Shift>
  const set = (userId: string | null) => team.handle('PUT', '/messages/' + SAID.alert + '/alert/owner', undefined, { userId })
  await set(me)
  await set(null)
  const s = await read(CHANNELS.alerts)
  expect(replay(s, SAID.alert).map((m) => m.detail)).toEqual(['Alert fired', 'Sam Hill took ownership', 'Sam Hill released the alert'])
  const before = await read(CHANNELS.incidents), decision = before.decisions[0]
  expect(before.work.length).toBeGreaterThan(0)
  await team.handle('PUT', '/messages/' + decision.messageId + '/mark', undefined, { kind: 'decision', ended: true })
  await team.handle('POST', '/runs/' + WORK.run + '/finish', undefined, undefined)
  const after = await read(CHANNELS.incidents)
  expect(after.work).toEqual([])
  expect(after.decisions[0]).toEqual({ ...decision, ended: expect.any(String) })
})
