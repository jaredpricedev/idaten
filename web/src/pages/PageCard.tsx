// A page named in a message or in another page. Exported for the message list.
import { useEffect, useState } from 'react'
import { Link } from 'wouter'
import { FileText } from 'lucide-react'
import { api } from '@/api/client'
import type { ID, Page } from '@/api/types'
import { useStore, channelTitle } from '@/state/store'
import { on } from '@/state/socket'
import { ago } from '@/lib/time'
import './pages.css'

export function PageCard({ pageId }: { pageId: ID }) {
  const [page, setPage] = useState<Page | null | undefined>(undefined)
  const channel = useStore((s) => (page ? s.channels[page.channelId] : undefined))
  useEffect(() => {
    let live = true
    api.get<Page>('/pages/' + pageId).then((p) => live && setPage(p), () => live && setPage(null))
    const a = on('page.changed', (d: { page: Page }) => d.page.id === pageId && setPage(d.page))
    const b = on('page.deleted', (d: { id: ID }) => d.id === pageId && setPage(null))
    return () => { live = false; a(); b() }
  }, [pageId])
  if (page === undefined) return <div className="pg-card muted small">Loading page</div>
  if (!page) return <div className="pg-card muted small">This page was archived, or you cannot read its channel.</div>
  return <Link className="pg-card" href={`/c/${page.channelId}/pages/${page.id}`}>
    <span className="pg-emoji" aria-hidden>{page.emoji || <FileText size={16} />}</span>
    <span className="grow"><span className="pg-card-title truncate">{page.title}</span>
      <span className="muted small truncate">Page{channel ? ` in ${channelTitle(channel)}` : ''}, edited {ago(page.updatedAt)}</span></span>
  </Link>
}
