import { zoneCentres } from './zoneCentres'

const rad = Math.PI / 180
const clamp = (n: number) => Math.min(1, Math.max(0, n))

/** Approximate solar elevation at a time zone's reference city. A decorative
 * clock, never a request for the user's location. Use the current UTC offset
 * on the equator for fixed-offset zones and unsupported city names. */
export function daylight(instant: Date, zone: string) {
  const fixed = /^Etc\/GMT([+-]\d+)$/.exec(zone)
  const fallback = fixed ? -Number(fixed[1]) * 15 : /^(?:Etc\/)?(?:UTC|GMT)$/.test(zone) ? 0 : -instant.getTimezoneOffset() / 4
  const [latitude, longitude] = Object.hasOwn(zoneCentres, zone) ? zoneCentres[zone] : [0, fallback]
  const year = instant.getUTCFullYear()
  const hour = instant.getUTCHours() + instant.getUTCMinutes() / 60
  // Fractional year and the first harmonics of the equation of time.
  const start = Date.UTC(year, 0, 1)
  const g = 2 * Math.PI * (+instant - start - 43200000) / (Date.UTC(year + 1, 0, 1) - start)
  const offset = 229.18 * (.000075 + .001868 * Math.cos(g) - .032077 * Math.sin(g) - .014615 * Math.cos(2 * g) - .040849 * Math.sin(2 * g))
  const decl = .006918 - .399912 * Math.cos(g) + .070257 * Math.sin(g) - .006758 * Math.cos(2 * g) + .000907 * Math.sin(2 * g) - .002697 * Math.cos(3 * g) + .00148 * Math.sin(3 * g)
  const angle = ((hour - 12) * 15 + longitude + offset / 4) * rad
  const lat = latitude * rad
  const altitude = Math.asin(Math.sin(lat) * Math.sin(decl) + Math.cos(lat) * Math.cos(decl) * Math.cos(angle)) / rad
  return { daylight: clamp((altitude + 8) / 18), twilight: clamp(1 - Math.abs(altitude - 1) / 12), rising: Math.sin(angle) < 0 }
}
