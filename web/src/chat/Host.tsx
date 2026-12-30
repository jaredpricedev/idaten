// Everything a list of messages shares: one context menu, one emoji picker, keys, copying and small dialogs.
import * as C from '@radix-ui/react-context-menu'
import * as P from '@radix-ui/react-popover'
import { AlarmClock, Bell, BellOff, Bookmark, BookmarkMinus, CircleCheck, ClipboardList, Copy, CornerUpRight, Eye, Forward, History, Link2, ListTodo, MailOpen, MessageSquareReply, MoveRight, Pencil, Pin, PinOff, SmilePlus, SquareKanban, Stamp, Trash2 } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ClipboardEvent, type KeyboardEvent, type MouseEvent, type PointerEvent, type ReactNode } from 'react'
import { api } from '@/api/client'
import type { ID, Run } from '@/api/types'
import { EmojiPicker } from '@/lib/emoji'
import { toMarkdown } from '@/lib/markdown'
import { clock, dayName } from '@/lib/time'
import { openDialog } from '@/state/panel'
import { displayName, followThread, get, myTeamIn, useStore, type LocalMessage } from '@/state/store'
import { Button, Dialog, Field, Input, Spinner, toast, edge } from '@/ui'
import { useMedia } from '@/shell/hooks'
import { HostCtx, type Host } from './Row'
import { canDelete, canEdit, canMove, copyBody, copyLink, fail, isWaiting, localInput, openThread, remind, remindTimes, remove, setMark, togglePin, toggleReaction, toggleSaved, unreadFrom, whenText } from './actions'

const rowOf = (t: EventTarget | null) => (t as HTMLElement | null)?.closest?.<HTMLElement>('[data-mid]') ?? null
export const focusRow = (item: Element | null | undefined) => { const r = item?.querySelector<HTMLElement>(':scope > [data-row]'); r?.focus({ preventScroll: true }); r?.scrollIntoView({ block: 'nearest' }) }

export function MessageHost({ place, editing, setEditing, toComposer, children }: { place: Host['place']; editing: ID | null; setEditing: (id: ID | null) => void; toComposer: () => void; children: ReactNode }) {
  const [menu, setMenu] = useState<ID | null>(null), [pick, setPick] = useState<ID | null>(null), [later, setLater] = useState<ID | null>(null), [run, setRun] = useState<ID | null>(null)
  const root = useRef<HTMLDivElement>(null), anchor = useRef<{ getBoundingClientRect(): DOMRect }>({ getBoundingClientRect: () => new DOMRect() }), back = useRef<ID | null>(null), next = useRef<(() => void) | null>(null)
  const item = (id: ID | null) => (id ? root.current?.querySelector(`[data-mid="${id}"]`) : null)
  const touchMenu = useMedia('(hover: none)')
  const host = useMemo<Host>(() => ({
    place, touchMenu, edit: setEditing,
    pick(id, el) { const at = el.getBoundingClientRect(); anchor.current = { getBoundingClientRect: () => at }; // the button may be gone once the picker has the focus
      back.current = id; setPick(id) },
    menu(id, el) { const r = el.getBoundingClientRect(); setMenu(id); el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left, clientY: r.bottom + 2 })) },
  }), [place, touchMenu, setEditing])
  const m = useStore((s) => (menu ? s.messages[menu] : undefined))

  const context = (e: MouseEvent) => {
    const row = rowOf(e.target), msg = row && get().messages[row.dataset.mid!]; const sel = document.getSelection(); const t = e.target as HTMLElement
    // Selected text, links and fields keep the browser's own menu.
    if (!msg || msg.kind === 'system' || isWaiting(msg) || msg.deletedAt || (e.isTrusted && ((sel && !sel.isCollapsed && row!.contains(sel.anchorNode)) || t.closest('a[target], textarea, input, img')))) { e.stopPropagation(); if (e.isTrusted) return; e.preventDefault(); return }
    back.current = msg.id; setMenu(msg.id)
  }
  // A long press opens the same menu; Radix times it, so the message is noted when the finger lands.
  const touch = (e: PointerEvent) => { if (e.pointerType === 'mouse') return; const id = rowOf(e.target)?.dataset.mid, msg = id && get().messages[id]; if (!msg || msg.kind === 'system' || isWaiting(msg) || msg.deletedAt || (e.target as HTMLElement).closest('textarea, input, audio, video')) { e.stopPropagation(); return } back.current = msg.id; setMenu(msg.id) }
  const keys = (e: KeyboardEvent) => {
    const t = e.target as HTMLElement; if (!t.matches('[data-row]') || e.ctrlKey || e.metaKey || e.altKey) return
    const row = rowOf(t)!, msg = get().messages[row.dataset.mid!]; if (!msg) return
    const go = (d: 1 | -1) => { let n: Element | null = row; do n = d > 0 ? n!.nextElementSibling : n!.previousElementSibling; while (n && !n.querySelector(':scope > [data-row]')); if (n) focusRow(n); else if (d > 0) toComposer() }
    const live = !isWaiting(msg) && !msg.deletedAt && msg.kind !== 'system'
    const act: Record<string, (() => void) | false> = {
      ArrowUp: () => go(-1), ArrowDown: () => go(1), Escape: toComposer,
      r: live && (() => openThread(msg)), Enter: live && (() => openThread(msg)), e: live && (() => host.pick(msg.id, t)), s: live && (() => void toggleSaved(msg)), p: live && (() => void togglePin(msg)), d: live && !msg.burnSeconds && !!get().channels[msg.channelId]?.canPost && (() => void setMark(msg, msg.props.mark?.kind === 'decision' ? null : 'decision')), v: canMove(msg, get().channels[msg.channelId]) && (() => openDialog({ kind: 'move', messageId: msg.id })), m: live && place === 'channel' && (() => void unreadFrom(msg)), Delete: canDelete(msg, get().channels[msg.channelId]) && (() => void remove(msg)),
    }
    const f = act[e.key]; if (f) { e.preventDefault(); e.stopPropagation(); f() }
  }

  const s = get(), ch = m && s.channels[m.channelId], team = myTeamIn(ch), mark = m?.props.mark, may = !!ch?.canPost && !m?.burnSeconds
  const following = useStore((x) => (m ? x.threadInfo[m.rootId ?? m.id]?.following : undefined))
  const I = ({ icon, label, run: f, keyHint, danger }: { icon: ReactNode; label: string; run: () => void; keyHint?: string; danger?: boolean }) => <C.Item className={'menu-item' + (danger ? ' danger' : '')} onSelect={f}>{icon}<span className="grow">{label}</span>{keyHint && <kbd>{keyHint}</kbd>}</C.Item>
  // Dialogs and pickers open after the menu has let go of the focus.
  const after = (f: () => void) => () => { next.current = f }
  return <HostCtx.Provider value={host}><C.Root onOpenChange={(o) => { if (!o) setTimeout(() => setMenu(null), 150) }}>
    <C.Trigger asChild><div className="host" ref={root} onContextMenuCapture={context} onPointerDownCapture={touch} onKeyDown={keys} onCopy={copySelection}>{children}</div></C.Trigger>
    <C.Portal><C.Content className="menu" collisionPadding={edge()} onCloseAutoFocus={(e) => { e.preventDefault(); const f = next.current; next.current = null; if (f) f(); else if (document.activeElement === document.body) focusRow(item(back.current)) }}>{m && <>
      <I icon={<SmilePlus size={16} />} label="React" keyHint="E" run={after(() => host.pick(m.id, item(m.id)?.querySelector<HTMLElement>('.msg-main') ?? root.current!))} />
      {place === 'channel' && <I icon={<MessageSquareReply size={16} />} label="Reply in thread" keyHint="R" run={() => openThread(m)} />}
      <I icon={m.saved ? <BookmarkMinus size={16} /> : <Bookmark size={16} />} label={m.saved ? 'Remove from saved' : 'Save for later'} keyHint="S" run={() => void toggleSaved(m)} />
      <C.Sub><C.SubTrigger className="menu-item"><AlarmClock size={16} /><span className="grow">Remind me</span><span aria-hidden>›</span></C.SubTrigger><C.Portal><C.SubContent className="menu" collisionPadding={edge()}>
        {remindTimes().map(([l, d]) => <C.Item key={l} className="menu-item" onSelect={() => void remind(m, d)}>{l}</C.Item>)}<C.Item className="menu-item" onSelect={after(() => setLater(m.id))}>Choose a time</C.Item></C.SubContent></C.Portal></C.Sub>
      {place === 'channel' && <I icon={<MailOpen size={16} />} label="Mark unread from here" keyHint="M" run={() => void unreadFrom(m)} />}
      <I icon={following ? <BellOff size={16} /> : <Bell size={16} />} label={following ? 'Stop following the thread' : 'Follow the thread'} run={() => { followThread(m.rootId ?? m.id, !following).then(() => toast(following ? 'You no longer follow this thread.' : 'You follow this thread now.'), fail) }} />
      <C.Separator className="menu-sep" />
      <I icon={m.pinnedAt ? <PinOff size={16} /> : <Pin size={16} />} label={m.pinnedAt ? 'Unpin' : 'Pin to channel'} keyHint="P" run={() => void togglePin(m)} />
      {may && m.rootId && mark?.kind !== 'answer' && <I icon={<CircleCheck size={16} />} label="Mark as the answer" run={() => void setMark(m, 'answer')} />}
      {may && !mark && <I icon={<Stamp size={16} />} label="Mark as a decision" keyHint="D" run={() => void setMark(m, 'decision')} />}
      {may && mark?.kind === 'decision' && <I icon={<Stamp size={16} />} label={mark.ended ? 'This decision stands again' : 'This decision no longer stands'} run={() => void setMark(m, 'decision', !mark.ended)} />}
      {may && mark && <I icon={mark.kind === 'answer' ? <CircleCheck size={16} /> : <Stamp size={16} />} label={mark.kind === 'answer' ? 'Not the answer' : 'Not a decision'} run={() => void setMark(m, null)} />}
      {ch?.receiptsSince != null && m.seq > ch.receiptsSince && (place === 'channel' || !m.rootId) && <I icon={<Eye size={16} />} label="Who has read this" run={after(() => openDialog({ kind: 'readers', messageId: m.id }))} />}
      <C.Sub><C.SubTrigger className="menu-item"><CornerUpRight size={16} /><span className="grow">Send or move</span><span aria-hidden>›</span></C.SubTrigger><C.Portal><C.SubContent className="menu" collisionPadding={edge()}>
        <I icon={<Forward size={16} />} label="Forward a copy" run={after(() => openDialog({ kind: 'forward', messageId: m.id }))} />
        {canMove(m, ch) && <I icon={<MoveRight size={16} />} label="Move or split" keyHint="V" run={after(() => openDialog({ kind: 'move', messageId: m.id }))} />}
        {s.settings?.jiraEnabled && !m.burnSeconds && <I icon={<SquareKanban size={16} />} label="Create Jira issue" run={after(() => openDialog({ kind: 'jira-create', messageId: m.id, channelId: m.channelId, summary: m.body.split('\n')[0].slice(0, 200) }))} />}
        {team && !m.burnSeconds && <I icon={<ListTodo size={16} />} label="Add to a run timeline" run={after(() => setRun(m.id))} />}</C.SubContent></C.Portal></C.Sub>
      <C.Separator className="menu-sep" />
      {!m.burned && m.body && <I icon={<Copy size={16} />} label="Copy text" run={() => void copyBody(m)} />}
      <I icon={<Link2 size={16} />} label="Copy link" run={() => void copyLink(m.id)} />
      {(canEdit(m) || canDelete(m, s.channels[m.channelId]) || m.editedAt) && <C.Separator className="menu-sep" />}
      {canEdit(m) && <I icon={<Pencil size={16} />} label="Edit" run={after(() => setEditing(m.id))} />}
      {m.editedAt && (m.userId === s.me?.id || s.channels[m.channelId]?.canManage) && <I icon={<History size={16} />} label="View edit history" run={after(() => openDialog({ kind: 'revisions', messageId: m.id }))} />}
      {canDelete(m, s.channels[m.channelId]) && <I icon={<Trash2 size={16} />} label="Delete" danger run={after(() => void remove(m))} />}
    </>}</C.Content></C.Portal></C.Root>
    <P.Root open={!!pick} onOpenChange={(o) => !o && setPick(null)}><P.Anchor virtualRef={anchor} /><P.Portal><P.Content className="menu" side="bottom" align="end" sideOffset={5} collisionPadding={edge()} aria-label="Choose a reaction" onCloseAutoFocus={(e) => { e.preventDefault(); if (!editing) focusRow(item(back.current)) }}><EmojiPicker onPick={(n) => { const id = pick!; setPick(null); toggleReaction(id, n) }} /></P.Content></P.Portal></P.Root>
    {later && <When title="Remind me" action="Set reminder" onClose={() => setLater(null)} onPick={(d) => { const x = get().messages[later]; setLater(null); if (x) void remind(x, d) }} />}
    {run && <AddToRun m={get().messages[run]} onClose={() => setRun(null)} />}
  </HostCtx.Provider>
}

export function When({ title, action, onClose, onPick }: { title: string; action: string; onClose: () => void; onPick: (d: Date) => void }) {
  const [v, setV] = useState(() => localInput(new Date(Date.now() + 3600000))); const d = new Date(v), ok = +d > Date.now()
  return <Dialog open onClose={onClose} title={title} width={400} onSubmit={() => ok && onPick(d)} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" disabled={!ok}>{action}</Button></>}>
    <Field label="Date and time" hint={ok ? `${whenText(d)[0].toUpperCase()}${whenText(d).slice(1)}, your time` : undefined} error={ok ? undefined : 'Choose a time in the future.'}>{(a) => <Input {...a} type="datetime-local" value={v} min={localInput(new Date())} onChange={(e) => setV(e.target.value)} />}</Field></Dialog>
}

function AddToRun({ m, onClose }: { m?: LocalMessage; onClose: () => void }) {
  const [runs, setRuns] = useState<Run[]>(), [error, setError] = useState(''), team = m && myTeamIn(get().channels[m.channelId])
  const load = () => { setError(''); api.get<{ items: Run[] }>(`/teams/${team}/runs`, { status: 'active' }).then((r) => setRuns(r.items.sort((a, b) => Number(b.channelId === m!.channelId) - Number(a.channelId === m!.channelId))), (e) => setError(e.message)) }
  useEffect(load, [team]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!m) return null
  const add = async (r: Run) => { try { await api.post(`/runs/${r.id}/timeline`, { messageId: m.id }); toast(`Added to the timeline of ${r.name}.`); onClose() } catch (e) { fail(e) } }
  return <Dialog open onClose={onClose} title="Add to a run timeline" width={440}>{error ? <><p className="error" role="alert">{error}</p><Button onClick={load}>Try again</Button></> : !runs ? <Spinner /> : runs.length ? <div>{runs.map((r) => <button key={r.id} type="button" className="menu-item" onClick={() => void add(r)}><ClipboardList size={16} /><span className="grow truncate">{r.name}</span>{r.channelId === m.channelId && <span className="muted small">this channel</span>}</button>)}</div> : <><p>No run is active in this team.</p><Button kind="primary" onClick={() => { onClose(); openDialog({ kind: 'run-start', messageId: m.id }) }}>Start a run from this message</Button></>}</Dialog>
}

/** Copies Markdown: the exact source when a whole message is selected, a rebuilt piece otherwise, names and times when several are. */
function copySelection(e: ClipboardEvent) {
  const sel = document.getSelection(); if (!sel || sel.isCollapsed || (e.target as HTMLElement).closest('textarea, input')) return
  const range = sel.getRangeAt(0), box = e.currentTarget as HTMLElement
  const parts = [...box.querySelectorAll<HTMLElement>('.msg')].filter((r) => range.intersectsNode(r)).flatMap((r) => {
    const m = get().messages[rowOf(r)!.dataset.mid!], src = r.querySelector('[data-src]'); if (!m || !src || !range.intersectsNode(src)) return []
    const c = range.cloneRange(), inner = document.createRange(); inner.selectNodeContents(src)
    if (c.compareBoundaryPoints(Range.START_TO_START, inner) < 0) c.setStart(inner.startContainer, inner.startOffset); if (c.compareBoundaryPoints(Range.END_TO_END, inner) > 0) c.setEnd(inner.endContainer, inner.endOffset)
    const whole = c.toString().trim() === inner.toString().trim(); if (whole) return c.toString().trim() ? [{ m, text: m.body }] : []
    let node: Node = c.cloneContents(); const pre = (c.commonAncestorContainer instanceof Element ? c.commonAncestorContainer : c.commonAncestorContainer.parentElement)?.closest('pre, code'); if (pre) return [{ m, text: c.toString() }]
    const li = (c.commonAncestorContainer as Element).nodeName; if (li === 'UL' || li === 'OL' || li === 'TABLE' || li === 'TBODY') { const w = document.createElement(li === 'TBODY' ? 'TABLE' : li); w.append(node); node = w }
    return [{ m, text: toMarkdown(node).trim() }] })
  if (!parts.length) return
  const text = parts.length === 1 ? parts[0].text : parts.map(({ m, text: t }) => `${m.props.overrideName || displayName(get().users[m.userId])}, ${dayName(m.createdAt)} ${clock(m.createdAt)}\n${t}`).join('\n\n')
  e.preventDefault(); e.clipboardData.setData('text/plain', text)
}
