import { address } from '@/lib/host'
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { BookOpen, Columns2, History as HistoryIcon, Link2, ListTree, PencilLine, Share2, SmilePlus } from 'lucide-react'
import { api } from '@/api/client'
import type { Page } from '@/api/types'
import { Avatar, Button, Empty, IconButton, Popover, Skeleton, cx, toast } from '@/ui'
import { displayName, need, useMe, useStore } from '@/state/store'
import { ago } from '@/lib/time'
import { PageSync } from './sync'
import { Editor, type EditorHandle } from './Editor'
import { Reader } from './Reader'
import { History } from './History'
import { ShareDialog, pagePath } from './share'
import { scan } from './md'

type Mode = 'write' | 'split' | 'read'
const remembered = (): Mode => { try { const m = localStorage.getItem('idaten.pageMode'); if (m === 'write' || m === 'split' || m === 'read') return m } catch { /* private window */ } return 'write' }
const EMOJI = ['📄', '📘', '📋', '✅', '🚨', '🛠️', '🧭', '🔐', '📦', '🧪', '🗓️', '💡']

export function EmojiPick({ value, onPick }: { value: string; onPick: (e: string) => void }) {
  const [own, setOwn] = useState('')
  return <div className="pg-emojis">
    <div role="group" aria-label="Page emoji">{EMOJI.map((e) => <button key={e} type="button" className="icon-btn" aria-pressed={e === value} aria-label={e} onClick={() => onPick(e)}>{e}</button>)}</div>
    <form onSubmit={(ev) => { ev.preventDefault(); if (own.trim()) onPick(own.trim()) }}>
      <input className="input" aria-label="Another emoji" placeholder="Another" value={own} maxLength={8} onChange={(e) => setOwn(e.target.value)} />
      <Button small type="submit">Use</Button>
    </form>
    {value && <Button small kind="quiet" onClick={() => onPick('')}>Remove emoji</Button>}
  </div>
}

export function Doc({ page, canEdit, initialText, onPatch }: { page: Page; canEdit: boolean; initialText?: string; onPatch: (p: Partial<Page>) => void }) {
  const me = useMe()
  const [sync, setSync] = useState<PageSync | null>(null)
  useEffect(() => {
    const s = new PageSync(page.id, { id: me.id, name: displayName(me) }, canEdit, initialText)
    setSync(s)
    return () => s.destroy()
  }, [page.id, me.id])
  useEffect(() => { sync?.setCanEdit(canEdit) }, [sync, canEdit])
  return sync && sync.pageId === page.id ? <Open key={page.id} sync={sync} page={page} canEdit={canEdit} onPatch={onPatch} /> : <Skeleton />
}

function useText(sync: PageSync) {
  const [text, setText] = useState(() => sync.text.toString())
  useEffect(() => {
    let t = 0
    const take = () => { if (!t) t = window.setTimeout(() => { t = 0; setText(sync.text.toString()) }, 120) }
    setText(sync.text.toString())
    sync.text.observe(take)
    return () => { sync.text.unobserve(take); clearTimeout(t) }
  }, [sync])
  return text
}

function Open({ sync, page, canEdit, onPatch }: { sync: PageSync; page: Page; canEdit: boolean; onPatch: (p: Partial<Page>) => void }) {
  const st = useSyncExternalStore(sync.subscribe, sync.snapshot)
  const text = useText(sync)
  const [mode, setMode] = useState<Mode>(remembered)
  const [dialog, setDialog] = useState<'history' | 'share' | null>(null)
  const [outlineOpen, setOutline] = useState(false)
  const [emojiOpen, setEmoji] = useState(false)
  const [title, setTitle] = useState(page.title)
  const editor = useRef<EditorHandle | null>(null)
  const root = useRef<HTMLElement>(null)
  const users = useStore((s) => s.users)
  const headings = useMemo(() => scan(text).headings, [text])
  const shown: Mode = canEdit ? mode : 'read'

  useEffect(() => setTitle(page.title), [page.title])
  useEffect(() => need([page.updatedBy, ...st.peers.map((p) => p.userId)]), [page.updatedBy, st.peers])
  const choose = (m: Mode) => { setMode(m); try { localStorage.setItem('idaten.pageMode', m) } catch { /* private window */ } }
  const rename = () => { const t = title.trim(); if (t && t !== page.title) onPatch({ title: t }); else setTitle(page.title) }
  const jump = (i: number) => {
    setOutline(false)
    requestAnimationFrame(() => {
      if (shown !== 'read') editor.current?.reveal(headings[i].line)
      if (shown !== 'write') root.current?.querySelectorAll('.pg-read :is(h1,h2,h3,h4,h5,h6)')[i]?.scrollIntoView({ block: 'start' })
    })
  }
  const copyLink = () => navigator.clipboard.writeText(address(pagePath(page))).then(() => toast('Link copied'), () => toast('The browser blocked copying. Copy the address bar instead.', { error: true }))
  const task = (pos: number, done: boolean) => { if (sync.text.toString().length > pos) sync.doc.transact(() => { sync.text.delete(pos, 1); sync.text.insert(pos, done ? 'x' : ' ') }) }

  if (st.phase === 'loading') return <Skeleton />
  if (st.phase === 'failed') return <Empty title="This page did not load" action={<Button kind="primary" onClick={() => sync.load()}>Try again</Button>}>{st.error}</Empty>

  const status = st.blocked ? `Not saved: ${st.blocked}` : st.unsent ? (navigator.onLine ? 'Saving' : 'Offline. Changes are kept on this device.') : 'Saved'
  const outline = <nav aria-label="Outline" className="pg-outline">
    {headings.length ? <ul>{headings.map((h, i) => <li key={i}><button type="button" className="menu-item" style={{ paddingLeft: 9 + (h.level - 1) * 12 }} onClick={() => jump(i)}><span className="truncate">{h.text}</span></button></li>)}</ul>
      : <p className="muted small">Headings appear here as you write them.</p>}
  </nav>

  return <article className="pg-doc" ref={root}>
    <header className="pg-doc-head">
      <div className="pg-title">
        {canEdit ? <Popover open={emojiOpen} onOpenChange={setEmoji} trigger={<button type="button" className="icon-btn pg-emoji-btn" aria-label="Change page emoji">{page.emoji || <SmilePlus size={18} />}</button>}>
          <EmojiPick value={page.emoji} onPick={(e) => { setEmoji(false); onPatch({ emoji: e }) }} /></Popover>
          : page.emoji && <span className="pg-emoji-btn" aria-hidden>{page.emoji}</span>}
        <input aria-label="Page title" value={title} readOnly={!canEdit} maxLength={200} onChange={(e) => setTitle(e.target.value)} onBlur={rename}
          onKeyDown={(e) => { if (e.key === 'Enter') { e.currentTarget.blur(); editor.current?.reveal(0) } if (e.key === 'Escape') setTitle(page.title) }} />
      </div>
      <div className="pg-bar">
        <span className={cx('pg-status small', st.blocked ? 'bad' : 'muted')} role="status">{status}</span>
        <span className="muted small pg-edited truncate">Edited {ago(page.updatedAt)}{page.updatedBy && users[page.updatedBy] ? ` by ${displayName(users[page.updatedBy])}` : ''}</span>
        <span className="grow" />
        {!!st.peers.length && <ul className="pg-peers" aria-label="Also here">{st.peers.slice(0, 5).map((p) => <li key={p.client} title={p.name} style={{ borderColor: p.color }}><Avatar user={users[p.userId] ?? { id: p.userId, username: p.name, displayName: p.name, avatarFileId: null }} size={22} /><span className="sr">{p.name}</span></li>)}</ul>}
        {canEdit && <div className="pg-modes" role="group" aria-label="View">
          <IconButton label="Write" aria-pressed={shown === 'write'} onClick={() => choose('write')}><PencilLine size={17} /></IconButton>
          <IconButton label="Write and read side by side" className="pg-split-btn" aria-pressed={shown === 'split'} onClick={() => choose('split')}><Columns2 size={17} /></IconButton>
          <IconButton label="Read" aria-pressed={shown === 'read'} onClick={() => choose('read')}><BookOpen size={17} /></IconButton>
        </div>}
        <Popover align="end" open={outlineOpen} onOpenChange={setOutline} trigger={<button type="button" className="icon-btn" aria-label="Outline" title="Outline"><ListTree size={17} /></button>}>{outline}</Popover>
        <IconButton label="Version history" onClick={() => setDialog('history')}><HistoryIcon size={17} /></IconButton>
        <IconButton label="Copy link" onClick={copyLink}><Link2 size={17} /></IconButton>
        <IconButton label="Share to channel" onClick={() => setDialog('share')}><Share2 size={17} /></IconButton>
      </div>
      {!canEdit && <p className="pg-note small muted">You can read this page. Editing needs permission to post in this channel.</p>}
    </header>
    <div className={cx('pg-body', shown)}>
      {shown !== 'read' && <Editor sync={sync} canEdit={canEdit} handle={editor} />}
      {shown !== 'write' && <div className="pg-read-wrap scroll"><Reader source={text} pageId={page.id} canEdit={canEdit} onTask={task} /></div>}
    </div>
    {dialog === 'history' && <History pageId={page.id} sync={sync} canEdit={canEdit} onClose={() => setDialog(null)} />}
    {dialog === 'share' && <ShareDialog page={page} onClose={() => setDialog(null)} />}
  </article>
}
