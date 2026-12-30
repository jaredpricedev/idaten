// The channel screen and the thread panel.
import { useCallback, useEffect, useRef, useState } from 'react'
import { useSearch } from 'wouter'
import { navigate } from 'wouter/use-browser-location'
import { Failure } from '@/api/client'
import type { ID, MyChannel } from '@/api/types'
import { openPanel, usePanel } from '@/state/panel'
import { channelTitle, fetchChannel, get, openChannel, useStore } from '@/state/store'
import { Button, Empty } from '@/ui'
import { CannotPost, Composer, type ComposerHandle } from './Composer'
import { DropZone } from './DropZone'
import { Bookmarks, Header, Marking } from './Header'
import { MessageHost } from './Host'
import { useReceipts } from './Receipts'
import { Timeline, type TimelineHandle } from './Timeline'
import { canEdit, heldUnread } from './actions'
import './chat.css'

export { ThreadPanel } from './Thread'
export { startCall } from './actions'
export { Files } from './Files'

export function ChannelView({ channelId }: { channelId: ID }) {
  const mine = useStore((s) => s.channels[channelId]), [visiting, setVisiting] = useState<MyChannel>(), [error, setError] = useState<Failure | null>(null), [n, setN] = useState(0)
  useEffect(() => { if (get().channels[channelId]) return; let live = true; setError(null); fetchChannel(channelId).then((c) => live && setVisiting(c), (e) => live && setError(e)); return () => { live = false } }, [channelId, n, !mine]) // eslint-disable-line react-hooks/exhaustive-deps
  const c = mine ?? visiting
  if (!c) return error ? <Empty title={error.status === 404 || error.status === 403 ? 'You cannot open this channel' : 'The channel did not load'} action={error.status === 404 || error.status === 403 ? <Button onClick={() => navigate('/')}>Go to Catch up</Button> : <Button onClick={() => setN(n + 1)}>Try again</Button>}>{error.status === 404 || error.status === 403 ? 'It was removed, or it is private and you are not in it. Ask someone in the channel to add you.' : error.message}</Empty> : null
  return <Channel c={c} />
}

function Channel({ c }: { c: MyChannel }) {
  const search = new URLSearchParams(useSearch()).get('m'), settings = useStore((s) => s.settings)
  const [editing, setEditing] = useState<ID | null>(null), [marking, setMarking] = useState(false); const line = useRef<TimelineHandle>(null), composer = useRef<ComposerHandle>(null)
  const [opened, setOpened] = useState(false)
  useReceipts(c)
  useEffect(() => { // before the timeline mounts, so it knows where the New line goes
    openChannel(c.id); setOpened(true); const p = usePanel.getState().panel; const at = p?.kind === 'thread' ? get().messages[p.rootId]?.channelId : p?.kind === 'channel' ? p.channelId : c.id; if (at && at !== c.id) openPanel(null)
    return () => { heldUnread.delete(c.id); if (get().viewing === c.id) openChannel(null) }
  }, [c.id])
  useEffect(() => { const f = (e: KeyboardEvent) => { if (e.key.length === 1 && e.key !== ' ' && !e.ctrlKey && !e.metaKey && !e.altKey && !e.defaultPrevented && document.activeElement === document.body && !document.querySelector('[role="dialog"], [role="menu"]')) composer.current?.focus() }; addEventListener('keydown', f); return () => removeEventListener('keydown', f) }, [])
  // The address goes back to the channel once the message is shown, so the same link works again.
  const focused = useCallback(() => navigate('/c/' + c.id, { replace: true, state: history.state }), [c.id])
  const lastMine = () => { const m = (line.current?.ids() ?? []).map((i) => get().messages[i]).findLast((x) => x && canEdit(x)); if (m) { setEditing(m.id); requestAnimationFrame(() => line.current?.show(m.id)) } }
  const edit = useCallback((id: ID | null) => { setEditing(id); if (!id) composer.current?.focus() }, [])
  return <section className="chat" aria-label={channelTitle(c)}>
    <Marking value={c.classification} settings={settings} />
    <Header channel={c} onBookmark={() => setMarking(true)} />
    <Bookmarks channel={c} adding={marking} setAdding={setMarking} />
    <DropZone name={channelTitle(c)} onFiles={c.canPost ? (f) => composer.current?.files(f) : undefined}>
      <MessageHost place="channel" editing={editing} setEditing={edit} toComposer={() => composer.current?.focus()}>{opened && <Timeline ref={line} channel={c} focus={search} focused={focused} editing={editing} />}</MessageHost>
      {c.canPost ? <Composer ref={composer} channel={c} onSent={() => line.current?.sent()} onUp={lastMine} autoFocus={matchMedia('(hover: hover)').matches && usePanel.getState().panel?.kind !== 'thread'} /> : <CannotPost channel={c} />}
    </DropZone>
  </section>
}
