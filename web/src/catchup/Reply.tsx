import { useRef } from 'react'
import { SendHorizontal } from 'lucide-react'
import type { ID } from '@/api/types'
import { AudienceLine } from '@/chat/Audience'
import { Editor, type EditorHandle } from '@/chat/Editor'
import { fail } from '@/shell/hooks'
import { delaySend, useDelayed } from '@/state/delayed'
import { channelTitle, discardFailed, draftKey, get, sendMessage, setDraft, useStore } from '@/state/store'
import { IconButton } from '@/ui'

/** A small composer. The text is the same draft the channel or thread shows, so nothing typed here is lost by leaving. */
export function Reply({ channelId, rootId, loaded, onSent, onEscape }: { channelId: ID; rootId: ID | null; loaded: boolean; onSent?: () => void; onEscape: () => void }) {
  const key = draftKey(channelId, rootId); const text = useStore((s) => s.drafts[key]?.body ?? ''), channel = useStore((s) => s.channels[channelId]), can = channel?.canPost ?? false; const ed = useRef<EditorHandle>(null)
  const pending = useDelayed((s) => s.queue.some((p) => p.key === key))
  if (!can) return <p className="ctx-closed small muted">You cannot post in this channel.</p>
  const send = async () => {
    const body = text.trim(); if (!body) return; const id = crypto.randomUUID(); setDraft(channelId, rootId, ''); onSent?.()
    await sendMessage({ channelId, rootId, body }, id); const e = get().messages[id]?.failed
    if (e) { discardFailed(id); if (!get().drafts[key]) setDraft(channelId, rootId, body); fail(new Error(`Your reply was not sent. ${e} It is kept as a draft.`)) }
  }
  const submit = () => {
    const me = get().me!
    if (!text.trim() || pending) return
    delaySend(key, me.id, channelTitle(channel), me.prefs.undoSendSeconds, () => {
      if (get().me?.id === me.id && get().drafts[key]?.body === text) void send()
    })
  }
  return <div className="ctx-reply" inert={pending}>{channel && <AudienceLine channel={channel} rootId={rootId} loaded={loaded} />}<div className="cmp-box ctx-box"><Editor ref={ed} value={text} onChange={(v) => setDraft(channelId, rootId, v)} onSubmit={() => void submit()} onEscape={onEscape} channelId={channelId} label={rootId ? 'Reply in thread' : 'Reply'} placeholder={rootId ? 'Reply in thread' : 'Reply'} draftKey={key} /><IconButton label="Send" disabled={!text.trim()} onClick={() => void submit()}><SendHorizontal size={18} /></IconButton></div></div>
}
