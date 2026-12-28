// Small building blocks for screens that load something.
import { useCallback, useEffect, useRef, useState, type DependencyList, type ReactNode } from 'react'
import { Button, Empty, Skeleton, toast } from '@/ui'

export const fail = (e: unknown) => { if ((e as Error)?.name !== 'AbortError') toast((e as Error)?.message || 'Something went wrong. Try again.', { error: true }) }

export interface Loaded<T> { data?: T; error?: string; reload: () => void; setData: (f: T | ((d: T | undefined) => T | undefined)) => void }
export function useLoad<T>(f: (signal: AbortSignal) => Promise<T>, deps: DependencyList): Loaded<T> {
  const [st, setSt] = useState<{ data?: T; error?: string }>({}); const [n, setN] = useState(0); const seen = useRef(deps)
  useEffect(() => {
    const c = new AbortController(); if (seen.current !== deps && deps.some((d, i) => d !== seen.current[i])) setSt({}); seen.current = deps
    f(c.signal).then((data) => !c.signal.aborted && setSt({ data })).catch((e) => !c.signal.aborted && setSt((s) => ({ ...s, error: (e as Error).message })))
    return () => c.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, n])
  const reload = useCallback(() => setN((x) => x + 1), [])
  const setData = useCallback((v: T | ((d: T | undefined) => T | undefined)) => setSt((s) => ({ ...s, data: typeof v === 'function' ? (v as (d: T | undefined) => T | undefined)(s.data) : v })), [])
  return { ...st, reload, setData }
}
/** Nothing for 150 ms, then a skeleton: quick loads do not flicker. */
export function Wait({ lines }: { lines?: number }) { const [on, set] = useState(false); useEffect(() => { const t = setTimeout(() => set(true), 150); return () => clearTimeout(t) }, []); return on ? <Skeleton lines={lines} /> : null }
export function Failed({ error, retry }: { error: string; retry: () => void }) { return <Empty title="This did not load" action={<Button onClick={retry}>Try again</Button>}>{error}</Empty> }
/** Renders data once it is there, a skeleton before, or an error with a retry. */
export function Load<T>({ from, children, lines }: { from: Loaded<T>; children: (d: T) => ReactNode; lines?: number }) { return from.data !== undefined ? <>{children(from.data)}</> : from.error ? <Failed error={from.error} retry={from.reload} /> : <Wait lines={lines} /> }

export function useDebounced<T>(v: T, ms: number) { const [d, set] = useState(v); useEffect(() => { const t = setTimeout(() => set(v), ms); return () => clearTimeout(t) }, [v, ms]); return d }
export function useMedia(q: string) { const [m, set] = useState(() => matchMedia(q).matches); useEffect(() => { const l = matchMedia(q); const f = () => set(l.matches); f(); l.addEventListener('change', f); return () => l.removeEventListener('change', f) }, [q]); return m }
export const PHONE = '(max-width: 760px)'
export const isPhone = () => matchMedia(PHONE).matches
/** True when a key press belongs to a text field, a menu or a dialog rather than to the screen behind it. */
export function typing(e: KeyboardEvent) { const t = e.target as HTMLElement | null; return !!t?.closest?.('input, textarea, select, [contenteditable="true"], [role="menu"], [role="dialog"], [role="listbox"]') || !!document.querySelector('[role="dialog"]') }
