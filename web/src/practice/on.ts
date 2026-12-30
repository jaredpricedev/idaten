// The practice space: the same interface over a team that is made up. While it is on, nothing is asked of the server and
// nothing is sent to it; `server.ts` answers in its place, in this tab only. A reload is what turns it on and off, so
// that nothing of one side is left in the other.
import { visit } from '@/lib/host'
import type { Me, PublicSettings } from '@/api/types'

export interface Entry { me: Pick<Me, 'username' | 'displayName' | 'title' | 'timezone' | 'prefs'>; settings: PublicSettings | null; back: string; walk: string | null; around?: boolean }
const KEY = 'idaten.practice'
const read = (): Entry | null => { try { return JSON.parse(sessionStorage.getItem(KEY) ?? 'null') } catch { return null } }
export const practice: Entry | null = typeof sessionStorage === 'undefined' ? null : read()
export const inPractice = !!practice

/** Every id that is made up starts like this. Real ones never do: they start with the time. */
export const MADE_UP = '00000000-0000-7000-8000-'
export const isMadeUp = (id: string | null | undefined) => !!id?.startsWith(MADE_UP)

export function enter(e: Entry, path: string) { sessionStorage.setItem(KEY, JSON.stringify(e)); visit(path) }
export function leave() { const back = read()?.back || '/'; sessionStorage.removeItem(KEY); visit(back) }
/** What the entry says from the next reload on, such as the walkthrough that starts then. */
export function next(p: Partial<Entry>, path: string) { const e = read(); if (e) enter({ ...e, ...p }, path) }

type Query = Record<string, string | number | boolean | null | undefined>
export type Answer = (method: string, path: string, q: Query | undefined, body: unknown) => Promise<unknown> | undefined
let examples: Answer | null = null
/** "Show me around" fills empty screens with examples; while it does, it answers for them here. */
export const setExamples = (f: Answer | null) => { examples = f }
let server: Promise<{ handle: (method: string, path: string, q: Query | undefined, body: unknown) => Promise<unknown> }> | null = null
/** An answer that does not come from the server, or undefined where the server is asked as usual. */
export const answer: Answer = (method, path, q, body) => {
  if (!practice) return examples?.(method, path, q, body)
  server ??= import('./server').then((m) => m.create({ me: practice.me, settings: practice.settings, live: true }))
  return server.then((s) => s.handle(method, path, q, body))
}
