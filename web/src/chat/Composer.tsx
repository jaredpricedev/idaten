import { AtSign, Bold, CalendarClock, Check, ChevronDown, CircleAlert, Code, Eye, Flame, Italic, Link, List, ListOrdered, Paperclip, Quote, RotateCcw, SendHorizontal, Siren, Smile, SquareCode, Strikethrough, TriangleAlert, Type, X } from 'lucide-react'
import { memo, useCallback, useDeferredValue, useEffect, useImperativeHandle, useMemo, useRef, useState, type ReactNode, type Ref, type RefObject } from 'react'
import { navigate } from 'wouter/use-browser-location'
import { api } from '@/api/client'
import type { ID, Message, MyChannel } from '@/api/types'
import { bytes } from '@/lib/bytes'
import { EmojiPicker } from '@/lib/emoji'
import { Markdown, mentionsIn } from '@/lib/markdown'
import { openDialog, openPanel, type AppDialog } from '@/state/panel'
import { send as socketSend, useLink } from '@/state/socket'
import { delaySend, useDelayed } from '@/state/delayed'
import { get, channelTitle, displayName, draftKey, myTeamIn, saveDrafts, sendMessage, setDraft, useShared, useStore } from '@/state/store'
import { Button, IconButton, Menu, Popover, Spinner, cx, toast, type MenuEntry } from '@/ui'
import { FileIcon } from './Files'
import { AudienceLine } from './Audience'
import { Editor, teamCommands, type EditorHandle } from './Editor'
import { When } from './When'
import { NONE, addFiles, clearExtras, dropUp, retryUp, setExtras, useExtras, type Extras } from './compose'
import { fail, sendTimes, startCall, useMemberCount, whenText } from './actions'
import { mac } from '@/shell/nav'
import { nextMorning } from './morning'
import type { Mark } from './insert'

const MAX = 16000, WARN_ABOVE = 20, LARGE_PASTE = 1000
const FORMATS: [Mark, string, string, ReactNode][] = [['bold', 'Bold', 'B', <Bold size={16} />], ['italic', 'Italic', 'I', <Italic size={16} />], ['strike', 'Strike through', 'Shift+X', <Strikethrough size={16} />], ['code', 'Code', 'E', <Code size={16} />], ['block', 'Code block', 'Shift+C', <SquareCode size={16} />], ['quote', 'Quote', 'Shift+9', <Quote size={16} />], ['list', 'List', 'Shift+8', <List size={16} />], ['numbers', 'Numbered list', 'Shift+7', <ListOrdered size={16} />], ['link', 'Link', 'Shift+L', <Link size={16} />]]
const BURNS: [string, number][] = [['30 seconds', 30], ['1 minute', 60], ['5 minutes', 300], ['1 hour', 3600]]

/** What a slash command asks the interface to open. */
function follow(open: string, channelId: ID, rootId: ID | null) {
  const [a, b, ...rest] = open.split(':'), c = rest.join(':')
  if (a === 'channel') navigate('/c/' + b); else if (a === 'call') void startCall(channelId); else if (a === 'run') b === 'new' ? openDialog({ kind: 'run-start' }) : openPanel({ kind: 'run', runId: b })
  else if (a === 'jira') b === 'new' ? openDialog({ kind: 'jira-create', channelId, rootId, summary: c }) : openPanel({ kind: 'jira', key: c }); else if (a === 'dialog') openDialog({ kind: b } as AppDialog); else if (open.startsWith('/')) navigate(open)
}

export interface ComposerHandle { focus(): void; files(f: File[]): void }
export function Composer({ ref, channel, rootId = null, onSent, onUp, autoFocus }: { ref?: Ref<ComposerHandle>; channel: MyChannel; rootId?: ID | null; onSent: () => void; onUp: () => void; autoFocus?: boolean }) {
  const k = draftKey(channel.id, rootId), stored = useStore((s) => s.drafts[k]?.body ?? ''), x = useExtras((s) => s[k]) ?? NONE
  const [text, setText] = useState(stored), pushed = useRef(stored), ed = useRef<EditorHandle>(null), pickFile = useRef<HTMLInputElement>(null)
  const [preview, setPreview] = useState(false), [marks, setMarks] = useState(false), [emoji, setEmoji] = useState(false), [when, setWhen] = useState(false), [busy, setBusy] = useState(false)
  const [note, setNote] = useState<{ text: string; error?: boolean; plain?: boolean } | null>(null)
  // The draft goes to the shared store a moment after typing pauses, and at once when the box closes.
  const late = useRef<string | null>(null), timer = useRef(0), keep = useCallback(() => { clearTimeout(timer.current); if (late.current !== null) { setDraft(channel.id, rootId, late.current); late.current = null } }, [channel.id, rootId])
  useEffect(() => { const leave = () => { keep(); saveDrafts(true) }; addEventListener('pagehide', leave); return () => { removeEventListener('pagehide', leave); keep() } }, [keep])
  const set = useCallback((v: string) => { setText(v); pushed.current = v.trim() ? v : ''; late.current = v; clearTimeout(timer.current); timer.current = window.setTimeout(keep, 200); if (v.trim() && !v.startsWith('/')) typed(channel.id, rootId) }, [channel.id, rootId, keep])
  useEffect(() => { if (late.current === null && stored !== pushed.current) { pushed.current = stored; setText(stored) } }, [stored]) // written on another device
  const files = useCallback((f: File[]) => { if (f.length) { const e = addFiles(k, channel.id, f); if (e) setNote({ text: e, error: true }); ed.current?.focus() } }, [k, channel.id])
  useImperativeHandle(ref, () => ({ focus() { ed.current?.focus() }, files }), [files])

  // A file or a long paste is when it matters most who is reading.
  const [pastedIn, setPastedIn] = useState(''), firm = x.ups.length > 0 || (pastedIn === k && text.length > LARGE_PASTE)
  const settings = useStore((s) => s.settings), enter = useStore((s) => s.me!.prefs.enterSends !== false), offline = useLink((s) => s.state === 'offline')
  const loading = x.ups.filter((u) => !u.file && !u.error).length, broken = x.ups.some((u) => u.error), ready = x.ups.flatMap((u) => u.file ?? [])
  const over = text.length > MAX - 1000 ? MAX - [...text].length : null
  const can = (!!text.trim() || ready.length > 0) && !loading && !broken && !busy && (over === null || over >= 0)
  const name = channelTitle(channel), direct = channel.kind === 'dm' || channel.kind === 'group'
  const reset = () => { clearTimeout(timer.current); late.current = null; setText(''); pushed.current = ''; setDraft(channel.id, rootId, ''); clearExtras(k); setPreview(false); setNote(null); setPastedIn('') }

  const pending = useDelayed((s) => s.queue.some((p) => p.key === k))
  const post = () => {
    if (pending || !can) return
    const me = get().me!
    keep()
    delaySend(k, me.id, name, x.priority === 'urgent' ? 0 : me.prefs.undoSendSeconds, () => {
      if (get().me?.id !== me.id) return
      if ((get().drafts[k]?.body ?? '') !== (text.trim() ? text : '') || (useExtras.getState()[k] ?? NONE) !== x) {
        toast('Your draft changed before sending. Review it and send again.')
        return
      }
      void sendMessage({ channelId: channel.id, rootId, body: text.trimEnd(), fileIds: ready.map((f) => f.id), files: ready, priority: x.priority, ackRequested: x.ack, persistent: x.persistent, burnSeconds: x.burn, broadcast: !!rootId && x.broadcast })
      reset(); onSent()
    })
  }
  const submit = async () => {
    if (loading) return setNote({ text: `Waiting for ${loading === 1 ? 'the file' : `${loading} files`} to finish uploading.` }); if (broken) return setNote({ text: 'Remove the file that failed, or try it again.', error: true }); if (over !== null && over < 0) return setNote({ text: `This is ${(-over).toLocaleString()} characters over the limit of 16,000. Shorten it, or attach it as a file.`, error: true })
    if (!can) return
    const t = text.trim(), cmd = /^\/([\w-]+)(\s|$)/.exec(t)
    if (cmd && !ready.length) {
      setBusy(true); setNote(null)
      try { const known = !channel.teamId || (await teamCommands(myTeamIn(channel)!)).some((c) => c.trigger === cmd[1].toLowerCase()); if (!known) { setNote({ text: `There is no command /${cmd[1]}. Type / to see the commands.`, error: true, plain: true }); return }
        const r = await api.post<{ ephemeral?: string; message?: Message; open?: string }>(`/channels/${channel.id}/commands`, { text: t, rootId }); reset(); if (r.ephemeral) setNote({ text: r.ephemeral }); if (r.open) follow(r.open, channel.id, rootId); if (r.message) onSent()
      } catch (e) { setNote({ text: (e as Error).message, error: true }) } finally { setBusy(false); ed.current?.focus() }
      return
    }
    post()
  }
  const schedule = async (d: Date) => {
    if (!text.trim() && !ready.length) return; setBusy(true)
    try { await api.post('/scheduled', { channelId: channel.id, rootId, body: text.trimEnd(), fileIds: ready.map((f) => f.id), priority: x.priority, sendAt: d.toISOString() }); reset(); toast(`This goes out ${whenText(d)}.`, { action: { label: 'See scheduled', run: () => navigate('/drafts?tab=scheduled') } }) } catch (e) { setNote({ text: (e as Error).message, error: true }) } finally { setBusy(false) }
  }
  const special = x.ack || x.burn !== null || x.persistent
  const upd = (p: Partial<Extras>) => { setExtras(k, p); ed.current?.focus() }
  const peer = useStore((s) => channel.kind === 'dm' ? s.users[channel.memberIds.find((i) => i !== s.me?.id) ?? ''] : undefined)
  const localMorning = (): MenuEntry[] => {
    if (peer?.kind !== 'person') return []
    const morning = nextMorning(peer.timezone)
    if (!morning) return []
    const day = new Intl.DateTimeFormat('en', { weekday: 'short', timeZone: peer.timezone, timeZoneName: 'short' }).format(morning)
    return [{ label: `9 AM for ${displayName(peer)} · ${day}`, icon: <CalendarClock size={16} />, disabled: !can || special, onSelect: () => void schedule(morning) }]
  }
  const options = (): (MenuEntry | 'sep' | { heading: string })[] => [
    { heading: 'Send later' }, ...localMorning(), ...sendTimes().map(([l, d]): MenuEntry => ({ label: l, icon: <CalendarClock size={16} />, disabled: !can || special, onSelect: () => void schedule(d) })), { label: 'Choose a time', icon: <CalendarClock size={16} />, disabled: !can || special, onSelect: () => setTimeout(() => setWhen(true)) }, 'sep',
    { heading: 'This message' }, { label: 'Important', icon: <TriangleAlert size={16} />, checked: x.priority === 'important', onSelect: () => upd({ priority: x.priority === 'important' ? '' : 'important', persistent: false }) }, { label: 'Urgent', icon: <Siren size={16} />, checked: x.priority === 'urgent', onSelect: () => upd({ priority: x.priority === 'urgent' ? '' : 'urgent', persistent: false }) },
    { label: 'Ask for acknowledgement', icon: <Check size={16} />, checked: x.ack, disabled: x.persistent, onSelect: () => upd({ ack: !x.ack }) }, { label: 'Repeat until acknowledged', icon: <RotateCcw size={16} />, checked: x.persistent, onSelect: () => upd(x.persistent ? { persistent: false } : { persistent: true, priority: 'urgent', ack: true }) },
    ...(settings?.allowBurnOnRead ? ['sep' as const, { heading: 'Burn after reading' }, ...BURNS.map(([l, n]): MenuEntry => ({ label: l, icon: <Flame size={16} />, checked: x.burn === n, onSelect: () => upd({ burn: x.burn === n ? null : n }) }))] : []),
  ]
  const tags: [string, ReactNode, Partial<Extras>][] = [...(x.priority ? [[x.priority === 'urgent' ? 'Urgent' : 'Important', x.priority === 'urgent' ? <Siren size={14} /> : <TriangleAlert size={14} />, { priority: '', persistent: false }] as [string, ReactNode, Partial<Extras>]] : []), ...(x.persistent ? [['Repeats until acknowledged', <RotateCcw size={14} />, { persistent: false }] as [string, ReactNode, Partial<Extras>]] : x.ack ? [['Asks for acknowledgement', <Check size={14} />, { ack: false }] as [string, ReactNode, Partial<Extras>]] : []), ...(x.burn ? [[`Burns ${BURNS.find((b) => b[1] === x.burn)?.[0]} after reading`, <Flame size={14} />, { burn: null }] as [string, ReactNode, Partial<Extras>]] : [])]

  return <div className="cmp" inert={pending}>
    {note && <div className={cx('cmp-note', note.error && 'error')} role={note.error ? 'alert' : 'status'}><div className="grow scroll">{!note.error && !note.plain && <div className="muted small">Only you can see this</div>}<Markdown text={note.text} /></div>{note.plain && <Button small onClick={post}>Send as a message</Button>}<button type="button" className="icon-btn sm" aria-label="Dismiss" onClick={() => setNote(null)}><X size={15} /></button></div>}
    <WideWarning text={text} channel={channel} />
    <AudienceLine channel={channel} rootId={rootId} firm={firm} />
    <form className="cmp-box" onPaste={(e) => { if (e.clipboardData.getData('text/plain').length > LARGE_PASTE) setPastedIn(k) }} onSubmit={(e) => { e.preventDefault(); void submit() }} aria-label={rootId ? 'Reply' : `Message ${name}`}>
      {tags.length > 0 && <div className="cmp-tags">{tags.map(([l, i, p]) => <span key={l} className={cx('cmp-tag', l.toLowerCase())}>{i}{l}<button type="button" aria-label={`Remove: ${l}`} onClick={() => upd(p)}><X size={13} /></button></span>)}</div>}
      {preview && <div className="cmp-preview scroll" aria-label="Preview">{text.trim() ? <Markdown text={text} /> : <span className="muted">The preview appears here as you type.</span>}</div>}
      <Editor ref={ed} value={text} onChange={set} onSubmit={() => void submit()} onUp={onUp} onFiles={files} channelId={channel.id} slash draftKey={k} autoFocus={autoFocus} label={rootId ? 'Reply' : `Message ${name}`} placeholder={rootId ? 'Reply' : `Message ${name}`} />
      {x.ups.length > 0 && <ul className="cmp-files" aria-label="Files">{x.ups.map((u) => <li key={u.id} className={cx('cmp-file', u.error && 'bad')}>{u.preview ? <img src={u.preview} alt="" /> : <span className="cmp-file-icon"><FileIcon f={{ id: '', name: u.name, mime: u.raw.type, size: u.size, width: null, height: null, hasThumb: false }} /></span>}
        <span className="cmp-file-text"><span className="truncate">{u.name}</span><span className="small muted num">{u.error ? <span className="error">{u.error}</span> : u.file ? bytes(u.size) : <progress value={u.progress} aria-label={`Uploading ${u.name}`} />}</span></span>
        {u.error && <button type="button" className="icon-btn sm" aria-label={`Try ${u.name} again`} onClick={() => retryUp(k, channel.id, u)}><RotateCcw size={14} /></button>}<button type="button" className="icon-btn sm" aria-label={u.file || u.error ? `Remove ${u.name}` : `Cancel ${u.name}`} onClick={() => dropUp(k, u)}><X size={15} /></button></li>)}</ul>}
      <div className={cx('cmp-marks', marks && 'open')} role="toolbar" aria-label="Formatting"><Marks ed={ed} /></div>
      <div className="cmp-bar">
        <IconButton small label="Attach files" onClick={() => pickFile.current?.click()}><Paperclip size={17} /></IconButton><input ref={pickFile} type="file" multiple hidden onChange={(e) => { files([...(e.target.files ?? [])]); e.target.value = '' }} />
        <Popover open={emoji} onOpenChange={setEmoji} side="top" trigger={<button type="button" className="icon-btn sm" aria-label="Insert emoji" title="Insert emoji"><Smile size={17} /></button>}><EmojiPicker onPick={(n) => { setEmoji(false); setTimeout(() => ed.current?.insert(`:${n}: `)) }} /></Popover>
        <IconButton small label="Mention someone" onClick={() => ed.current?.insert(/(^|\s)$/.test(text.slice(0, ed.current.el?.selectionStart)) ? '@' : ' @')}><AtSign size={17} /></IconButton>
        <span className="cmp-inline" role="toolbar" aria-label="Formatting"><Marks ed={ed} /></span>
        <IconButton small label="Formatting" className="cmp-aa" aria-pressed={marks} onClick={() => setMarks(!marks)}><Type size={17} /></IconButton>
        <IconButton small label={preview ? 'Hide preview' : 'Show preview'} aria-pressed={preview} onClick={() => setPreview(!preview)}><Eye size={17} /></IconButton>
        <span className="grow" />
        {over !== null && <span className={cx('small num', over < 0 ? 'error' : 'muted')}>{over.toLocaleString()} left</span>}
        <Menu align="end" side="top" trigger={<button type="button" className="icon-btn sm" aria-label="Send options" title="Send options"><ChevronDown size={17} /></button>} items={options} />
        <button type="submit" className="cmp-send" disabled={!can} aria-label={busy ? 'Sending' : 'Send'} title={`Send (${enter ? 'Enter' : (mac ? '⌘' : 'Ctrl+') + 'Enter'})`}>{busy || loading ? <Spinner size={16} /> : <SendHorizontal size={17} />}</button>
      </div>
    </form>
    <div className="cmp-foot">{rootId ? <label className="cmp-also"><input type="checkbox" checked={x.broadcast} onChange={(e) => setExtras(k, { broadcast: e.target.checked })} />Also send to {direct ? 'the conversation' : name}</label> : null}<Typing k={k} />{offline && <span className="muted">Offline. Messages wait here and go out when the connection returns.</span>}</div>
    {when && <When title="Send later" action="Schedule" onClose={() => setWhen(false)} onPick={(d) => { setWhen(false); void schedule(d) }} />}
  </div>
}

const Marks = memo(function Marks({ ed }: { ed: RefObject<EditorHandle | null> }) { return FORMATS.map(([m, label, key, icon]) => <IconButton key={m} small label={label} shortcut={(mac ? '⌘' : 'Ctrl+') + key} onMouseDown={(e) => e.preventDefault()} onClick={() => ed.current?.format(m)}>{icon}</IconButton>) })

const told = new Map<string, number>()
function typed(channelId: ID, rootId: ID | null) { const k = draftKey(channelId, rootId), now = Date.now(); if (now - (told.get(k) ?? 0) > 3000) { told.set(k, now); socketSend('typing', { channelId, rootId }) } }
export function Typing({ k }: { k: string }) {
  const names = useShared((s) => Object.keys(s.typing[k] ?? {}).slice(0, 4).map((i) => displayName(s.users[i])))
  return <span className="typing" role="status">{names.length > 0 && <><span className="typing-dots" aria-hidden><i /><i /><i /></span>{names.length > 3 ? 'Several people are typing' : names.length === 1 ? `${names[0]} is typing` : `${names.slice(0, -1).join(', ')} and ${names.at(-1)} are typing`}</>}</span>
}

function WideWarning({ text, channel }: { text: string; channel: MyChannel }) {
  const slow = useDeferredValue(text), n = useMemberCount(channel.id); const wide = useMemo(() => (/@(channel|all|here)/i.test(slow) ? mentionsIn(slow).filter((x) => ['channel', 'all', 'here'].includes(x)) : []), [slow])
  if (!wide.length || channel.kind === 'dm' || channel.kind === 'group' || !n || n <= WARN_ABOVE) return null
  const all = wide.some((w) => w !== 'here')
  return <div className="cmp-warn" role="status"><CircleAlert size={16} aria-hidden /><span>{all ? <>@{wide.find((w) => w !== 'here')} notifies all <strong className="num">{(n - 1).toLocaleString()}</strong> other people in this channel.</> : <>@here notifies everyone who is online, up to <strong className="num">{(n - 1).toLocaleString()}</strong> people.</>}</span></div>
}

/** Why there is no text box, and what to do instead. */
export function CannotPost({ channel, rootId = null }: { channel: MyChannel; rootId?: ID | null }) {
  const thread = !!rootId
  const [busy, setBusy] = useState(false)
  const join = async () => { setBusy(true); try { const c = await api.post<MyChannel>(`/channels/${channel.id}/join`); useStore.setState((s) => ({ channels: { ...s.channels, [c.id]: c } })) } catch (e) { fail(e) } setBusy(false) }
  const open = async () => { setBusy(true); try { await api.post(`/channels/${channel.id}/unarchive`) } catch (e) { fail(e) } setBusy(false) }
  return <><div className="cmp-out"><AudienceLine channel={channel} rootId={rootId} /></div><div className="cmp-no" role="note">{channel.archivedAt ? <><span className="grow">This channel is archived. You can read and search it, but not post.</span>{channel.canManage && <Button small busy={busy} onClick={() => void open()}>Unarchive</Button>}</>
    : !channel.role ? <><span className="grow">You are looking at {channel.name} without being in it.</span><Button small kind="primary" busy={busy} onClick={() => void join()}>Join channel</Button></>
    : channel.posting === 'admins' ? <span>Only channel admins can {thread ? 'reply' : 'post'} here. You can still react to messages.</span> : <span>You cannot post in this channel. Ask a channel admin for access.</span>}</div></>
}
