import type { ID, Macro, Parked, PinnedQuery, Prefs } from '@/api/types'
import { channelTitle, get, savePrefs } from '@/state/store'
import { usePanel, openPanel } from '@/state/panel'
import { toast } from '@/ui'
import { go, switchTeam, useNav } from './nav'
import { parked, plan } from './shortcuts'
import { fail } from './hooks'

export async function runMacro(m: Macro) {
  const batch = plan(m.actions)
  if (!batch) return toast('Edit this macro before running it.', { error: true })
  try {
    if (Object.keys(batch.patch).length) await savePrefs(batch.patch)
    if (batch.unread !== undefined) useNav.setState({ unreadOnly: batch.unread })
    if (batch.to) go(batch.to)
    toast('Ran “' + m.name + '”.', { success: true })
  } catch (e) { fail(e) }
}

export function openPin(pin: PinnedQuery) {
  if (pin.teamId) {
    const team = get().teams[pin.teamId]
    if (!team?.role || team.archivedAt) return toast('You no longer have access to this team.', { error: true })
    switchTeam(team.id)
  }
  go('/search?q=' + encodeURIComponent(pin.q) + (pin.teamId ? '&team=' + encodeURIComponent(pin.teamId) : ''))
}

// Store IDs and vertical offsets only. The normal channel and thread views reload the contents with current permissions.
function anchor(selector: string, channelId: ID) {
  const box = document.querySelector<HTMLElement>(selector)
  if (!box?.clientHeight) return
  const { top, bottom } = box.getBoundingClientRect()
  for (const row of box.querySelectorAll<HTMLElement>('[data-mid]')) {
    const rect = row.getBoundingClientRect()
    if (rect.top >= bottom) break
    if (rect.bottom <= top || rect.height === 0) continue
    const message = get().messages[row.dataset.mid!]
    if (message?.channelId === channelId && message.seq && !message.pending && !message.failed) return { id: message.id, offset: Math.round(rect.top - top) }
  }
}

export async function park(channelId: ID) {
  const s = get(), channel = s.channels[channelId]
  if (!s.me || !channel?.role || s.viewing !== channelId) return
  const list = parked(s.me.prefs).filter((x) => x.channelId !== channelId)
  if (list.length >= 12) return toast('Remove a parked conversation to make room for another.')
  const pos = anchor('.chat .tl-box', channelId)
  const item: Parked = { channelId, messageId: pos?.id, offset: pos?.offset }
  const panel = usePanel.getState().panel
  if (panel?.kind === 'thread' && s.messages[panel.rootId]?.channelId === channelId) {
    const reply = anchor('.panel .tl-box', channelId)
    Object.assign(item, { rootId: panel.rootId, replyId: reply?.id, replyOffset: reply?.offset })
  }
  try {
    await savePrefs({ parked: [item, ...list] })
    if (get().viewing === channelId) { openPanel(null); go('/catch-up') }
    toast('Parked ' + channelTitle(channel) + '.', { action: { label: 'Resume', run: () => resume(item) } })
  } catch (e) { fail(e) }
}

export function unpark(channelId: ID) {
  return savePrefs({ parked: parked(get().me!.prefs).filter((p) => p.channelId !== channelId) }).catch(fail)
}
export function resume(p: Parked) {
  if (!get().channels[p.channelId]?.role) return toast('This conversation is no longer available.', { error: true })
  openPanel(p.rootId ? { kind: 'thread', rootId: p.rootId, focusId: p.replyId, offset: p.replyOffset } : null)
  const anchor = p.messageId ? '?m=' + encodeURIComponent(p.messageId) + (Number.isFinite(p.offset) ? '&offset=' + p.offset : '') : ''
  go('/c/' + p.channelId + anchor)
  void unpark(p.channelId)
}
