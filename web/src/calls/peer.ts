// One RTCPeerConnection to one person, using the "perfect negotiation" pattern: either side may offer
// at any time and the polite one yields, so joining, camera, screen share and ICE restart need no roles.
export type Signal = { sid: string; description?: RTCSessionDescriptionInit; candidate?: RTCIceCandidateInit | null; screen?: string }

export interface PeerHooks {
  signal: (s: Signal) => void
  changed: () => void
  screenId: () => string
}

export class Peer {
  readonly pc: RTCPeerConnection
  readonly audio = new MediaStream()
  camera: MediaStream | null = null
  screen: MediaStream | null = null
  remoteSid = ''
  downSince = Date.now()
  attempts = 0
  private making = false
  private ignoring = false
  private remoteScreen = ''
  private senders = new Map<MediaStreamTrack, RTCRtpSender>()
  private queue: Promise<unknown> = Promise.resolve()
  private videos = new Map<MediaStreamTrack, MediaStream>()

  constructor(readonly userId: string, public connId: string, private sid: string, private polite: boolean, ice: RTCIceServer[], private hooks: PeerHooks) {
    const pc = this.pc = new RTCPeerConnection({ iceServers: ice })
    pc.onnegotiationneeded = () => this.enqueue(async () => {
      // Only one side makes the first offer. Chrome stops gathering candidates if a first offer is rolled back.
      if (polite && !pc.remoteDescription && !this.attempts) return
      try { this.making = true; await pc.setLocalDescription(); this.sendDescription() }
      finally { this.making = false }
    })
    pc.onicecandidate = (e) => this.send({ candidate: e.candidate?.toJSON() ?? null })
    pc.onconnectionstatechange = () => {
      if (pc.connectionState === 'connected') { this.downSince = 0; this.attempts = 0 }
      else {
        this.downSince ||= Date.now()
        if (pc.connectionState === 'failed') pc.restartIce()
      }
      hooks.changed()
    }
    pc.ontrack = ({ track, streams }) => {
      if (track.kind === 'audio') this.audio.addTrack(track)
      else this.videos.set(track, streams[0] ?? new MediaStream([track]))
      track.onunmute = () => this.sortVideos()
      track.onmute = () => this.sortVideos()
      if (streams[0]) streams[0].onremovetrack = (e) => { this.videos.delete(e.track); this.audio.removeTrack(e.track); this.sortVideos() }
      this.sortVideos()
    }
  }

  private sortVideos() {
    let camera: MediaStream | null = null, screen: MediaStream | null = null
    for (const [t, s] of this.videos) {
      if (t.readyState !== 'live' || !this.pc.getTransceivers().some((x) => x.receiver.track === t && x.currentDirection !== 'inactive' && x.currentDirection !== 'sendonly')) continue
      if (s.id === this.remoteScreen) screen = s; else camera = s
    }
    this.camera = camera; this.screen = screen
    this.hooks.changed()
  }

  private send(s: Omit<Signal, 'sid' | 'screen'>) { this.hooks.signal({ sid: this.sid, screen: this.hooks.screenId(), ...s }) }
  private sendDescription() { const d = this.pc.localDescription; if (d) this.send({ description: { type: d.type, sdp: d.sdp } }) }
  private enqueue(f: () => Promise<void>) { this.queue = this.queue.then(f).catch((e) => { if (this.pc.signalingState !== 'closed') console.warn('call negotiation', e) }) }

  receive(s: Signal) {
    this.enqueue(async () => {
      const pc = this.pc
      if (s.screen !== undefined) this.remoteScreen = s.screen
      if (s.description) {
        const collision = s.description.type === 'offer' && (this.making || pc.signalingState !== 'stable')
        this.ignoring = !this.polite && collision
        if (this.ignoring) return
        if (s.description.type === 'answer' && pc.signalingState !== 'have-local-offer') return // a repeat
        await pc.setRemoteDescription(s.description)
        if (s.description.type === 'offer') { await pc.setLocalDescription(); this.sendDescription() }
        this.sortVideos()
      } else if (s.candidate !== undefined) {
        try { await pc.addIceCandidate(s.candidate ?? undefined) } catch (e) { if (!this.ignoring && pc.remoteDescription) throw e }
      }
    })
  }

  /** Send exactly these tracks. */
  publish(tracks: { track: MediaStreamTrack; stream: MediaStream }[]) {
    const want = new Set(tracks.map((t) => t.track))
    for (const [t, sender] of this.senders) if (!want.has(t)) { this.pc.removeTrack(sender); this.senders.delete(t) }
    for (const { track, stream } of tracks) if (!this.senders.has(track)) this.senders.set(track, this.pc.addTrack(track, stream))
    // With nothing to send there must still be something to negotiate, so we can hear others.
    if (!this.pc.getTransceivers().length) this.pc.addTransceiver('audio', { direction: 'recvonly' })
  }
  /** Swap the microphone without renegotiating. */
  replace(old: MediaStreamTrack, next: MediaStreamTrack) {
    const s = this.senders.get(old)
    if (!s) return false
    this.senders.delete(old); this.senders.set(next, s); void s.replaceTrack(next)
    return true
  }

  /** Called while the connection is down: a lost offer is sent again, otherwise the route is renegotiated. */
  nudge() {
    this.attempts++
    if (this.pc.signalingState === 'have-local-offer') this.sendDescription()
    else this.pc.restartIce()
  }
  close() { this.pc.onnegotiationneeded = this.pc.onicecandidate = this.pc.onconnectionstatechange = this.pc.ontrack = null; this.pc.close() }
}
