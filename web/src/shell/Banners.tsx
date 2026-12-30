import { reload } from '@/lib/host'
import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { api } from '@/api/client'
import type { PublicSettings } from '@/api/types'
import { useStore, set } from '@/state/store'
import { on } from '@/state/socket'
import { recover } from './recover'

/** Marking bars at the top and bottom edge of the window, above everything, including dialogs. */
export function Marked({ children }: { children: ReactNode }) {
  const c = useStore((s) => s.settings?.classification); const m = c?.enabled ? c.markings.find((x) => x.key === c.system) : undefined
  useEffect(() => { document.documentElement.toggleAttribute('data-marked', !!m) }, [m])
  // The colours are policy, set by an administrator, so they are used exactly and do not follow the theme.
  const style: CSSProperties | undefined = m && { background: m.background, color: m.color }
  return <div className="sh-window">{m && <div className="sh-marking" style={style} role="region" aria-label="System marking">{m.label}</div>}<div className="sh-window-in">{children}</div>{m && <div className="sh-marking" style={style} aria-hidden>{m.label}</div>}</div>
}

let first = ''
const CLOSED = 'idaten.banner'
const refresh = async () => { try { set({ settings: await api.get<PublicSettings>('/public') }) } catch { /* next hello tries again */ } }
export function Banners() {
  const b = useStore((s) => s.settings?.banner), version = useStore((s) => s.settings?.version ?? '')
  const [closed, setClosed] = useState(() => localStorage.getItem(CLOSED) ?? ''); const [stale, setStale] = useState(false); const [later, setLater] = useState('')
  if (!first) first = version
  // The version can only change when a server is replaced, which always drops the socket.
  useEffect(() => { let n = 0; const off = on('hello', () => { if (n++ || useStore.getState().settings?.version !== first) void refresh() }); const missing = () => { if (!recover()) setStale(true) }; addEventListener('vite:preloadError', missing); return () => { off(); removeEventListener('vite:preloadError', missing) } }, [])
  const show = b?.enabled && b.text.trim() && !(b.dismissible && closed === b.text); const fresh = stale || (version !== first && later !== version)
  if (!show && !fresh) return null
  return <div className="sh-banners">
    {show && <div className={'sh-banner ' + b.tone} role={b.tone === 'critical' ? 'alert' : 'status'}><span>{b.text}</span>{b.dismissible && <button className="icon-btn sm" aria-label="Dismiss this notice" onClick={() => { localStorage.setItem(CLOSED, b.text); setClosed(b.text) }}><X size={16} /></button>}</div>}
    {fresh && <div className="sh-banner new" role="status"><span>A new version is ready. Drafts are kept.</span><button className="sh-banner-act" onClick={() => reload()}>Reload</button>{!stale && <button className="icon-btn sm" aria-label="Not now" onClick={() => setLater(version)}><X size={16} /></button>}</div>}
  </div>
}
