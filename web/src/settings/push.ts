// Notifications while Muster is closed, for this browser only.
import { useCallback, useEffect, useState } from 'react'
import { api } from '@/api/client'
import { get, useStore } from '@/state/store'

const bytesOf = (b64: string) => { const s = atob(b64.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(b64.length / 4) * 4, '=')); return Uint8Array.from(s, (c) => c.charCodeAt(0)) }
const supported = () => 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window
const worker = async () => { const r = (await navigator.serviceWorker.getRegistration()) ?? (await navigator.serviceWorker.register('/sw.js')); return r.active ? r : navigator.serviceWorker.ready }
export async function enablePush() {
  if ((await Notification.requestPermission()) !== 'granted') throw new Error('The browser is blocking notifications for this site. Allow them in the site settings beside the address, then try again.')
  const key = bytesOf(get().settings!.pushPublicKey); const reg = await worker(); let sub = await reg.pushManager.getSubscription()
  // A subscription made for another server key can never be used again.
  const old = sub?.options.applicationServerKey; if (sub && old && String(new Uint8Array(old)) !== String(key)) { await sub.unsubscribe(); sub = null }
  try { sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key }) } catch { throw new Error('This browser could not reach its push service. On a closed network, browser push does not work; keep Muster open or use email.') }
  const j = sub.toJSON(); await api.post('/push', { endpoint: j.endpoint, keys: { p256dh: j.keys!.p256dh, auth: j.keys!.auth } })
}
export async function disablePush() { const sub = await (await navigator.serviceWorker.getRegistration())?.pushManager.getSubscription(); if (!sub) return; await api.del('/push', { endpoint: sub.endpoint }).catch(() => {}); await sub.unsubscribe() }
export type PushState = 'checking' | 'unsupported' | 'no-server' | 'blocked' | 'off' | 'on'
export function usePush(): [PushState, () => void] {
  const key = useStore((s) => s.settings?.pushPublicKey); const [st, set] = useState<PushState>('checking')
  const check = useCallback(async () => { if (!supported()) return set('unsupported'); if (!key) return set('no-server'); if (Notification.permission === 'denied') return set('blocked'); const sub = await (await navigator.serviceWorker.getRegistration())?.pushManager.getSubscription(); set(sub && Notification.permission === 'granted' ? 'on' : 'off') }, [key])
  useEffect(() => void check().catch(() => set('off')), [check]); return [st, () => void check()]
}
