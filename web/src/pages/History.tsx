import { useCallback, useEffect, useState } from 'react'
import * as Y from 'yjs'
import { api, type List } from '@/api/client'
import type { ID, PageVersion } from '@/api/types'
import { Button, Dialog, Empty, Skeleton, ask, toast } from '@/ui'
import { displayName, need, useStore } from '@/state/store'
import { full, stamp } from '@/lib/time'
import { fromB64, type PageSync } from './sync'

/** The text of a stored version, rebuilt from its updates. */
function textOf(updates: string[]) {
  const d = new Y.Doc()
  for (const u of updates) Y.applyUpdate(d, fromB64(u))
  const s = d.getText('body').toString()
  d.destroy()
  return s
}

/** Replace only what differs, so people editing elsewhere in the page keep their places. */
export function replaceText(text: Y.Text, next: string) {
  const now = text.toString()
  let a = 0, b = 0
  while (a < now.length && a < next.length && now[a] === next[a]) a++
  while (b < now.length - a && b < next.length - a && now[now.length - 1 - b] === next[next.length - 1 - b]) b++
  text.doc!.transact(() => { text.delete(a, now.length - a - b); text.insert(a, next.slice(a, next.length - b)) })
}

export function History({ pageId, sync, canEdit, onClose }: { pageId: ID; sync: PageSync; canEdit: boolean; onClose: () => void }) {
  const [list, setList] = useState<PageVersion[] | null>(null)
  const [error, setError] = useState('')
  const [open, setOpen] = useState<{ id: ID; text: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const users = useStore((s) => s.users)

  const load = useCallback(async () => {
    setError('')
    try {
      const r = await api.get<List<PageVersion>>(`/pages/${pageId}/versions`)
      need(r.items.map((v) => v.userId)); setList(r.items)
    } catch (e) { setError((e as Error).message) }
  }, [pageId])
  useEffect(() => { void load() }, [load])

  const show = async (id: ID) => {
    try { const v = await api.get<{ updates: string[] }>(`/pages/${pageId}/versions/${id}`); setOpen({ id, text: textOf(v.updates) }) }
    catch (e) { toast((e as Error).message, { error: true }) }
  }
  const keepNow = async () => {
    setBusy(true)
    try { await sync.flush(); await api.post(`/pages/${pageId}/versions`); await load() }
    catch (e) { toast((e as Error).message, { error: true }) }
    setBusy(false)
  }
  const restore = async () => {
    if (!open || !(await ask({ title: 'Restore this version?', body: 'The page text goes back to this version. The text you have now is saved as a version first, so you can return to it.', action: 'Restore version' }))) return
    try {
      await sync.flush()
      await api.post(`/pages/${pageId}/versions`)
      replaceText(sync.text, open.text)
      toast('Version restored'); onClose()
    } catch (e) { toast((e as Error).message, { error: true }) }
  }

  return <Dialog open onClose={onClose} title="Version history" width={820}
    footer={<>{canEdit && <Button onClick={keepNow} busy={busy}>Save a version now</Button>}<span className="grow" />{open && canEdit && <Button kind="primary" onClick={restore}>Restore this version</Button>}</>}>
    {error ? <Empty title="History did not load" action={<Button onClick={load}>Try again</Button>}>{error}</Empty>
      : !list ? <Skeleton lines={4} />
      : !list.length ? <p className="muted">No versions yet. One is kept automatically every ten minutes of editing.</p>
      : <div className="pg-history">
        <ul className="pg-versions scroll" aria-label="Versions">{list.map((v) => <li key={v.id}>
          <button type="button" className="menu-item" aria-current={open?.id === v.id} onClick={() => show(v.id)} title={full(v.createdAt)}>
            <span className="grow truncate">{stamp(v.createdAt)}, {v.userId ? displayName(users[v.userId]) : 'unknown'}</span>
          </button></li>)}</ul>
        {open ? <pre className="pg-version-text scroll" tabIndex={0} aria-label="Text of the selected version">{open.text || '(empty page)'}</pre> : <p className="muted">Pick a version to read it.</p>}
      </div>}
  </Dialog>
}
