// Show me around and the walkthroughs: what is on. The rest is loaded when it is first used.
import { create } from 'zustand'
import { enter, inPractice, next, practice } from '@/practice/on'
import { get } from '@/state/store'

export type Tab = 'here' | 'walks'
export const useGuide = create<{ on: boolean; tab: Tab; seen: ReadonlySet<string>; example: string | null /* the screen that is filled with made-up entries */ }>(() => ({ on: !!practice?.around, tab: 'here', seen: new Set(), example: null }))
export const showAround = () => useGuide.setState({ on: true, tab: 'here' })
export const showWalks = () => useGuide.setState({ on: true, tab: 'walks' })
export const endGuide = () => useGuide.setState({ on: false, example: null })

/** Into the practice space, or to its start again, on a page of it. */
function practise(path: string, walk: string | null, around = false) {
  if (inPractice) return next({ walk, around }, path)
  const s = get(), { username, displayName, title, timezone, prefs } = s.me!
  enter({ me: { username, displayName, title, timezone, prefs: { theme: prefs.theme, density: prefs.density, landscapes: prefs.landscapes, ultra: prefs.ultra, ultraPaused: prefs.ultraPaused, undoSendSeconds: prefs.undoSendSeconds, clock24: prefs.clock24, enterSends: prefs.enterSends } }, settings: s.settings, back: location.pathname + location.search, walk, around }, path)
}
/** Every walkthrough begins with the made-up team as it was. */
export const startWalk = (w: { id: string; start: string }) => practise(w.start, w.id)
export const tryOut = (path: string) => practise(path, null, true)

const KEY = 'idaten.walked'
export const walked = (): string[] => { try { return JSON.parse(localStorage.getItem(KEY) ?? '[]') } catch { return [] } }
export const setWalked = (id: string) => { try { localStorage.setItem(KEY, JSON.stringify([...new Set([...walked(), id])])) } catch { /* private window */ } }
