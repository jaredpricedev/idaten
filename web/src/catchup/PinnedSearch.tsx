import { useEffect, useState, type RefObject } from 'react'
import { Pin, PinOff } from 'lucide-react'
import { savePrefs, useMe, useStore } from '@/state/store'
import { on } from '@/state/socket'
import { openPin } from '@/shell/personal'
import { pins } from '@/shell/shortcuts'
import { fail } from '@/shell/hooks'
import { Button, IconButton, toast } from '@/ui'

export function PinnedSearches() {
  const list = pins(useMe().prefs)
  const teams = useStore((s) => s.teams)
  if (!list.length) return null
  return <section><h2>Pinned searches</h2>{list.map((p, i) => <div key={i} className="find-old">
    <button className="sh-pick grow" onClick={() => openPin(p)}><Pin size={16} aria-hidden /><span className="truncate">{p.q}</span>
      {p.teamId && <span className="small muted truncate">{teams[p.teamId]?.name ?? 'Unavailable team'}</span>}
    </button>
    <IconButton small label={'Unpin ' + p.q} onClick={() => void savePrefs({ pinnedQueries: list.filter((_, j) => j !== i) }).catch(fail)}><PinOff size={15} /></IconButton>
  </div>)}</section>
}

export function PinSearch({ q, teamId, reload, box, paged }: { q: string; teamId?: string; reload: () => void; box: RefObject<HTMLDivElement | null>; paged: boolean }) {
  const list = pins(useMe().prefs), index = list.findIndex((p) => p.q === q && p.teamId === teamId)
  const [dirty, setDirty] = useState(false), pinned = index >= 0
  // Let the server evaluate the query, including permissions and full-text ranking. Coalesce bursts
  // without resetting a reader who is partway through the results or paging through older messages.
  useEffect(() => {
    if (!pinned) return
    let timeout = 0
    const refresh = () => {
      timeout = 0
      if (document.hidden) return
      if (paged || (box.current?.scrollTop ?? 0) > 40) setDirty(true)
      else { setDirty(false); reload() }
    }
    const schedule = () => { if (!timeout) timeout = window.setTimeout(refresh, 1800) }
    const off = ['message.new', 'message.updated', 'message.deleted', 'saved.changed', 'hello'].map((event) => on(event, schedule))
    document.addEventListener('visibilitychange', schedule)
    return () => { off.forEach((stop) => stop()); clearTimeout(timeout); document.removeEventListener('visibilitychange', schedule) }
  }, [pinned, reload, box, paged])
  function change() {
    if (!pinned && list.length >= 10) return toast('Unpin one of your ten searches to make room.')
    if (!pinned && q.length > 300) return toast('Shorten this query to 300 characters to pin it.')
    void savePrefs({ pinnedQueries: pinned ? list.filter((_, i) => i !== index) : [{ q, teamId }, ...list] }).catch(fail)
  }
  return <div className="find-pin">
    <Button small kind="quiet" onClick={change} aria-pressed={pinned}>{pinned ? <PinOff size={15} /> : <Pin size={15} />}{pinned ? 'Unpin search' : 'Pin search'}</Button>
    {pinned && (dirty ? <Button small onClick={() => { setDirty(false); if (box.current) box.current.scrollTop = 0; reload() }}>Refresh results</Button> : <span className="muted small">Updates while open</span>)}
  </div>
}
