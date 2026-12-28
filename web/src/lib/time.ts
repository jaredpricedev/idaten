import { get } from '@/state/store'
const h12 = () => !get().me?.prefs.clock24
// Making a formatter costs far more than using one, and a long channel shows thousands of times.
const made = new Map<string, Intl.DateTimeFormat>()
const fmt = (o: Intl.DateTimeFormatOptions) => { const k = JSON.stringify(o); let f = made.get(k); if (!f) made.set(k, (f = new Intl.DateTimeFormat([], o))); return f }
export const clock = (t: string | Date) => fmt({ hour: 'numeric', minute: '2-digit', hour12: h12() }).format(new Date(t))
const day0 = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
export const daysAgo = (t: string | Date) => Math.round((day0(new Date()) - day0(new Date(t))) / 864e5)
export function dayName(t: string | Date) { const n = daysAgo(t), d = new Date(t); return n === 0 ? 'Today' : n === 1 ? 'Yesterday' : n === -1 ? 'Tomorrow' : fmt({ weekday: 'long', month: 'long', day: 'numeric', year: d.getFullYear() === new Date().getFullYear() ? undefined : 'numeric' }).format(d) }
/** Short stamp for lists: time today, weekday this week, date before that. */
export function stamp(t: string | Date) { const n = daysAgo(t), d = new Date(t); return n === 0 ? clock(d) : n > 0 && n < 7 ? fmt({ weekday: 'short' }).format(d) : fmt({ month: 'short', day: 'numeric', year: d.getFullYear() === new Date().getFullYear() ? undefined : 'numeric' }).format(d) }
export const full = (t: string | Date) => fmt({ dateStyle: 'full', timeStyle: 'long', hour12: h12() }).format(new Date(t))
export function ago(t: string | Date) { const s = (Date.now() - +new Date(t)) / 1000; const a = Math.abs(s); const v = a < 60 ? 'just now' : a < 3600 ? `${Math.round(a / 60)} min` : a < 86400 ? `${Math.round(a / 3600)} h` : `${Math.round(a / 86400)} d`; return v === 'just now' ? v : s > 0 ? v + ' ago' : 'in ' + v }
/** Day and time for reading: "Yesterday at 14:30". */
export const dayTime = (t: string | Date) => `${dayName(t)} at ${clock(t)}`
