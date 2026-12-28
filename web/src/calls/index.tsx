import { useEffect, useRef, useState } from 'react'
import { Hand, Maximize2, Mic, MicOff, Minimize2, MonitorUp, Phone, PhoneOff, Video, VideoOff } from 'lucide-react'
import type { ID } from '@/api/types'
import { Avatar, Button, Field, IconButton, Select, cx } from '@/ui'
import { channelTitle, displayName, useMe, useStore } from '@/state/store'
import { chooseDevice, declineCall, hasTurn, joinCall, leaveCall, listDevices, retryMic, setCamera, setHand, setMuted, setScreen, setTalking, setVolume, useCall, type Person } from './store'
import './calls.css'

export { startCall, joinCall, leaveCall, useCall } from './store'

export function CallDock() {
  const phase = useCall((s) => s.phase), ringing = useCall((s) => s.ringing)
  useKeys(phase === 'in')
  useEffect(() => { document.documentElement.toggleAttribute('data-in-call', phase !== 'idle') }, [phase])
  return <>
    {ringing && <Ringing />}
    <Sounds />
    {phase !== 'idle' && <Dock />}
  </>
}

/** M mutes, holding Space talks while muted. Neither acts while typing or on a control. */
function useKeys(on: boolean) {
  useEffect(() => {
    if (!on) return
    const busy = (t: EventTarget | null) => t instanceof Element && !!t.closest('input,textarea,select,button,a,summary,[contenteditable="true"],[role="dialog"],[role="menu"],[role="treeitem"]')
    const down = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || busy(e.target)) return
      if (e.key.toLowerCase() === 'm' && !e.repeat) { e.preventDefault(); setMuted(!useCall.getState().muted) }
      if (e.code === 'Space' && useCall.getState().muted) { e.preventDefault(); setTalking(true) }
    }
    const up = (e: KeyboardEvent) => { if (e.code === 'Space' && useCall.getState().talking) { e.preventDefault(); setTalking(false) } }
    const release = () => setTalking(false)
    // Capture, so that preventDefault lands before the composer's type-to-focus sees the key.
    addEventListener('keydown', down, true); addEventListener('keyup', up); addEventListener('blur', release)
    return () => { removeEventListener('keydown', down, true); removeEventListener('keyup', up); removeEventListener('blur', release); release() }
  }, [on])
}

/** Remote audio is played here, apart from the dock's layout, so collapsing it never cuts anyone off. */
function Sounds() {
  const people = useCall((s) => s.people)
  const [blocked, setBlocked] = useState(false)
  const host = useRef<HTMLDivElement>(null)
  return <div ref={host}>
    {Object.values(people).map((p) => <Sound key={p.userId} person={p} onBlocked={() => setBlocked(true)} />)}
    {blocked && <div className="call-unblock"><Button kind="primary" onClick={() => { host.current!.querySelectorAll('audio').forEach((a) => void a.play()); setBlocked(false) }}>Turn on call sound</Button></div>}
  </div>
}
function Sound({ person, onBlocked }: { person: Person; onBlocked: () => void }) {
  const ref = useRef<HTMLAudioElement>(null)
  const volume = useCall((s) => s.volume[person.userId] ?? 1), speaker = useCall((s) => s.devices.speaker)
  const tracks = person.audio.getAudioTracks().length
  useEffect(() => {
    const a = ref.current!
    if (!tracks) return
    a.srcObject = person.audio
    a.play().catch((e) => { if (e.name === 'NotAllowedError') onBlocked() })
  }, [person.audio, tracks])
  useEffect(() => { ref.current!.volume = volume }, [volume])
  useEffect(() => { const a = ref.current as HTMLAudioElement & { setSinkId?: (id: string) => Promise<void> }; if (speaker) void a.setSinkId?.(speaker).catch(() => {}) }, [speaker])
  return <audio ref={ref} autoPlay data-user={person.userId} />
}

function Ringing() {
  const r = useCall((s) => s.ringing)!
  const who = useStore((s) => s.users[r.userId])
  const sound = useStore((s) => s.me?.prefs.sound !== false)
  useEffect(() => {
    if (!sound) return
    let ctx: AudioContext | null = null
    const beep = () => {
      try {
        ctx ??= new AudioContext()
        const o = ctx.createOscillator(), g = ctx.createGain()
        o.frequency.value = 620; g.gain.setValueAtTime(0.08, ctx.currentTime); g.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.5)
        o.connect(g).connect(ctx.destination); o.start(); o.stop(ctx.currentTime + 0.5)
      } catch { /* silent ring is still a ring */ }
    }
    beep(); const t = setInterval(beep, 2200)
    return () => { clearInterval(t); void ctx?.close() }
  }, [r.callId])
  return <div className="call-ring" role="alertdialog" aria-labelledby="call-ring-title" onKeyDown={(e) => e.key === 'Escape' && declineCall()}>
    <Avatar user={who} size={40} />
    <div className="grow"><div id="call-ring-title" className="call-ring-name truncate">{displayName(who)}</div><div className="muted small">is calling you</div></div>
    <Button onClick={declineCall}>Decline</Button>
    <Button autoFocus kind="primary" onClick={() => void joinCall(r.channelId)}><Phone size={15} />Accept</Button>
  </div>
}

function Dock() {
  const s = useCall()
  const me = useMe()
  const channel = useStore((x) => (s.channelId ? x.channels[s.channelId] : undefined))
  const users = useStore((x) => x.users)
  const people = Object.values(s.people)
  const title = channel ? channelTitle(channel) : 'Call'
  const roster = s.call?.participants ?? []
  const speakers = Object.keys(s.speaking).map((id) => (id === me.id ? 'You' : displayName(users[id])))
  const hands = roster.filter((p) => p.handRaised && p.userId !== me.id).map((p) => displayName(users[p.userId]))
  const failed = people.filter((p) => p.state === 'failed')
  const waiting = people.filter((p) => p.state === 'reconnecting')
  const screens = [...people.filter((p) => p.screen).map((p) => ({ id: p.userId, stream: p.screen!, label: `${displayName(users[p.userId])}’s screen` })), ...(s.screen ? [{ id: me.id, stream: s.screen, label: 'Your screen' }] : [])]

  const summary = s.phase === 'joining' ? 'Joining' : !people.length ? 'Only you so far'
    : speakers.length ? `${speakers.slice(0, 2).join(' and ')} speaking` : `${roster.length} in the call`

  // The sidebar pads itself by the dock's height, which grows with warnings and notes.
  const dock = useRef<HTMLElement>(null)
  useEffect(() => {
    const el = dock.current
    if (!el || s.expanded) return
    const root = document.documentElement
    const size = new ResizeObserver(() => root.style.setProperty('--call-h', `${el.offsetHeight}px`))
    size.observe(el)
    return () => size.disconnect()
  }, [s.expanded])

  return <section ref={dock} className={cx('call', s.expanded && 'open')} aria-label={`Call in ${title}`}>
    <header className="call-head">
      <div className="grow">
        <div className="call-title truncate">{title}</div>
        <div className="muted small truncate" role="status">{summary}{s.expanded && s.max ? `, room for ${s.max}` : ''}</div>
      </div>
      <IconButton label={s.expanded ? 'Shrink call' : 'Expand call'} onClick={() => { useCall.setState({ expanded: !s.expanded }); if (!s.expanded) void listDevices() }}>{s.expanded ? <Minimize2 size={17} /> : <Maximize2 size={17} />}</IconButton>
    </header>

    {s.micError && <div className="call-problem" role="alert">{s.micError} <Button small onClick={() => void retryMic()}>Try microphone again</Button></div>}
    {!!failed.length && <div className="call-problem" role="alert">No connection to {failed.map((p) => displayName(users[p.userId])).join(', ')}. {hasTurn()
      ? 'The network is blocking the call and the relay did not get through. Still trying.'
      : 'A direct connection is not possible between your networks and no relay (TURN) server is set up. Ask your administrator to add one.'}</div>}
    {!failed.length && !!waiting.length && <div className="call-note small" role="status">Reconnecting to {waiting.map((p) => displayName(users[p.userId])).join(', ')}</div>}
    {!!hands.length && <div className="call-note small"><Hand size={14} aria-hidden /> Hand raised: {hands.join(', ')}</div>}

    {s.expanded && <div className="call-body scroll">
      {screens.map((v) => <figure key={v.id} className="call-screen"><Picture stream={v.stream} label={v.label} /><figcaption className="small muted">{v.label}</figcaption></figure>)}
      <ul className="call-people">
        {roster.map((p) => {
          const self = p.userId === me.id, peer = s.people[p.userId], video = self ? s.camera : peer?.camera
          const name = self ? 'You' : displayName(users[p.userId])
          const note = self ? '' : !peer || peer.state === 'connecting' ? 'Connecting' : peer.state === 'reconnecting' ? 'Reconnecting' : peer.state === 'failed' ? 'Not connected' : ''
          return <li key={p.userId} className={cx('call-person', s.speaking[p.userId] && 'speaking')}>
            {video ? <Picture stream={video} label={`${name}, camera`} mirrored={self} /> : <Avatar user={self ? me : users[p.userId]} size={36} />}
            <div className="grow">
              <div className="truncate">{name}{s.speaking[p.userId] && <span className="sr">, speaking</span>}</div>
              <div className="muted small call-marks">{(self ? s.muted && !s.talking : p.muted) && <><MicOff size={13} aria-hidden />Muted</>}{p.handRaised && <><Hand size={13} aria-hidden />Hand up</>}{note}</div>
            </div>
            {!self && <input type="range" min={0} max={1} step={0.05} value={s.volume[p.userId] ?? 1} aria-label={`Volume of ${name}`} onChange={(e) => setVolume(p.userId, Number(e.target.value))} />}
          </li>
        })}
      </ul>
      <div className="call-devices">
        <Device label="Microphone" list={s.devices.mics} value={s.devices.mic} onPick={(v) => void chooseDevice('mic', v)} />
        <div className="call-meter" role="meter" aria-label="Your microphone level" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(s.level * 100)}><span style={{ width: `${Math.round(s.level * 100)}%` }} /></div>
        {!!s.devices.speakers.length && 'setSinkId' in HTMLMediaElement.prototype && <Device label="Speaker" list={s.devices.speakers} value={s.devices.speaker} onPick={(v) => void chooseDevice('speaker', v)} />}
        {!!s.devices.cameras.length && <Device label="Camera" list={s.devices.cameras} value={s.devices.cam} onPick={(v) => void chooseDevice('cam', v)} />}
        <p className="muted small">Press M to mute. While muted, hold Space to talk.</p>
      </div>
    </div>}

    <div className="call-bar">
      <IconButton label={s.muted ? 'Unmute' : 'Mute'} shortcut="M" aria-pressed={s.muted} onClick={() => setMuted(!s.muted)} disabled={s.phase !== 'in'}>{s.muted && !s.talking ? <MicOff size={18} /> : <Mic size={18} />}</IconButton>
      <IconButton label={s.camera ? 'Turn camera off' : 'Turn camera on'} aria-pressed={!!s.camera} onClick={() => void setCamera(!s.camera)} disabled={s.phase !== 'in'}>{s.camera ? <Video size={18} /> : <VideoOff size={18} />}</IconButton>
      <IconButton label={s.screen ? 'Stop sharing' : 'Share screen'} aria-pressed={!!s.screen} onClick={() => void setScreen(!s.screen)} disabled={s.phase !== 'in'}><MonitorUp size={18} /></IconButton>
      <IconButton label={s.hand ? 'Lower hand' : 'Raise hand'} aria-pressed={s.hand} onClick={() => setHand(!s.hand)} disabled={s.phase !== 'in'}><Hand size={18} /></IconButton>
      <span className="grow" />
      <Button small kind="danger-primary" onClick={() => void leaveCall()}><PhoneOff size={15} />Leave</Button>
    </div>
  </section>
}

function Device({ label, list, value, onPick }: { label: string; list: MediaDeviceInfo[]; value: string; onPick: (id: ID) => void }) {
  return <Field label={label}>{(a) => <Select {...a} value={list.some((d) => d.deviceId === value) ? value : list[0]?.deviceId ?? ''} onChange={(e) => onPick(e.target.value)} disabled={!list.length}>
    {list.length ? list.map((d, i) => <option key={d.deviceId} value={d.deviceId}>{d.label || `${label} ${i + 1}`}</option>) : <option value="">None found</option>}
  </Select>}</Field>
}

function Picture({ stream, label, mirrored }: { stream: MediaStream; label: string; mirrored?: boolean }) {
  const ref = useRef<HTMLVideoElement>(null)
  useEffect(() => { ref.current!.srcObject = stream }, [stream])
  return <video ref={ref} autoPlay playsInline muted aria-label={label} className={cx(mirrored && 'mirrored')} onDoubleClick={(e) => void e.currentTarget.requestFullscreen?.()} />
}
