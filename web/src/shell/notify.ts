// Desktop notifications, sound, and the count in the tab title and icon.
import { navigate } from 'wouter/use-browser-location'
import { api } from '@/api/client'
import type { FocusProfile, ID, Message, User } from '@/api/types'
import { addUsers, channelTitle, displayName, get, useStore } from '@/state/store'
import { usePanel } from '@/state/panel'
import { on } from '@/state/socket'
import { plain } from '@/catchup/text'
import { inPractice } from '@/practice/on'

export const canNotify = () => 'Notification' in window && Notification.permission === 'granted'
/** Quiet hours in the person's own clock; a range may cross midnight and then belongs to the day it starts on. */
export function isQuiet(q: { enabled: boolean; from: string; to: string; days: number[] } | undefined, now = new Date()): boolean {
  if (!q?.enabled || !q.from || !q.to || q.from === q.to) return false
  const min = (s: string) => { const [h, m] = s.split(':').map(Number); return h * 60 + (m || 0) }; const t = now.getHours() * 60 + now.getMinutes(), a = min(q.from), b = min(q.to), day = now.getDay()
  const on = (d: number) => !q.days?.length || q.days.includes((d + 7) % 7)
  return a < b ? on(day) && t >= a && t < b : (t >= a && on(day)) || (t < b && on(day - 1))
}
const looking = (channelId: ID, rootId: ID | null) => { if (document.hidden || !document.hasFocus()) return false; const p = usePanel.getState().panel; return rootId ? p?.kind === 'thread' && p.rootId === rootId : get().viewing === channelId }

/** One tab speaks for all. A tab that already shows the message answers first and stays silent. */
async function claim(id: string, silent: boolean): Promise<boolean> {
  if (!navigator.locks) return !silent
  if (!silent) await new Promise((r) => setTimeout(r, 200 + Math.random() * 80))
  return new Promise((ok) => { void navigator.locks.request('idaten-notify-' + id, { ifAvailable: true }, async (l) => { ok(!!l && !silent); if (l) await new Promise((r) => setTimeout(r, 4000)) }) })
}

let audio: AudioContext | null = null
export function chime() {
  try {
    audio ??= new AudioContext(); const t = audio.currentTime
    for (const [f, at] of [[660, 0], [880, 0.09]]) { const o = audio.createOscillator(), g = audio.createGain(); o.frequency.value = f; g.gain.setValueAtTime(0, t + at); g.gain.linearRampToValueAtTime(0.09, t + at + 0.012); g.gain.exponentialRampToValueAtTime(0.0001, t + at + 0.22); o.connect(g).connect(audio.destination); o.start(t + at); o.stop(t + at + 0.24) }
  } catch { /* no audio device */ }
}

export function openMessage(id: ID) { window.focus(); if (location.pathname !== '/m/' + id) navigate('/m/' + id) }
/** What a notification on screen is about, so that it can be acted on and closed. Ids only. */
export interface About { id: ID; channelId: ID; rootId: ID | null; seq: number; threadOnly: boolean; keep?: boolean }
type Act = 'read' | 'ack' | ''
/** Has this much been read? A reply that is only in its thread is read with the thread, not the channel. */
export function covered(d: Partial<About> | null | undefined, read: { channelId?: ID; rootId?: ID; seq: number }): boolean {
  if (!d || d.keep || d.seq === undefined || d.seq > read.seq) return false
  return read.rootId ? d.rootId === read.rootId || d.id === read.rootId : d.channelId === read.channelId && !d.threadOnly
}
/** The button a notification gets. An owed acknowledgement is never cleared by "Mark read"; where "Acknowledge" would
 * be pressed without having seen the words, there is no button. */
export function actionFor(m: Pick<Message, 'ackRequested' | 'userId' | 'acks' | 'burned' | 'burnSeconds'>, reason: string, me: ID): Act {
  if (!m.ackRequested || m.userId === me || m.acks.some((a) => a.userId === me) || ['all', 'thread', 'keyword'].includes(reason)) return 'read'
  return m.burned || m.burnSeconds ? '' : 'ack'
}
const about = (m: Message): About => ({ id: m.id, channelId: m.channelId, rootId: m.rootId, seq: m.seq, threadOnly: !!m.rootId && !m.props?.broadcast })
const registration = async () => navigator.serviceWorker?.getRegistration().catch(() => undefined)
async function closeRead(read: { channelId?: ID; rootId?: ID; seq: number }) {
  for (const n of (await (await registration())?.getNotifications?.()) ?? []) if (covered(n.data, read)) n.close()
}
async function show(title: string, body: string, tag: string, open: () => void, data: About & { url: string }, act: Act, stay: boolean) {
  const o: NotificationOptions = { body, tag, icon: '/icon.svg', data: { ...data, act }, silent: true, requireInteraction: stay }
  const sw = await registration()
  // Only a notification shown by the service worker can carry a button.
  const max = (window.Notification as unknown as { maxActions?: number })?.maxActions ?? 0
  if (sw?.active) return void sw.showNotification(title, act && max > 0 ? ({ ...o, actions: [{ action: act, title: act === 'ack' ? 'Acknowledge' : 'Mark read' }] } as NotificationOptions) : o)
  try { const n = new Notification(title, o); n.onclick = () => { n.close(); window.focus(); open() } } catch { /* some mobile browsers only allow the service worker */ }
}

type Notice = Pick<Message, 'priority' | 'persistent' | 'ackRequested' | 'props'>
const urgent = (m: Notice) => m.priority === 'urgent' || m.persistent || m.props?.alert?.state === 'firing'
// Deep Work filters existing alerts. On Call can additionally surface channel traffic that was not directed at me.
export const acceptsNotification = (profile: FocusProfile | undefined, m: Notice) => profile !== 'deep' || urgent(m) || m.ackRequested
export const extraOnCall = (profile: FocusProfile | undefined, m: Notice, muted: boolean) => profile === 'on-call' && !muted && urgent(m)
export function confirmationTone() {
  const me = get().me, p = me?.prefs
  if (p?.ultra && p.ultraSounds && !p.incidentMode && p.focusProfile !== 'deep' && me?.presence !== 'dnd' && !isQuiet(p.quietHours) && !document.hidden) chime()
}
async function announce(m: Message, reason: string) {
  if (inPractice) return
  const s = get(), me = s.me, c = s.channels[m.channelId]; if (!me || m.userId === me.id) return
  const p = me.prefs; const pressing = m.priority === 'urgent' || m.persistent
  if (!acceptsNotification(p.focusProfile, m)) return
  if (!(await claim(m.id, looking(m.channelId, m.rootId)))) return
  if (c?.muted && !pressing) return
  if (c?.notify === 'none' || (p.notifyDesktop ?? 'mentions') === 'none' || me.presence === 'dnd' || isQuiet(p.quietHours)) return
  if (p.sound) chime()
  if (!canNotify()) return
  let u: User | undefined = s.users[m.userId]; if (!u) try { u = await api.get<User>('/users/' + m.userId); addUsers([u]) } catch { /* named below */ }
  const who = m.props?.overrideName || displayName(u); const where = !c || c.kind === 'dm' ? '' : channelTitle(c)
  await show(where ? `${who} in ${where}` : who, m.burned ? 'Sent a message that disappears after reading.' : plain(m).slice(0, 220) || (reason === 'reminder' ? 'Reminder' : 'Sent a file.'), 'm-' + m.id, () => openMessage(m.id), { ...about(m), url: '/m/' + m.id }, actionFor(m, reason, me.id), m.persistent)
}

let icon: HTMLImageElement | null = null, drawn = -1
function badge(n: number) {
  if (n === drawn) return; drawn = n
  const nav = navigator as Navigator & { setAppBadge?: (n: number) => Promise<void>; clearAppBadge?: () => Promise<void> }; void (n ? nav.setAppBadge?.(n) : nav.clearAppBadge?.())?.catch(() => {})
  const link = document.querySelector<HTMLLinkElement>('link[rel="icon"]'); if (!link) return
  if (!n) { link.type = 'image/svg+xml'; link.href = '/icon.svg'; return }
  const draw = () => { const k = document.createElement('canvas'); k.width = k.height = 64; const x = k.getContext('2d'); if (!x || drawn !== n) return; const css = getComputedStyle(document.documentElement), t = n > 99 ? '99' : String(n)
    x.drawImage(icon!, 0, 0, 64, 64); x.fillStyle = css.getPropertyValue('--flag').trim(); x.fillRect(0, 20, 64, 44); x.fillStyle = css.getPropertyValue('--flag-ink').trim(); x.font = '700 42px system-ui, sans-serif'; x.textAlign = 'center'; x.textBaseline = 'middle'; x.fillText(t, 32, 44); link.type = 'image/png'; link.href = k.toDataURL('image/png') }
  if (icon?.complete) draw(); else { icon ??= new Image(); icon.onload = draw; icon.src = '/icon.svg' }
}
const VIEWS: Record<string, string> = { '/catch-up': 'Catch up', '/threads': 'Threads', '/saved': 'Saved', '/drafts': 'Drafts', '/search': 'Search', '/settings': 'Settings', '/admin': 'Administration', '/work': 'Work' }
function title() {
  const s = get(); if (!s.me) return; const p = location.pathname; const c = p.startsWith('/c/') ? s.channels[p.split('/')[2]] : null; const at = c ? channelTitle(c) : VIEWS['/' + p.split('/')[1]]; const n = s.catchUpCount
  const t = (n ? `(${n > 99 ? '99+' : n}) ` : '') + (at ? at + ' – ' : '') + (s.settings?.siteName || 'Idaten'); if (document.title !== t) document.title = t; badge(n)
}

/** Starts everything above; returns the stop function. */
export function startNotifications() {
  let threads = 0
  const countThreads = () => { clearTimeout(threads); threads = window.setTimeout(async () => { try { const r = await api.get<{ items: unknown[] }>('/threads', { filter: 'unread' }); useStore.setState({ threadUnread: r.items.length }) } catch { /* the next event tries again */ } }, 600) }
  const early = new Map<ID, Message>() // 'mention' may arrive just before or after 'message.new'
  const offs = [
    on('channel.read', (d: { channelId: ID; seq: number }) => void closeRead(d)),
    on('thread.read', (d: { rootId: ID; seq: number }) => void closeRead(d)),
    on('message.new', ({ message: m, mentions }: { message: Message; mentions?: ID[] }) => {
      early.set(m.id, m); if (early.size > 50) early.delete(early.keys().next().value!)
      const s = get(), c = s.channels[m.channelId]; if (!c || m.rootId || m.kind === 'system') return
      const level = c.notify === 'default' ? (s.me?.prefs.notifyDesktop ?? 'mentions') : c.notify; if (level === 'all' || extraOnCall(s.me?.prefs.focusProfile, m, c.muted)) void announce(m, mentions?.includes(s.me!.id) ? 'direct' : 'all')
    }),
    on('mention', async (d: { messageId: ID; reason: string }) => { if (d.reason === 'thread') countThreads(); try { void announce(early.get(d.messageId) ?? get().messages[d.messageId] ?? (await api.get<Message>('/messages/' + d.messageId)), d.reason) } catch { /* removed already, or no access any more */ } }),
    on('reminder', (d: { message: Message }) => void announceReminder(d.message)),
    on('thread.read', countThreads), on('hello', countThreads),
    useStore.subscribe((a, b) => { if (a.catchUpCount !== b.catchUpCount || a.settings !== b.settings || a.channels !== b.channels) title() }),
  ]
  for (const e of ['popstate', 'pushState', 'replaceState']) addEventListener(e, title)
  const sw = (e: MessageEvent) => { if (e.data?.type === 'open' && typeof e.data.url === 'string' && /^\/(?!\/)/.test(e.data.url)) navigate(e.data.url) }
  navigator.serviceWorker?.addEventListener('message', sw); title()
  return () => { offs.forEach((f) => f()); for (const e of ['popstate', 'pushState', 'replaceState']) removeEventListener(e, title); navigator.serviceWorker?.removeEventListener('message', sw); badge(0) }
}
async function announceReminder(m: Message) { const s = get(); if (!(await claim('r-' + m.id, false))) return; if (s.me?.prefs.sound) chime(); if (canNotify()) await show('Reminder', plain(m).slice(0, 220), 'r-' + m.id, () => openMessage(m.id), { ...about(m), url: '/m/' + m.id, keep: true }, 'read', true) }
