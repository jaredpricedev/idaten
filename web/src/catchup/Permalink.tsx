import { useEffect } from 'react'
import { useLocation } from 'wouter'
import { api } from '@/api/client'
import type { ID, Message } from '@/api/types'
import { Button, Empty } from '@/ui'
import { get, putMessages } from '@/state/store'
import { openPanel } from '@/state/panel'
import { useLoad, Wait } from '@/shell/hooks'

/** /m/{id} goes to the message where it was said: its place in the channel, and its thread when it is a reply. */
export function Permalink({ id }: { id: ID }) {
  const [, nav] = useLocation(); const l = useLoad(async (s) => { const m = get().messages[id] ?? (await api.get<Message>('/messages/' + id, undefined, s)); if (!get().messages[id]) putMessages([m]); return m }, [id])
  useEffect(() => { const m = l.data; if (!m) return; nav(`/c/${m.channelId}?m=${m.rootId ?? m.id}`, { replace: true }); if (m.rootId) openPanel({ kind: 'thread', rootId: m.rootId, focusId: m.id }) }, [l.data, nav])
  if (!l.error) return <Wait />
  return <Empty title="This message is not available" action={<Button onClick={() => nav('/catch-up')}>Go to Catch up</Button>}>It was deleted, or it is in a channel you are not in.</Empty>
}
