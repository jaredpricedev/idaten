/** The next weekday at 09:00 in the recipient's zone. Work in local calendar
 * days first, then ask Intl for the offset on that date (it can change on Sunday). */
export function nextMorning(timeZone: string, now = new Date()): Date | null {
  if (!timeZone) return null
  try {
    const format = new Intl.DateTimeFormat('en-GB', { timeZone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric' })
    const wall = (instant: number) => {
      const p = Object.fromEntries(format.formatToParts(instant).map((v) => [v.type, Number(v.value)]))
      return Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute)
    }
    const localNow = wall(+now)
    const day = new Date(localNow)
    day.setUTCHours(9, 0, 0, 0)
    for (let n = 0; n < 7; n++, day.setUTCDate(day.getUTCDate() + 1)) {
      if (+day <= localNow || day.getUTCDay() === 0 || day.getUTCDay() === 6) continue
      let instant = +day
      for (let i = 0; i < 3; i++) {
        const diff = +day - wall(instant)
        if (!diff && instant > +now) return new Date(instant)
        instant += diff
      }
      // Skip a local date that doesn't exist (e.g. a time zone moves across the date line).
    }
  } catch { /* The profile may contain a zone this browser doesn't know. */ }
  return null
}
