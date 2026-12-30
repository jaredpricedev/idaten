import { describe, expect, it } from 'vitest'
import type { RunningEvent, RunningVersion } from '@/api/types'
import { column, environments, historyText, matches, messageId, newer, readFilters, rows, spread, writeFilters } from './running'
import { isOld } from './upgrades'

const r = (environment: string, app: string, more: Partial<RunningVersion> = {}): RunningVersion => ({ environment, app, versions: ['1.0.0'], digests: [], state: 'unknown', stateSince: null, healthySince: null, changedAt: '2026-01-01T00:00:00Z', ownerId: null, decisionId: null, reportedAt: '2026-01-01T00:00:00Z', reporterId: null, ...more })
const none = { owner: '', state: '' as const, q: '', differ: false }

describe('what runs where', () => {
  it('orders environments by the stages, then by name', () => {
    const items = ['prod', 'lab10', 'dev2', 'lab2', 'dev1'].map((e) => r(e, 'a'))
    const got = environments(items, [{ name: 'dev', environments: ['dev1', 'dev2', 'dev3'] }, { name: 'prod', environments: ['prod'] }])
    expect(got.map((e) => e.name)).toEqual(['dev1', 'dev2', 'prod', 'lab2', 'lab10'])
    expect(got[0].stage).toBe('dev')
  })
  it('compares versions by their numbers', () => {
    expect(newer('v18.10.0', '18.9.3')).toBeGreaterThan(0)
    expect(newer('18.5.0', '18.5.0-rc.1')).toBeGreaterThan(0)
    expect(newer('1.2', '1.2.0')).toBe(0)
  })
  it('says which environments are behind, and where one tag is two images', () => {
    const s = spread([r('dev', 'a', { versions: ['18.5.0'], digests: ['x'] }), r('test', 'a', { versions: ['18.5.0'], digests: ['y'] }), r('prod', 'a', { versions: ['18.2.0'] })])
    expect([...s.behind]).toEqual(['prod'])
    expect([...s.images].sort()).toEqual(['dev', 'test'])
    expect(s.versions).toBe(2)
    // Where a rollout is over is not behind the one where it still runs.
    const roll = spread([r('dev1', 'a', { versions: ['2.0'] }), r('dev2', 'a', { versions: ['1.0', '2.0'] }), r('prod', 'a', { versions: ['1.0'] })])
    expect([[...roll.behind], roll.versions]).toEqual([['dev2', 'prod'], 2])
    // Of three with one tag, the odd image is the one that is marked.
    expect([...spread(['a', 'b', 'c'].map((e) => r(e, 'x', { digests: [e === 'c' ? 'y' : 'x'] }))).images]).toEqual(['c'])
    expect(spread([r('dev', 'a'), r('prod', 'a', { digests: ['y'] })]).images.size).toBe(0)
  })
  it('filters by owner, state and words, and keeps the other environments of a matching app', () => {
    const items = [r('dev', 'GitLab', { ownerId: 'me', state: 'failing' }), r('prod', 'GitLab', { ownerId: 'bob' }), r('dev', 'Vault')]
    const name = (id: string | null) => (id === 'bob' ? 'Bob Reyes' : '')
    expect(rows(items, { ...none, owner: 'me' }, 'me', name).map((x) => [x.app, [...x.hit], x.cells.size])).toEqual([['GitLab', ['dev'], 2]])
    expect(rows(items, { ...none, owner: 'none' }, 'me', name).map((x) => x.app)).toEqual(['Vault'])
    expect(rows(items, { ...none, state: 'failing', q: 'vault' }, 'me', name)).toEqual([])
    expect(matches(items[1], { ...none, q: 'reyes' }, 'me', name('bob'))).toBe(true)
    expect(rows(items, { ...none, differ: true }, 'me', name)).toEqual([])
  })
  it('keeps the filters in the address beside the team', () => {
    const s = writeFilters('team=t1&state=bogus', { owner: 'me', state: 'failing', q: 'git lab', differ: true })
    expect(s).toBe('?team=t1&state=failing&owner=me&q=git+lab&differ=1')
    expect(readFilters(s)).toEqual({ owner: 'me', state: 'failing', q: 'git lab', differ: true })
    expect(readFilters('state=bogus').state).toBe('')
    expect(writeFilters('owner=me', none)).toBe('')
  })
  it('writes history as sentences', () => {
    const e = (more: Partial<RunningEvent>): RunningEvent => ({ id: 1, at: '', what: 'version', versions: ['2.0'], digests: [], state: 'unknown', ownerId: null, decisionId: null, userId: 'a', ...more })
    const name = (id: string | null) => ({ a: 'Alice', b: 'Bob' })[id ?? ''] ?? 'Unknown'
    expect(historyText(e({ state: 'healthy' }), e({ versions: ['1.0'] }), name)).toBe('Alice reported version 2.0, healthy')
    expect(historyText(e({}), e({}), name)).toBe('Alice reported a new image of 2.0')
    expect(historyText(e({ what: 'owner', ownerId: 'a' }), undefined, name)).toBe('Alice took it')
    expect(historyText(e({ what: 'owner', ownerId: 'b' }), undefined, name)).toBe('Alice handed it to Bob')
    expect(historyText(e({ what: 'owner' }), undefined, name)).toBe('Alice left it with no owner')
  })
  it('reads the id of a message from its address', () => {
    const id = '01a2c04d-63e7-7310-9cd1-0c3250dc002f'
    for (const t of [id, `https://idaten.test/m/${id}`, `https://idaten.test/c/${id.replace('01', '02')}?m=${id}`, ` /m/${id.toUpperCase()} `]) expect(messageId(t)).toBe(id)
    for (const t of ['', 'hello', `https://idaten.test/c/${id}`, id.slice(1)]) expect(messageId(t)).toBeNull()
  })
  it('fits a whole number of columns beside the names when not all fit', () => {
    expect(column(1100, 5)).toBe(0)
    for (const room of [500, 649, 860]) { const c = column(room, 5); expect(c).toBeGreaterThanOrEqual(158); expect((room - 164) % c).toBeLessThan(5) }
  })
  it('calls a report old after a day', () => {
    const at = Date.parse('2026-01-01T00:00:00Z')
    expect(isOld(r('a', 'b'), at + 23 * 36e5)).toBe(false)
    expect(isOld(r('a', 'b'), at + 25 * 36e5)).toBe(true)
  })
})
