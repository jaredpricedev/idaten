// A live window on the conversation around one message, with a place to answer. It does not touch the channel's own timeline.
import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api } from '@/api/client'
import type { ID, Message, MessagePage } from '@/api/types'
import { putPage } from '@/state/store'
import { on } from '@/state/socket'
import { allReplies } from '@/state/changes'
import { openPanel } from '@/state/panel'
import { useIncoming } from '@/chat/scroller'
import { MessageItem } from '@/chat/Row'
import { MessageHost } from '@/chat/Host'
import { Failed, Wait } from '@/shell/hooks'
import { Reply } from './Reply'
import '@/chat/chat.css'

export interface Around { channelId: ID; rootId: ID | null; seq: number; messageId: ID | null; /** where an answer goes */ replyTo: ID | null }
export function Context({ around: a, onSent, onEscape }: { around: Around; onSent?: () => void; onEscape: () => void }) {
  const [partial, setPartial] = useState(false)
  const [ids, setIds] = useState<ID[] | null>(null); const [err, setErr] = useState(''); const [n, setN] = useState(0); const [editing, setEditing] = useState<ID | null>(null); const box = useRef<HTMLDivElement>(null), stick = useRef(false)
  useIncoming(box, ids)
  const thread = !!a.rootId; const place = thread ? 'thread' : 'channel'
  useEffect(() => {
    const c = new AbortController(); setIds(null); setErr(''); setEditing(null)
    // Runs of quick J presses should not each load a conversation.
    const t = setTimeout(async () => { try { const p = await (thread ? threadEnd(a.rootId!, a.seq, c.signal) : api.get<MessagePage>(`/channels/${a.channelId}/messages`, { around: a.seq, limit: 24 }, c.signal)); if (c.signal.aborted) return; putPage(p); stick.current = !p.hasNewer; setPartial(p.hasOlder || p.hasNewer); setIds(p.messages.map((m) => m.id)) } catch (e) { if (!c.signal.aborted) setErr((e as Error).message) } }, 90)
    return () => { clearTimeout(t); c.abort() }
  }, [a.channelId, a.rootId, a.seq, thread, n])
  useEffect(() => on('message.new', ({ message: m }: { message: Message }) => { if (m.channelId !== a.channelId || (thread ? m.rootId !== a.rootId : m.rootId && !m.props?.broadcast)) return; setIds((l) => (!l || !stick.current || l.includes(m.id) ? l : [...l, m.id])) }), [a.channelId, a.rootId, thread])
  useLayoutEffect(() => { const el = box.current?.querySelector<HTMLElement>('[data-focus]'); if (el && box.current) box.current.scrollTop = Math.max(0, el.offsetTop - box.current.clientHeight / 2 + Math.min(el.offsetHeight, box.current.clientHeight) / 2) }, [ids === null, a.messageId]) // eslint-disable-line react-hooks/exhaustive-deps
  const toReply = useCallback(() => document.querySelector<HTMLElement>('.ctx-reply textarea')?.focus(), [])
  return <div className="ctx">
    <div ref={box} className="ctx-list scroll" tabIndex={-1}>
      {err ? <Failed error={err} retry={() => setN(n + 1)} /> : !ids ? <Wait lines={5} /> :
        <MessageHost place={place} editing={editing} setEditing={setEditing} toComposer={toReply}>
          {ids.map((id, i) => <Fragment key={id}>
            {thread && i === 1 && <div className="thread-line">
              {partial ? <button type="button" className="link-btn" onClick={() => openPanel({ kind: 'thread', rootId: a.rootId! })}>Show full thread</button>
                : <span className="num">{allReplies(ids.length - 1)}</span>}
            </div>}
            <MessageItem id={id} highlight={id === a.messageId} prev={thread && i === 1 ? undefined : ids[i - 1]} editing={editing === id} />
          </Fragment>)}
        </MessageHost>}
    </div>
    <Reply channelId={a.channelId} rootId={a.replyTo} loaded={!!ids} onSent={onSent} onEscape={onEscape} />
  </div>
}
/** The root and the replies up to and past the one that matters. */
async function threadEnd(root: ID, seq: number, signal: AbortSignal): Promise<MessagePage> {
  const first = await api.get<MessagePage>(`/messages/${root}/thread`, { limit: 200 }, signal); let p = first
  while (p.hasNewer && p.messages.length && p.messages.at(-1)!.seq < seq) { const q = await api.get<MessagePage>(`/messages/${root}/thread`, { limit: 200, after: p.messages.at(-1)!.seq }, signal); if (!q.messages.length) break; p = { ...q, messages: [first.messages[0], ...p.messages.slice(-40).filter((m) => m.id !== root), ...q.messages], users: [...p.users, ...q.users] } }
  return p
}
