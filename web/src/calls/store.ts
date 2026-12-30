// The one call this tab is in. It lives outside the views, so it carries on while you move around the app.
import { create } from 'zustand'
import { api, Failure } from '@/api/client'
import type { Call, CallJoin, ID } from '@/api/types'
import { channelTitle, get, need, useStore } from '@/state/store'
import { on, send, useLink } from '@/state/socket'
import { toast } from '@/ui'
import { Peer, type Signal } from './peer'

export interface Person { userId: ID; state: 'connecting' | 'connected' | 'reconnecting' | 'failed'; camera: MediaStream | null; screen: MediaStream | null; audio: MediaStream }
export interface Devices { mics: MediaDeviceInfo[]; cameras: MediaDeviceInfo[]; speakers: MediaDeviceInfo[]; mic: string; cam: string; speaker: string }
export interface CallState {
  phase: 'idle' | 'joining' | 'in'
  call: Call | null
  channelId: ID | null
  max: number
  muted: boolean; talking: boolean /* push to talk held */; hand: boolean
  camera: MediaStream | null; screen: MediaStream | null
  micError: string
  people: Record<ID, Person>
  speaking: Record<ID, boolean>
  level: number // my microphone, 0 to 1
  volume: Record<ID, number>
  expanded: boolean
  devices: Devices
  ringing: { callId: ID; channelId: ID; userId: ID } | null
}
const remembered = (k: string) => { try { return localStorage.getItem('idaten.call.' + k) ?? '' } catch { return '' } }
const remember = (k: string, v: string) => { try { localStorage.setItem('idaten.call.' + k, v) } catch { /* private window */ } }
const idle = () => ({ phase: 'idle' as const, call: null, channelId: null, muted: false, talking: false, hand: false, camera: null, screen: null, micError: '', people: {}, speaking: {}, level: 0, expanded: false })
export const useCall = create<CallState>(() => ({ ...idle(), max: 0, volume: {}, ringing: null, devices: { mics: [], cameras: [], speakers: [], mic: remembered('mic'), cam: remembered('cam'), speaker: remembered('speaker') } }))
const st = useCall.getState, set = useCall.setState
useCall.subscribe((s) => { const at = s.phase === 'in' ? s.channelId : null; if (get().myCall !== at) useStore.setState({ myCall: at }) }) // so the channel does not offer to join again

let mic: MediaStreamTrack | null = null
let micStream = new MediaStream()
let ice: RTCIceServer[] = []
let sid = ''
let myConns = new Set<string>()
const peers = new Map<ID, Peer>()
const timers: number[] = []
let audio: AudioContext | null = null
const meters = new Map<string, { node: MediaStreamAudioSourceNode; an: AnalyserNode; track: string }>()
let attempt = 0 // bumps on join and leave, so a slow join that was cancelled cleans up after itself

const myId = () => get().me!.id
const connId = () => useLink.getState().connId
export const inCall = () => st().phase !== 'idle'

// ───── joining and leaving
export const startCall = (channelId: ID) => joinCall(channelId)

export async function joinCall(channelId: ID): Promise<void> {
  if (st().phase !== 'idle') {
    if (st().channelId === channelId) return void set({ expanded: true })
    await leaveCall()
  }
  if (typeof RTCPeerConnection === 'undefined') return toast('This browser does not support calls.', { error: true })
  const mine = ++attempt
  set({ ...idle(), phase: 'joining', channelId, ringing: null })
  audio ??= new AudioContext(); void audio.resume()
  let join: CallJoin
  try {
    await openMic()
    if (mine !== attempt) return closeMic()
    join = await api.post<CallJoin>(`/channels/${channelId}/call`)
  } catch (e) {
    if (mine !== attempt) return
    closeMic(); set(idle())
    return toast((e as Failure).message, { error: true, ms: 9000 })
  }
  if (mine !== attempt) { closeMic(); void api.post(`/calls/${join.call.id}/leave`).catch(() => {}); return }
  ice = join.iceServers; sid = crypto.randomUUID(); myConns = new Set([connId()])
  set({ phase: 'in', max: join.maxParticipants })
  apply(join.call)
  alive()
  setMuted(!mic) // the server starts everyone muted until the browser says it has a microphone
  timers.push(window.setInterval(alive, 10_000), window.setInterval(watch, 2000), window.setInterval(listen, 150))
}

export async function leaveCall() {
  const { call } = st()
  end()
  if (call) await api.post(`/calls/${call.id}/leave`).catch(() => { /* the server drops silent people itself */ })
}

function end(notice?: string) {
  attempt++
  for (const t of timers.splice(0)) clearInterval(t)
  for (const p of peers.values()) p.close()
  peers.clear()
  for (const m of meters.values()) m.node.disconnect()
  meters.clear()
  closeMic()
  for (const s of [st().camera, st().screen]) s?.getTracks().forEach((t) => t.stop())
  set(idle())
  if (notice) toast(notice, { ms: 9000 })
}

// ───── microphone and devices
const micProblem = (e: unknown) => {
  const n = (e as DOMException).name
  return n === 'NotAllowedError' || n === 'SecurityError' ? 'The browser is not letting this site use your microphone. You can hear others, but they cannot hear you. Allow the microphone for this site, then choose Try microphone again.'
    : n === 'NotFoundError' || n === 'OverconstrainedError' ? 'No microphone was found. You can hear others, but they cannot hear you. Plug one in, then choose Try microphone again.'
    : 'The microphone could not be started. Another program may be using it. You can still hear others.'
}
async function openMic() {
  const want = st().devices.mic
  try {
    if (!navigator.mediaDevices?.getUserMedia) throw new DOMException('', 'NotAllowedError')
    const s = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, ...(want ? { deviceId: { ideal: want } } : {}) } })
    const old = mic
    mic = s.getAudioTracks()[0]; micStream = s
    gate()
    mic.onended = () => { set({ micError: 'Your microphone was disconnected. Choose another one.' }); void listDevices() }
    if (old) { for (const p of peers.values()) if (!p.replace(old, mic)) p.publish(outgoing()); old.stop() }
    else for (const p of peers.values()) p.publish(outgoing())
    set({ micError: '' })
  } catch (e) { set({ micError: micProblem(e) }) }
  void listDevices()
}
function closeMic() { mic?.stop(); mic = null; micStream = new MediaStream() }
export const retryMic = () => openMic()

export async function listDevices() {
  if (!navigator.mediaDevices?.enumerateDevices) return
  const all = await navigator.mediaDevices.enumerateDevices()
  const of = (k: MediaDeviceKind) => all.filter((d) => d.kind === k && d.deviceId)
  set((s) => ({ devices: { ...s.devices, mics: of('audioinput'), cameras: of('videoinput'), speakers: of('audiooutput') } }))
}
export async function chooseDevice(kind: 'mic' | 'cam' | 'speaker', id: string) {
  remember(kind, id)
  set((s) => ({ devices: { ...s.devices, [kind]: id } }))
  if (kind === 'mic') await openMic()
  if (kind === 'cam' && st().camera) { await setCamera(false); await setCamera(true) }
}

// ───── mute, push to talk, hand
function gate() { if (mic) mic.enabled = !st().muted || st().talking }
function tell(body: { muted?: boolean; sharing?: boolean; handRaised?: boolean }) {
  const c = st().call
  if (c) api.patch(`/calls/${c.id}/me`, body).catch((e: Failure) => { if (e.status !== 409) toast(e.message, { error: true }) })
}
export function setMuted(muted: boolean) { set({ muted }); gate(); tell({ muted }) }
export function setTalking(talking: boolean) { if (st().talking === talking) return; set({ talking }); gate(); tell({ muted: talking ? false : st().muted }) }
export function setHand(hand: boolean) { set({ hand }); tell({ handRaised: hand }) }
export const setVolume = (userId: ID, v: number) => set((s) => ({ volume: { ...s.volume, [userId]: v } }))

// ───── camera and screen
function outgoing() {
  const out: { track: MediaStreamTrack; stream: MediaStream }[] = []
  if (mic) out.push({ track: mic, stream: micStream })
  for (const s of [st().camera, st().screen]) for (const track of s?.getTracks() ?? []) out.push({ track, stream: s! })
  return out
}
const publish = () => { for (const p of peers.values()) p.publish(outgoing()) }

export async function setCamera(on: boolean) {
  const now = st().camera
  if (!on) { now?.getTracks().forEach((t) => t.stop()); set({ camera: null }); return publish() }
  if (now) return
  const mine = attempt
  try {
    const want = st().devices.cam
    const s = await navigator.mediaDevices.getUserMedia({ video: { width: { ideal: 640 }, height: { ideal: 360 }, frameRate: { ideal: 20 }, ...(want ? { deviceId: { ideal: want } } : {}) } })
    if (mine !== attempt) return s.getTracks().forEach((t) => t.stop())
    set({ camera: s }); publish(); void listDevices()
  } catch (e) { toast((e as DOMException).name === 'NotAllowedError' ? 'The browser is not letting this site use your camera. Allow it for this site and try again.' : 'The camera could not be started.', { error: true }) }
}
export async function setScreen(on: boolean) {
  const now = st().screen
  if (!on) { now?.getTracks().forEach((t) => t.stop()); set({ screen: null }); publish(); return tell({ sharing: false }) }
  if (now) return
  if (!navigator.mediaDevices?.getDisplayMedia) return toast('This browser cannot share the screen.', { error: true })
  const mine = attempt
  try {
    const s = await navigator.mediaDevices.getDisplayMedia({ video: { frameRate: { ideal: 12 } }, audio: false })
    if (mine !== attempt) return s.getTracks().forEach((t) => t.stop())
    s.getVideoTracks()[0].onended = () => void setScreen(false)
    set({ screen: s }); publish(); tell({ sharing: true })
  } catch (e) { if ((e as DOMException).name !== 'NotAllowedError') toast('Screen sharing could not be started.', { error: true }) }
}

// ───── the other people
const alive = () => { const c = st().call; if (c) send('call.alive', { callId: c.id }) }

function peerFor(userId: ID, conn: string) {
  let p = peers.get(userId)
  if (p) { p.connId = conn; return p }
  p = new Peer(userId, conn, sid, myId() < userId, ice, {
    signal: (data) => { const c = st().call, to = peers.get(userId)?.connId; if (c && to) send('call.signal', { callId: c.id, to, data }) },
    changed: () => show(userId),
    screenId: () => st().screen?.id ?? '',
  })
  peers.set(userId, p)
  p.publish(outgoing())
  need([userId]); show(userId)
  return p
}
function show(userId: ID) {
  const p = peers.get(userId)
  if (!p) return
  const c = p.pc.connectionState
  const state: Person['state'] = c === 'connected' ? 'connected' : p.attempts >= 3 ? 'failed' : p.attempts || c === 'disconnected' || c === 'failed' ? 'reconnecting' : 'connecting'
  const had = st().people[userId]?.screen
  set((s) => ({ people: { ...s.people, [userId]: { userId, state, camera: p.camera, screen: p.screen, audio: p.audio } }, expanded: s.expanded || (!had && !!p.screen) }))
}
function removePerson(userId: ID) {
  peers.get(userId)?.close(); peers.delete(userId)
  meters.get(userId)?.node.disconnect(); meters.delete(userId)
  set((s) => { const { [userId]: _, ...people } = s.people; const { [userId]: __, ...speaking } = s.speaking; return { people, speaking } })
}

/** Bring connections into line with who the server says is here. */
function apply(call: Call) {
  set({ call })
  need(call.participants.map((p) => p.userId))
  const here = new Set(call.participants.map((p) => p.userId))
  for (const id of [...peers.keys()]) if (!here.has(id)) removePerson(id)
  const me = call.participants.find((p) => p.userId === myId())
  if (!me) return
  if (me.connId && !myConns.has(me.connId) && useLink.getState().state === 'live') return end('You joined this call somewhere else, so it was closed here.')
  if (me.connId !== connId()) return // wait until the server knows which socket to answer
  for (const p of call.participants) if (p.userId !== myId() && p.connId) peerFor(p.userId, p.connId)
}

function watch() {
  for (const p of peers.values()) {
    if (p.pc.connectionState === 'connected' || Date.now() - p.downSince < 6000 * (p.attempts + 1) || useLink.getState().state !== 'live') continue
    p.nudge(); show(p.userId)
  }
}
export const hasTurn = () => ice.some((s) => [s.urls].flat().some((u) => /^turns?:/.test(u)))

/** After the socket returns: find out whether we are still in the call and register the new connection. */
async function rejoin() {
  const { call, channelId } = st()
  if (!call || !channelId) return
  myConns.add(connId())
  const mine = attempt
  try {
    let now = await api.get<Call | undefined>(`/channels/${channelId}/call`)
    if (mine !== attempt) return
    if ((!now || now.id !== call.id) && !peers.size) return end('The call ended while you were disconnected.')
    if (!now || !now.participants.some((p) => p.userId === myId())) {
      const j = await api.post<CallJoin>(`/channels/${channelId}/call`)
      if (mine !== attempt) return
      ice = j.iceServers; now = j.call
      tell({ muted: st().muted, handRaised: st().hand, sharing: !!st().screen })
    }
    apply(now); alive()
    for (const p of peers.values()) if (p.pc.connectionState !== 'connected') p.nudge()
  } catch (e) { if ((e as Failure).status && (e as Failure).status < 500) end((e as Failure).message) }
}

// ───── levels: who is speaking
function level(key: string, stream: MediaStream) {
  const track = stream.getAudioTracks()[0]
  let m = meters.get(key)
  if (m && m.track !== track?.id) { m.node.disconnect(); meters.delete(key); m = undefined }
  if (!track || !audio) return 0
  if (!m) {
    const node = audio.createMediaStreamSource(new MediaStream([track])), an = audio.createAnalyser()
    an.fftSize = 512; node.connect(an); meters.set(key, (m = { node, an, track: track.id }))
  }
  const buf = new Uint8Array(m.an.fftSize); m.an.getByteTimeDomainData(buf)
  let sum = 0; for (const v of buf) sum += ((v - 128) / 128) ** 2
  return Math.min(1, Math.sqrt(sum / buf.length) * 4)
}
function listen() {
  const mine = mic?.enabled ? level('me', micStream) : 0
  const speaking: Record<ID, boolean> = {}
  if (mine > 0.08) speaking[myId()] = true
  for (const p of peers.values()) if (level(p.userId, p.audio) > 0.08) speaking[p.userId] = true
  const old = st().speaking
  const same = Object.keys(old).length === Object.keys(speaking).length && Object.keys(speaking).every((k) => old[k])
  if (!same || Math.abs(st().level - mine) > 0.02) set({ speaking: same ? old : speaking, level: mine })
}

/** For tests and diagnostics: audio and video packet counts for each connection. */
export async function callStats() {
  return Promise.all([...peers.values()].map(async (p) => {
    const out = { userId: p.userId, state: p.pc.connectionState, audioIn: 0, audioOut: 0, videoIn: 0, videoOut: 0 }
    for (const r of (await p.pc.getStats()).values() as Iterable<{ type: string; kind?: string; packetsReceived?: number; packetsSent?: number }>) {
      if (r.type === 'inbound-rtp') out[r.kind === 'audio' ? 'audioIn' : 'videoIn'] += r.packetsReceived ?? 0
      if (r.type === 'outbound-rtp') out[r.kind === 'audio' ? 'audioOut' : 'videoOut'] += r.packetsSent ?? 0
    }
    return out
  }))
}

// ───── events
let ringTimer = 0
const stopRinging = () => { clearTimeout(ringTimer); set({ ringing: null }) }
export const declineCall = () => stopRinging()

on('call.updated', (d: { call: Call }) => {
  const s = st()
  if (s.ringing?.callId === d.call.id && (d.call.endedAt || d.call.participants.some((p) => p.userId === myId()))) stopRinging()
  if (s.phase !== 'in' || d.call.channelId !== s.channelId) return
  if (d.call.endedAt) return end(d.call.id === s.call?.id ? 'The call ended.' : undefined)
  if (s.call && d.call.id !== s.call.id) return
  if (!d.call.participants.some((p) => p.userId === myId())) return void rejoin()
  apply(d.call)
})
on('call.signal', (d: { callId: ID; from: string; fromUser: ID; data: Signal }) => {
  if (st().call?.id !== d.callId || !d.data?.sid) return
  let p = peers.get(d.fromUser)
  // A different session id means their page was reloaded: start that connection again.
  if (p && p.remoteSid && p.remoteSid !== d.data.sid) { removePerson(d.fromUser); p = undefined }
  p = peerFor(d.fromUser, d.from)
  p.remoteSid = d.data.sid
  p.receive(d.data)
})
on('call.ringing', (d: { callId: ID; channelId: ID; userId: ID }) => {
  if (d.userId === get().me?.id || st().channelId === d.channelId || get().me?.presence === 'dnd') return
  need([d.userId]); clearTimeout(ringTimer); set({ ringing: d }); ringTimer = window.setTimeout(stopRinging, 30_000)
  const c = get().channels[d.channelId]
  if (document.hidden && typeof Notification !== 'undefined' && Notification.permission === 'granted') new Notification('Incoming call', { body: c ? channelTitle(c) : '', tag: d.callId })
})
on('hello', () => { if (st().phase === 'in') void rejoin() })
on('signed-out', () => { if (inCall()) end() })
if (typeof window !== 'undefined') {
  navigator.mediaDevices?.addEventListener?.('devicechange', () => void listDevices())
  addEventListener('online', () => { for (const p of peers.values()) p.pc.restartIce() })
  addEventListener('pagehide', () => { const c = st().call; if (c) void fetch(api.url(`/calls/${c.id}/leave`), { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json' } }) })
  Object.assign(window, { idatenCallStats: callStats })
}
