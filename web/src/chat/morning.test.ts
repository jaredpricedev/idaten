import { expect, it } from 'vitest'
import { nextMorning } from './morning'

it.each([
  ['Europe/London', '2026-04-06T07:40:00Z', '2026-04-06T08:00:00Z'],
  ['America/New_York', '2026-03-06T14:00:00Z', '2026-03-09T13:00:00Z'],
  ['America/New_York', '2026-10-31T01:00:00Z', '2026-11-02T14:00:00Z'],
  ['Asia/Kathmandu', '2026-05-20T00:00:00Z', '2026-05-20T03:15:00Z'],
  ['Pacific/Auckland', '2026-04-05T17:00:00Z', '2026-04-05T21:00:00Z'],
  ['Pacific/Honolulu', '2026-04-07T01:00:00Z', '2026-04-07T19:00:00Z'],
])('schedules the next work morning in %s from %s', (zone, start, expected) => {
  expect(nextMorning(zone, new Date(start))).toEqual(new Date(expected))
})

it('omits the shortcut for missing or unknown zones', () => {
  expect(nextMorning('')).toBeNull()
  expect(nextMorning('Moon/Sea')).toBeNull()
})
