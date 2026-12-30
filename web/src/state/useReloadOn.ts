import { useEffect, useRef } from 'react'
import { on } from './socket'

/** Reload when any of these events arrive (several in a burst count once). */
export function useReloadOn(types: string[], reload: () => unknown, match?: (d: any) => boolean) {
  const f = useRef({ reload, match }); f.current = { reload, match }
  useEffect(() => {
    let t = 0
    const go = (d: any) => { if (f.current.match && !f.current.match(d)) return; clearTimeout(t); t = window.setTimeout(() => void f.current.reload(), 250) }
    const off = [...types.map((x) => on(x, go)), on('hello', (d: { resumed: boolean }) => { if (!d.resumed) void f.current.reload() })]
    return () => { clearTimeout(t); off.forEach((u) => u()) }
  }, [types.join()]) // eslint-disable-line react-hooks/exhaustive-deps
}
