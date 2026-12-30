import { address } from '@/lib/host'
import { useState } from 'react'
import { api } from '@/api/client'
import type { Page } from '@/api/types'
import { Button, Dialog, Field, Select, TextArea, toast } from '@/ui'
import { channelTitle, useStore } from '@/state/store'

export const pagePath = (p: Pick<Page, 'id' | 'channelId'>) => `/c/${p.channelId}/pages/${p.id}`

export function ShareDialog({ page, onClose }: { page: Page; onClose: () => void }) {
  const channels = useStore((s) => s.channels)
  const list = Object.values(channels).filter((c) => c.canPost && !c.archivedAt).sort((a, b) => channelTitle(a).localeCompare(channelTitle(b)))
  const [to, setTo] = useState(channels[page.channelId]?.canPost ? page.channelId : list[0]?.id ?? '')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const share = async () => {
    setBusy(true)
    const link = `[${page.title.replace(/[[\]]/g, '')}](${address(pagePath(page))})`
    try {
      await api.post(`/channels/${to}/messages`, { body: note.trim() ? `${note.trim()}\n${link}` : link, clientId: crypto.randomUUID() })
      toast('Page shared'); onClose()
    } catch (e) { toast((e as Error).message, { error: true }); setBusy(false) }
  }
  return <Dialog open onClose={onClose} title="Share to a channel" onSubmit={share}
    footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" busy={busy} disabled={!to}>Share page</Button></>}>
    <Field label="Channel" hint={to !== page.channelId ? 'Only people who can read this page’s own channel can open the link.' : undefined}>
      {(a) => <Select {...a} value={to} onChange={(e) => setTo(e.target.value)}>{list.map((c) => <option key={c.id} value={c.id}>{channelTitle(c)}</option>)}</Select>}</Field>
    <Field label="Message (optional)">{(a) => <TextArea {...a} rows={3} value={note} onChange={(e) => setNote(e.target.value)} />}</Field>
  </Dialog>
}
