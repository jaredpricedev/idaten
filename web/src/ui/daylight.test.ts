import { describe, expect, it } from 'vitest'
import { daylight } from './daylight'

describe('Ultra local skies', () => {
  it('shows sunrise and sunset on opposite sides of the equinox day', () => {
    const morning = daylight(new Date('2026-03-20T06:10Z'), 'UTC')
    const evening = daylight(new Date('2026-03-20T18:05Z'), 'UTC')
    expect(morning.twilight).toBeGreaterThan(.85)
    expect(evening.twilight).toBeGreaterThan(.85)
    expect(morning.rising).toBe(true)
    expect(evening.rising).toBe(false)
  })
  it('follows the chosen time zone even across a date boundary', () => {
    const noon = new Date('2026-06-15T02:00Z')
    expect(daylight(noon, 'Asia/Tokyo').daylight).toBe(1)
    expect(daylight(noon, 'America/New_York').daylight).toBe(0)
    expect(daylight(noon, 'Etc/GMT-10').daylight).toBe(1)
    expect(daylight(noon, 'Asia/Kolkata')).toEqual(daylight(noon, 'Asia/Calcutta'))
  })
  it('handles polar day and night without nonexistent rise or set times', () => {
    expect(daylight(new Date('2026-06-21T00:00Z'), 'Arctic/Longyearbyen').daylight).toBe(1)
    expect(daylight(new Date('2026-12-21T12:00Z'), 'Arctic/Longyearbyen').daylight).toBe(0)
  })
})
