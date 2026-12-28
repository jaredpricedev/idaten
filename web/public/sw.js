// Muster service worker. It keeps hashed files, which never change, and shows push notifications.
// It never stores index.html or anything under /api, so an old page cannot outlive an update and no message is kept on disk.
const CACHE = 'muster-assets-1', KEEP = 240

self.addEventListener('install', () => self.skipWaiting()) // safe: nothing cached here depends on the version
self.addEventListener('activate', (e) => e.waitUntil((async () => { for (const k of await caches.keys()) if (k !== CACHE) await caches.delete(k); await self.clients.claim() })()))

self.addEventListener('fetch', (e) => {
  const u = new URL(e.request.url)
  if (e.request.method !== 'GET' || u.origin !== location.origin || !u.pathname.startsWith('/assets/') || e.request.headers.has('range')) return // the browser handles it as if we were not here
  e.respondWith((async () => {
    const c = await caches.open(CACHE); const hit = await c.match(e.request, { ignoreVary: true }); if (hit) return hit
    const r = await fetch(e.request)
    if (r.ok && r.type === 'basic' && !(r.headers.get('content-type') || '').includes('text/html')) e.waitUntil(c.put(e.request, r.clone()).then(() => trim(c)).catch(() => {}))
    return r
  })())
})
async function trim(c) { const k = await c.keys(); for (const r of k.slice(0, Math.max(0, k.length - KEEP))) await c.delete(r) }

const local = (u) => { try { const x = new URL(u, location.origin); return x.origin === location.origin ? x.pathname + x.search : '/' } catch { return '/' } }
const get = async (p) => { const c = new AbortController(), t = setTimeout(() => c.abort(), 6000); try { const r = await fetch('/api/v1' + p, { credentials: 'same-origin', cache: 'no-store', signal: c.signal }); return r.ok ? await r.json() : null } catch { return null } finally { clearTimeout(t) } }
const text = (s) => s.replace(/```[^\n]*\n?/g, ' ').replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/[*_~`#>]+/g, '').replace(/\s+/g, ' ').trim().slice(0, 200)

self.addEventListener('push', (e) => e.waitUntil((async () => {
  let d = {}; try { d = e.data.json() } catch { /* an empty push still shows something */ }
  let title = d.title || 'Muster', body = d.body || 'New message'; const id = d.messageId
  // Id-only pushes carry no words through the push service. This device asks its own server for them, with its own session.
  if (id && title === 'Muster') {
    const m = await get('/messages/' + encodeURIComponent(id))
    if (m) {
      const [u, c] = await Promise.all([get('/users/' + encodeURIComponent(m.userId)), get('/channels/' + encodeURIComponent(m.channelId))])
      const who = (m.props && m.props.overrideName) || (u && (u.displayName || u.username)); if (who) title = who + (c && c.name && c.teamId ? ' in ' + c.name : '')
      body = m.burned || m.burnSeconds ? 'Sent a message that disappears after reading.' : text(m.body || '') || (m.files && m.files.length ? 'Sent a file.' : body)
    }
  }
  await self.registration.showNotification(title, { body, tag: id ? 'm-' + id : d.tag || 'muster', icon: '/icon.svg', data: { url: id ? '/m/' + id : local(d.url || '/') } })
})()))

self.addEventListener('notificationclick', (e) => {
  e.notification.close(); const url = local((e.notification.data && e.notification.data.url) || '/')
  e.waitUntil((async () => {
    const all = await self.clients.matchAll({ type: 'window', includeUncontrolled: true }); const w = all.find((x) => x.focused) || all.find((x) => x.visibilityState === 'visible') || all[0]
    if (!w) return self.clients.openWindow(url)
    try { await w.focus() } catch { /* the page still moves */ }
    w.postMessage({ type: 'open', url })
  })())
})

self.addEventListener('pushsubscriptionchange', (e) => e.waitUntil((async () => {
  const s = await get('/public'); if (!s || !s.pushPublicKey) return
  const raw = atob(s.pushPublicKey.replace(/-/g, '+').replace(/_/g, '/')); const sub = await self.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: Uint8Array.from(raw, (c) => c.charCodeAt(0)) }); const j = sub.toJSON()
  await fetch('/api/v1/push', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ endpoint: j.endpoint, keys: j.keys }) })
})()))
