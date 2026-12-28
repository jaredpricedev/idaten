import { useCallback, useEffect, useRef, useState } from 'react'
import { useLocation } from 'wouter'
import { ArrowLeft, Plus } from 'lucide-react'
import { api, Failure, type List } from '@/api/client'
import type { ID, Page } from '@/api/types'
import { Button, Dialog, Empty, IconButton, Menu, Skeleton, ask, cx, toast } from '@/ui'
import { channelTitle, fetchChannel, useStore } from '@/state/store'
import { on } from '@/state/socket'
import { PageTree, TEMPLATES, type TreeActions } from './tree'
import { Doc, EmojiPick } from './Doc'
import './pages.css'

export { PageCard } from './PageCard'
export { pageLinks } from './md'

export function PagesView({ channelId, pageId }: { channelId: ID; pageId?: ID }) {
  const channel = useStore((s) => s.channels[channelId])
  const [, go] = useLocation()
  const [pages, setPages] = useState<Page[] | null>(null)
  const [error, setError] = useState('')
  const [emojiFor, setEmojiFor] = useState<Page | null>(null)
  const [creating, setCreating] = useState(false)
  const initial = useRef(new Map<ID, string>())
  const canEdit = !!channel?.canPost && !channel.archivedAt
  const base = `/c/${channelId}/pages`

  const load = useCallback(async () => {
    setError('')
    try { const r = await api.get<List<Page>>(`/channels/${channelId}/pages`); setPages(r.items) }
    catch (e) { setError((e as Error).message) }
  }, [channelId])
  useEffect(() => { setPages(null); void load() }, [load])
  useEffect(() => { if (!channel) fetchChannel(channelId).catch((e) => setError((e as Failure).message)) }, [channelId, !!channel])
  useEffect(() => {
    const offs = [
      on('page.changed', (d: { page: Page }) => {
        setPages((l) => l && (d.page.channelId !== channelId ? l.filter((p) => p.id !== d.page.id) : [...l.filter((p) => p.id !== d.page.id), d.page]))
      }),
      on('page.deleted', (d: { id: ID; channelId: ID }) => { if (d.channelId === channelId) setPages((l) => l && l.filter((p) => p.id !== d.id)) }),
      on('hello', (d: { resumed: boolean }) => { if (!d.resumed) void load() }),
    ]
    return () => offs.forEach((f) => f())
  }, [channelId, load])

  const page = pages?.find((p) => p.id === pageId)
  const put = (p: Page) => setPages((l) => l && [...l.filter((x) => x.id !== p.id), p])

  const patch = async (p: Page, change: Partial<Page>) => {
    put({ ...p, ...change })
    try { put(await api.patch<Page>('/pages/' + p.id, change)) }
    catch (e) { put(p); toast((e as Error).message, { error: true }) }
  }
  const create = async (parentId: ID | null, template: string) => {
    setCreating(true)
    try {
      const p = await api.post<Page & { initialText?: string }>(`/channels/${channelId}/pages`, { title: '', parentId, template })
      if (p.initialText) initial.current.set(p.id, p.initialText)
      put(p); go(`${base}/${p.id}`)
    } catch (e) { toast((e as Error).message, { error: true }) }
    setCreating(false)
  }
  const actions: TreeActions = {
    open: (p) => go(`${base}/${p.id}`),
    create,
    move: (p, parentId, position) => void patch(p, { parentId, position }),
    rename: (p, title) => void patch(p, { title }),
    emoji: (p) => setTimeout(() => setEmojiFor(p), 0),
    archive: async (p) => {
      if (!(await ask({ title: `Archive “${p.title}”?`, body: 'It leaves the list and its link stops working. Subpages move up one level.', action: 'Archive page', danger: true }))) return
      try { await api.del('/pages/' + p.id); setPages((l) => l && l.filter((x) => x.id !== p.id)); if (p.id === pageId) go(base) }
      catch (e) { toast((e as Error).message, { error: true }) }
    },
  }
  const newButton = (label: string, primary?: boolean) => <Menu trigger={<Button small={!primary} kind={primary ? 'primary' : undefined} busy={creating}><Plus size={15} />{label}</Button>}
    items={TEMPLATES.map(([id, name]) => ({ label: name, onSelect: () => void create(null, id) }))} />

  const title = channel ? channelTitle(channel) : 'Channel'
  return <div className={cx('pg', pageId && 'has-page')}>
    <header className="view-head">
      <IconButton label={`Back to ${title}`} onClick={() => go('/c/' + channelId)}><ArrowLeft size={18} /></IconButton>
      <h1 className="truncate">{title}: pages</h1>
      {pageId && <Button small kind="quiet" className="pg-list-btn" onClick={() => go(base)}>All pages</Button>}
    </header>
    {error ? <Empty title="Pages did not load" action={<Button kind="primary" onClick={() => { setError(''); void load() }}>Try again</Button>}>{error}</Empty>
      : !pages ? <Skeleton />
      : <div className="pg-cols">
        <nav className="pg-side scroll" aria-label="Page list">
          {canEdit && <div className="pg-side-head">{newButton('New page')}</div>}
          {pages.length ? <PageTree pages={pages} current={pageId} canEdit={canEdit} actions={actions} /> : <p className="muted small pg-none">No pages yet.</p>}
        </nav>
        <div className="pg-main">
          {page ? <Doc page={page} canEdit={canEdit} initialText={initial.current.get(page.id)} onPatch={(c) => void patch(page, c)} />
            : pageId ? <Empty title="That page is not here" action={<Button onClick={() => go(base)}>Show all pages</Button>}>It may have been archived or moved to another channel.</Empty>
            : pages.length ? <Empty title="Pick a page">Choose one from the list to read or edit it.</Empty>
            : <Empty title="Write it down once" action={canEdit ? newButton('New page', true) : undefined}>Pages hold the runbooks, notes and decisions that should not scroll away in chat. Everyone in the channel edits the same copy, live.</Empty>}
        </div>
      </div>}
    <Dialog open={!!emojiFor} onClose={() => setEmojiFor(null)} title="Page emoji" width={340}>
      {emojiFor && <EmojiPick value={emojiFor.emoji} onPick={(e) => { void patch(emojiFor, { emoji: e }); setEmojiFor(null) }} />}
    </Dialog>
  </div>
}
