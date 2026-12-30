// Idaten service worker. It keeps hashed files, which never change, and shows push notifications.
// It never stores index.html or anything under /api, so an old page cannot outlive an update and no message is kept on disk.
const CACHE = 'idaten-assets-1', KEEP = 240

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

// The buttons on a notification, where the browser has room for one. "Acknowledge" is a statement to the sender, so
// it is offered only on a notification that shows the words.
const ACTIONS = { read: [{ action: 'read', title: 'Mark read' }], ack: [{ action: 'ack', title: 'Acknowledge' }] }
const withAction = (o, act) => (Notification.maxActions > 0 && ACTIONS[act] ? { ...o, actions: ACTIONS[act] } : o)

self.addEventListener('push', (e) => e.waitUntil((async () => {
  let d = {}; try { d = e.data.json() } catch { /* an empty push still shows something */ }
  let title = d.title || 'Idaten', body = d.body || 'New message'; const id = d.messageId
  // Id-only pushes carry no words through the push service. This device asks its own server for them, with its own session.
  let words = title !== 'Idaten', burns = false
  if (id && title === 'Idaten') {
    const m = await get('/messages/' + encodeURIComponent(id))
    if (m) {
      const [u, c] = await Promise.all([get('/users/' + encodeURIComponent(m.userId)), get('/channels/' + encodeURIComponent(m.channelId))])
      const who = (m.props && m.props.overrideName) || (u && (u.displayName || u.username)); if (who) title = who + (c && c.name && c.teamId ? ' in ' + c.name : '')
      burns = !!(m.burned || m.burnSeconds); words = true
      const a = m.props && m.props.attachments && m.props.attachments[0] // alerts have no body, only this
      body = burns ? 'Sent a message that disappears after reading.' : text(m.body || (a && (a.title || a.text || a.fallback)) || '') || (m.files && m.files.length ? 'Sent a file.' : body)
    }
  }
  const act = !id ? '' : d.ask ? (words && !burns ? 'ack' : '') : 'read'
  const data = { url: id ? '/m/' + id : local(d.url || '/'), id, channelId: d.channelId, rootId: d.rootId, seq: d.seq, threadOnly: d.threadOnly, keep: d.keep, act }
  await self.registration.showNotification(title, withAction({ body, tag: id ? 'm-' + id : d.tag || 'idaten', icon: '/icon.svg', data }, act))
})()))

self.addEventListener('notificationclick', (e) => e.waitUntil(clicked(e.notification, e.action)))
async function clicked(n, action) {
  n.close(); const d = n.data || {}
  if (d.id && (action === 'read' || action === 'ack')) return act(n, d, action)
  const url = local(d.url || '/')
  const all = await self.clients.matchAll({ type: 'window', includeUncontrolled: true }); const w = all.find((x) => x.focused) || all.find((x) => x.visibilityState === 'visible') || all[0]
  if (!w) return self.clients.openWindow(url)
  try { await w.focus() } catch { /* the page still moves */ }
  w.postMessage({ type: 'open', url })
}
// The request is same-origin and carries the session cookie, so the server's cross-site check sees it for what it is.
// If it does not succeed the notification comes back and says so: nothing is lost in silence.
async function act(n, d, action) {
  const c = new AbortController(), t = setTimeout(() => c.abort(), 10000); let why = 'the server could not be reached'
  try {
    const r = await fetch('/api/v1/messages/' + encodeURIComponent(d.id) + '/' + action, { method: 'POST', credentials: 'same-origin', signal: c.signal })
    if (r.ok) return
    why = r.status === 401 ? 'you are signed out' : 'the server answered ' + r.status
  } catch { /* offline or too slow */ } finally { clearTimeout(t) }
  const body = d.body || n.body
  await self.registration.showNotification(n.title, withAction({ body: `Could not ${action === 'ack' ? 'acknowledge' : 'mark as read'}: ${why}.\n${body}`, tag: n.tag, icon: '/icon.svg', requireInteraction: true, data: { ...d, body } }, action))
}

self.addEventListener('pushsubscriptionchange', (e) => e.waitUntil((async () => {
  const s = await get('/public'); if (!s || !s.pushPublicKey) return
  const raw = atob(s.pushPublicKey.replace(/-/g, '+').replace(/_/g, '/')); const sub = await self.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: Uint8Array.from(raw, (c) => c.charCodeAt(0)) }); const j = sub.toJSON()
  await fetch('/api/v1/push', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ endpoint: j.endpoint, keys: j.keys }) })
})()))
