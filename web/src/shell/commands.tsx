import { Bell, Bookmark, CircleQuestionMark, CircleUser, FilePenLine, Files, FileText, FlaskConical, Hash, KanbanSquare, Keyboard, ListChecks, LogOut, MessagesSquare, Moon, Pin, Plus, Rows3, Search, Settings, Shield, Smile, SquareCheck, Users } from 'lucide-react'
import { History, NotebookPen, Siren, Sparkles, PauseCircle, Workflow, AlarmClock } from 'lucide-react'
import { parked, macros, pins, PROFILES } from './shortcuts'
import { openPin, park, resume, runMacro } from './personal'
import type { ReactNode } from 'react'
import { channelTitle, get, savePrefs } from '@/state/store'
import type { MyChannel } from '@/api/types'
import { openDialog, openPanel } from '@/state/panel'
import { currentTeam, go, mod, useNav } from './nav'
import { signOut } from './actions'
import { showAround, showWalks } from '@/guide/state'
import { inPractice, leave } from '@/practice/on'
import { fail } from './hooks'

export interface Command { id: string; name: string; words?: string; icon: ReactNode; keys?: string; run: () => void }
/** Match the destinations in the conversation header. Group chats have no in: search operator. */
export function channelCommands(c: MyChannel): Command[] {
  const { me, users } = get()
  const peer = c.kind === 'dm' ? users[c.memberIds.find((id) => id !== me!.id) ?? me!.id] : undefined
  const scope = peer ? '@' + peer.username : c.teamId ? c.slug : ''
  const actions: Command[] = [
    { id: 'pins', name: 'Pinned messages', words: 'pins', icon: <Pin size={17} />, run: () => openPanel({ kind: 'channel', channelId: c.id, tab: 'pins' }) },
    { id: 'pages', name: 'Pages', words: 'docs', icon: <FileText size={17} />, run: () => go(`/c/${c.id}/pages`) },
    { id: 'files', name: 'Files', words: 'attachments', icon: <Files size={17} />, run: () => openPanel({ kind: 'channel', channelId: c.id, tab: 'files' }) },
  ]
  if (scope) actions.unshift({ id: 'search-here', name: peer ? 'Search this conversation' : 'Search this channel', words: 'find messages', icon: <Search size={17} />, run: () => go('/search?q=' + encodeURIComponent(`in:${scope} `)) })
  if (c.role) actions.push({ id: 'park', name: 'Park conversation', words: 'pause resume hold place', icon: <PauseCircle size={17} />, run: () => void park(c.id) })
  if (c.teamId && c.role) actions.push(
    { id: 'replay-here', name: 'Replay incidents here', words: 'timeline', icon: <History size={17} />, run: () => go('/work/replay?channel=' + c.id) },
    { id: 'handover-here', name: 'Shift handover here', icon: <NotebookPen size={17} />, run: () => go('/work/handover?channel=' + c.id) },
  )
  return actions
}

export function commands(): Command[] {
  const s = get(), me = s.me!; const team = currentTeam(), g = me.isGuest, i = 17; const dark = document.documentElement.dataset.theme === 'dark', compact = me.prefs.density === 'compact'
  const l: (Command | false)[] = [
    { id: 'catch-up', name: 'Catch up', words: 'inbox mentions', icon: <Bell size={i} />, run: () => go('/catch-up') }, { id: 'threads', name: 'Threads', icon: <MessagesSquare size={i} />, run: () => go('/threads') }, { id: 'saved', name: 'Saved', words: 'bookmarks reminders later', icon: <Bookmark size={i} />, run: () => go('/saved') }, { id: 'drafts', name: 'Drafts and scheduled', icon: <FilePenLine size={i} />, run: () => go('/drafts') }, { id: 'work', name: 'Work', words: 'boards jira playbooks runs tasks', icon: <KanbanSquare size={i} />, run: () => go('/work') },
    { id: 'search', name: 'Search messages', icon: <Search size={i} />, keys: mod + 'Shift+F', run: () => go('/search') },
    { id: 'direct', name: 'New message', words: 'direct dm group', icon: <Plus size={i} />, run: () => openDialog({ kind: 'direct' }) },
    !g && !!team && { id: 'channel', name: 'New channel', words: 'create', icon: <Hash size={i} />, run: () => openDialog({ kind: 'channel-create' }) }, !g && !!team && { id: 'browse', name: 'Browse channels', words: 'join find', icon: <Hash size={i} />, run: () => openDialog({ kind: 'channel-browse' }) },
    !!s.settings?.jiraEnabled && { id: 'jira', name: 'New Jira issue', words: 'create ticket', icon: <SquareCheck size={i} />, run: () => openDialog({ kind: 'jira-create', channelId: s.viewing ?? undefined }) }, !g && !!team && { id: 'run', name: 'Start a run', words: 'incident playbook checklist', icon: <ListChecks size={i} />, run: () => openDialog({ kind: 'run-start' }) },
    { id: 'status', name: 'Set a status', words: 'away busy', icon: <Smile size={i} />, run: () => openDialog({ kind: 'status' }) }, !g && { id: 'team', name: 'Join or create a team', icon: <Users size={i} />, run: () => openDialog({ kind: 'team-create' }) },
    ...macros(me.prefs).map((m, index) => ({ id: 'macro-' + index, name: m.name, words: 'macro', icon: <Workflow size={i} />, run: () => void runMacro(m) })),
    ...parked(me.prefs).filter((x) => s.channels[x.channelId]?.role).map((p) => ({ id: 'resume-' + p.channelId, name: 'Resume ' + channelTitle(s.channels[p.channelId]), words: 'parked', icon: <PauseCircle size={i} />, run: () => resume(p) })),
    ...pins(me.prefs).map((q, index) => ({ id: 'pin-query-' + index, name: 'Search for ' + q.q + (q.teamId ? ' in ' + (s.teams[q.teamId]?.name ?? 'team') : ''), words: 'saved queries', icon: <Search size={i} />, run: () => openPin(q) })),
    { id: 'ultra', name: me.prefs.ultra ? 'Turn off Ultra mode' : 'Turn on Ultra mode', words: 'motion animation', icon: <Sparkles size={i} />, run: () => void savePrefs({ ultra: !me.prefs.ultra }).catch(fail) },
    !!me.prefs.ultra && { id: 'pause', name: me.prefs.ultraPaused ? 'Resume animations' : 'Pause animations', icon: <PauseCircle size={i} />, run: () => void savePrefs({ ultraPaused: !me.prefs.ultraPaused }).catch(fail) },
    { id: 'incident', name: me.prefs.incidentMode ? 'End Incident mode' : 'Start Incident mode', icon: <Siren size={i} />, run: () => void savePrefs({ incidentMode: !me.prefs.incidentMode }).catch(fail) },
    { id: 'handover', name: 'Shift handover', words: 'summary handoff', icon: <NotebookPen size={i} />, run: () => go('/work/handover') },
    { id: 'replay', name: 'Incident replay', words: 'timeline', icon: <History size={i} />, run: () => go('/work/replay') },
    { id: 'follow-ups', name: 'Follow-ups', words: 'reminders pending no reply', icon: <AlarmClock size={i} />, run: () => go('/saved?followUps=true') },
    { id: 'macros', name: 'Manage command macros', words: 'shortcuts', icon: <Workflow size={i} />, run: () => go('/settings/macros') },
    ...PROFILES.map(([focusProfile, name]) => ({ id: 'focus-' + focusProfile, name: 'Focus · ' + name, icon: <Bell size={i} />, run: () => void savePrefs({ focusProfile }).catch(fail) })),
    { id: 'density', name: compact ? 'Use comfortable density' : 'Use compact density', words: 'spacing', icon: <Rows3 size={i} />, run: () => void savePrefs({ density: compact ? 'comfortable' : 'compact' }).catch(fail) },
    { id: 'appearance', name: 'Appearance settings', words: 'landscapes illustrations display', icon: <Settings size={i} />, run: () => go('/settings/appearance') },
    { id: 'theme', name: dark ? 'Use the light theme' : 'Use the dark theme', words: 'colour color mode', icon: <Moon size={i} />, run: () => void savePrefs({ theme: dark ? 'light' : 'dark' }).catch(fail) }, { id: 'unread', name: useNav.getState().unreadOnly ? 'Show all channels' : 'Show unread channels only', icon: <Hash size={i} />, run: () => useNav.setState((n) => ({ unreadOnly: !n.unreadOnly })) },
    { id: 'settings', name: 'Settings', words: 'preferences', icon: <Settings size={i} />, run: () => go('/settings') }, { id: 'notifications', name: 'Notification settings', words: 'quiet hours push email', icon: <Bell size={i} />, run: () => go('/settings/notifications') }, { id: 'profile', name: 'Edit my profile', words: 'avatar photo', icon: <CircleUser size={i} />, run: () => go('/settings/profile') },
    me.permissions.length > 0 && { id: 'admin', name: 'Administration', words: 'system console users audit', icon: <Shield size={i} />, run: () => go('/admin') }, { id: 'around', name: 'Show me around', words: 'help tutorial tour guide features', icon: <CircleQuestionMark size={i} />, keys: 'F1', run: () => setTimeout(showAround) }, { id: 'walks', name: 'Walkthroughs', words: 'tutorial practice learn how', icon: <FlaskConical size={i} />, run: () => setTimeout(showWalks) }, inPractice && { id: 'leave', name: 'Leave the practice space', icon: <LogOut size={i} />, run: leave }, { id: 'keys', name: 'Keyboard shortcuts', icon: <Keyboard size={i} />, keys: mod + '/', run: () => openDialog({ kind: 'shortcuts' }) }, { id: 'out', name: 'Sign out', words: 'log out logout', icon: <LogOut size={i} />, run: () => void signOut() },
  ]
  return l.filter((x): x is Command => !!x)
}
