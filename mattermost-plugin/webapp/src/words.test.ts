import { expect, test } from 'vitest'
import { findKey, fromQuirk, overlaps, readCommand, slug, type Flow, type Pause } from './words'

const flow: Flow = { approvedStatuses: ['Approved'], ticketRole: '', approvedRole: '', channelId: 'c', version: 3, roles: [{ name: 'Lab manager', userIds: ['bob'] }], stages: [{ id: 'first', name: 'dev', environments: [], pauseName: 'PAUSE', pauseRole: '', upgradeRole: '', signoffs: [] }] }
test('QUIRK stages keep the marks and people this team already has', () => {
  const f = fromQuirk(JSON.stringify({ upgrades: { approved_statuses: ['Approved'], ticket_by: 'Overall lead', stages: [{ name: 'dev', environments: ['dev1', 'dev2'], pause_name: 'ASI', pause_by: 'Lab manager', upgrade_by: 'Kubernetes lead' }, { name: 'prod', environments: [] }] } }), flow)
  expect(f.stages.map((s) => [s.id, s.pauseName, s.environments.length])).toEqual([['first', 'ASI', 2], ['prod', 'PAUSE', 0]])
  expect(f.roles).toEqual(expect.arrayContaining([{ name: 'Lab manager', userIds: ['bob'] }, { name: 'Kubernetes lead', userIds: [] }])); expect(f.version).toBe(3); expect(f.channelId).toBe('c')
})
test('anything else is refused in words', () => { expect(() => fromQuirk('{', flow)).toThrow(/JSON/); expect(() => fromQuirk('{"upgrades":{"tracked_at":"dev"}}', flow)).toThrow(/stages/) })
test('pauses clash only on one stage, while both are on', () => {
  const p = (id: string, stageId: string, from: string, to: string | null, liftedAt: string | null = null): Pause => ({ id, stageId, from, to, liftedAt, text: id, userId: '', upgradeId: '' }); const now = +new Date('2027-01-01T00:00:00Z')
  const a = p('a', 'dev', '2027-01-02T00:00:00Z', null), all = [a, p('b', 'dev', '2027-01-05T00:00:00Z', '2027-01-06T00:00:00Z'), p('c', 'prod', '2027-01-05T00:00:00Z', null), p('d', 'dev', '2026-12-01T00:00:00Z', null, '2026-12-02T00:00:00Z')]
  expect(overlaps(a, all, now).map((x) => x.id)).toEqual(['b'])
})
test('ids are unique', () => expect(slug('Dev 1', ['dev-1'])).toBe('dev-1-2'))
test('the first ticket key in a post is found, bare or in a link', () => {
  expect(findKey('see OPS-120, then NET-4')).toBe('OPS-120')
  expect(findKey('https://jira.example.mil/browse/K8S_OPS-7?focus=1')).toBe('K8S_OPS-7')
  for (const t of ['nothing here', 'ops-120', 'OPS-0', 'CVE-2026-1234', 'FIPS-140 and SHA-256 in UTF-8', 'https://example.com/x/OPS-120']) expect(findKey(t)).toBe('')
})
test('only the bare commands stay in the panel', () => {
  expect(readCommand('/upgrade ')).toEqual({ tab: 'upgrades', ticket: '' })
  expect(readCommand('/ticket')).toEqual({ tab: 'tickets', ticket: '' })
  expect(readCommand('/ticket ops-120')).toEqual({ tab: 'tickets', ticket: 'OPS-120' })
  for (const m of ['/upgrade done GitLab', '/upgrade list', '/ticket hello', '/tickets', 'say /ticket']) expect(readCommand(m)).toBeNull()
})
