import { Component, lazy, Suspense, useEffect, useRef, type ComponentType, type ReactNode } from 'react'
import { Route, Router, Switch, Redirect, useLocation } from 'wouter'
import { Bell, CircleUser, KanbanSquare, List, MessagesSquare } from 'lucide-react'
import { DelayedSends } from '@/chat/DelayedSends'
import { AskHost, Button, Empty, Flag, Skeleton, TipProvider, Toasts } from '@/ui'
import { api } from '@/api/client'
import type { Me } from '@/api/types'
import { applyPrefs, get, inTeam, myTeamIn, start, useStore } from '@/state/store'
import { openDialog, openPanel, usePanel } from '@/state/panel'
import { useLink } from '@/state/socket'
import { SectionName, Sidebar } from './Sidebar'
import { MuteDialog } from './Mute'
import { endGuide, showAround, useGuide } from '@/guide/state'
import { inPractice, practice } from '@/practice/on'
import { CHANNELS } from '@/practice/ids'
import { Banners, Marked } from './Banners'
import { Dialogs } from './Dialogs'
import { SignIn, Terms } from './SignIn'
import { PHONE, useMedia, Wait } from './hooks'
import { closeDrawer, currentTeam, go, openDrawer, step, switchTeam, useNav, visited } from './nav'
import { IncidentBar } from './Modes'
import { startNotifications } from './notify'
import { recover } from './recover'
import './shell.css'

const part = <T extends Record<string, unknown>>(f: () => Promise<T>, k: keyof T) => lazy(() => f().then((m) => ({ default: m[k] as ComponentType<any> })))
const ChannelView = part(() => import('@/chat'), 'ChannelView')
const ThreadPanel = part(() => import('@/chat'), 'ThreadPanel')
const ChannelPanel = part(() => import('@/shell/ChannelPanel'), 'ChannelPanel')
const UserPanel = part(() => import('@/shell/UserPanel'), 'UserPanel')
const CatchUpView = part(() => import('@/catchup'), 'CatchUpView')
const ThreadsView = part(() => import('@/catchup'), 'ThreadsView')
const SavedView = part(() => import('@/catchup'), 'SavedView')
const DraftsView = part(() => import('@/catchup'), 'DraftsView')
const SearchView = part(() => import('@/catchup'), 'SearchView')
const Permalink = part(() => import('@/catchup'), 'Permalink')
const WorkRoutes = part(() => import('@/work'), 'WorkRoutes')
const JiraPanel = part(() => import('@/work'), 'JiraPanel')
const RunPanel = part(() => import('@/work'), 'RunPanel')
const RunningPanel = part(() => import('@/work'), 'RunningPanel')
const PagesView = part(() => import('@/pages'), 'PagesView')
const CallDock = part(() => import('@/calls'), 'CallDock')
const SettingsView = part(() => import('@/settings'), 'SettingsView')
const AdminRoutes = part(() => import('@/admin'), 'AdminRoutes')
const Guide = part(() => import('@/guide/Guide'), 'Guide')
const Walk = part(() => import('@/guide/Walk'), 'Walk')
const PracticeBar = part(() => import('@/practice/Bar'), 'PracticeBar')

export function App() {
  const phase = useStore((s) => s.phase), error = useStore((s) => s.error), me = useStore((s) => s.me)
  useEffect(() => {
    applyPrefs()
    const media = [matchMedia('(prefers-color-scheme: dark)'), matchMedia('(prefers-reduced-motion: reduce)')]
    media.forEach((m) => m.addEventListener('change', applyPrefs))
    return () => media.forEach((m) => m.removeEventListener('change', applyPrefs))
  }, [me?.prefs])
  return <TipProvider>
    <Marked>{phase === 'loading' ? <div className="boot"><Wait lines={8} /></div>
      : phase === 'failed' ? <Empty title="Idaten could not start" action={<Button kind="primary" onClick={() => { useStore.setState({ phase: 'loading' }); void start() }}>Try again</Button>}>{error}</Empty>
      : phase === 'signed-out' ? <SignIn />
      : me?.termsRequired ? <Terms terms={me.termsRequired} /> : <Workspace />}</Marked>
    <Toasts /><AskHost /><DelayedSends />
  </TipProvider>
}

function Workspace() {
  const panel = usePanel((s) => s.panel), link = useLink((s) => s.state); const phone = useMedia(PHONE), guide = useGuide((s) => s.on), example = useGuide((s) => s.example)
  useEffect(startNotifications, []); useShortcuts(); useZone(); usePhoneHistory(phone)
  return <Router><div className="app" data-panel={panel ? '' : undefined}>
    <div className="sh-notices">{inPractice && <Suspense><PracticeBar /></Suspense>}<Banners /><IncidentBar />{link === 'offline' && <div className="sh-offline" role="status">Reconnecting. Messages you send now go out when the connection is back.</div>}</div>
    <Sidebar /><Track />
    <main className="main" id="main" tabIndex={-1}><Safe><Suspense key={example} fallback={<Wait />}><Switch>
      <Route path="/"><Redirect to="/catch-up" replace state={{ landed: true }} /></Route>
      <Route path="/catch-up"><CatchUpView /></Route><Route path="/threads"><ThreadsView /></Route><Route path="/saved"><SavedView /></Route><Route path="/drafts"><DraftsView /></Route><Route path="/search"><SearchView /></Route>
      <Route path="/m/:id">{(p) => <Permalink key={p.id} id={p.id} />}</Route>
      <Route path="/c/:id">{(p) => <ChannelView key={p.id} channelId={example === 'channel' ? CHANNELS.help : p.id} />}</Route>
      <Route path="/c/:id/pages/:page?">{(p) => <PagesView channelId={example === 'pages' ? CHANNELS.help : p.id} pageId={p.page} />}</Route>
      <Route path="/work/*?"><WorkRoutes /></Route><Route path="/settings/:tab?">{(p) => <SettingsView tab={p.tab} />}</Route><Route path="/admin/*?"><AdminRoutes /></Route>
      <Route><Empty title="There is nothing at this address">Pick a channel on the left, or check the link.</Empty></Route>
    </Switch></Suspense></Safe></main>
    {panel && <aside className="panel" aria-label="Details" onKeyDown={(e) => { if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); openPanel(null) } }}><Safe key={JSON.stringify(panel)}><Suspense fallback={<Skeleton />}>
      {panel.kind === 'thread' && <ThreadPanel key={panel.rootId} rootId={panel.rootId} focusId={panel.focusId} offset={panel.offset} />}{panel.kind === 'channel' && <ChannelPanel key={panel.channelId} channelId={panel.channelId} tab={panel.tab} />}{panel.kind === 'user' && <UserPanel key={panel.userId} userId={panel.userId} />}{panel.kind === 'jira' && <JiraPanel key={panel.key} issueKey={panel.key} />}{panel.kind === 'run' && <RunPanel key={panel.runId} runId={panel.runId} />}{panel.kind === 'running' && <RunningPanel key={panel.environment + panel.app + panel.teamId} teamId={panel.teamId} environment={panel.environment} app={panel.app} />}
    </Suspense></Safe></aside>}
    {phone && <BottomBar />}
    <Suspense><Safe quiet><CallDock /></Safe></Suspense><Dialogs /><SectionName /><MuteDialog />{guide && <Suspense><Safe quiet><Guide /></Safe></Suspense>}{practice?.walk && !guide && <Suspense><Safe quiet><Walk /></Safe></Suspense>}
  </div></Router>
}

/** Accounts start in UTC. Quiet hours and dates need the real zone, so the first device sets it, once. */
function useZone() {
  useEffect(() => { const me = get().me!, zone = Intl.DateTimeFormat().resolvedOptions().timeZone; if (me.prefs.timezoneChosen || !zone || (me.timezone && me.timezone !== 'UTC')) return
    api.patch<Me>('/me', { timezone: zone, prefs: { timezoneChosen: true } }).then((m) => useStore.setState((s) => ({ me: { ...s.me!, timezone: m.timezone, prefs: m.prefs } }))).catch(() => {}) }, [])
}

/** Keeps the team and the recent list in step with the address. */
function Track() {
  const [loc] = useLocation(); const id = loc.startsWith('/c/') ? loc.split('/')[2] : null; const team = useStore((s) => (id ? myTeamIn(s.channels[id], s) : null)), known = useStore((s) => !!id && !!s.channels[id])
  useEffect(() => { if (id && known) { visited(id); if (team && !inTeam(get().channels[id], currentTeam())) switchTeam(team) } }, [id, team, known])
  return null
}

/** A fault in one area leaves the rest usable. */
class Safe extends Component<{ children: ReactNode; quiet?: boolean }, { error: Error | null }> {
  state = { error: null as Error | null }
  static getDerivedStateFromError(error: Error) { return { error } }
  componentDidCatch(e: Error) { console.error(e) }
  off = () => { if (this.state.error) this.setState({ error: null }) }
  componentDidMount() { addEventListener('popstate', this.off); addEventListener('pushState', this.off); addEventListener('replaceState', this.off) }
  componentWillUnmount() { removeEventListener('popstate', this.off); removeEventListener('pushState', this.off); removeEventListener('replaceState', this.off) }
  render() {
    const e = this.state.error; if (!e) return this.props.children; if (this.props.quiet) return null
    const old = /dynamically imported|module script|preload CSS|Failed to fetch/i.test(e.message); if (old && recover()) return <Wait />
    return <Empty title={old ? 'This part needs a reload' : 'This part stopped working'} action={<Button kind="primary" onClick={() => location.reload()}>Reload</Button>}>{old ? 'A newer version was installed, or the connection dropped while it was loading.' : 'Your messages are safe. Reload to continue. If it happens again, tell an administrator what you were doing.'}</Empty>
  }
}

function useShortcuts() {
  useEffect(() => {
    const f = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return; const c = e.ctrlKey || e.metaKey, dialog = document.querySelector('[role="dialog"]')
      if (c && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'k') { e.preventDefault(); if (!dialog) openDialog({ kind: 'switcher' }) }
      else if (e.key === 'F1') { e.preventDefault(); if (useGuide.getState().on) endGuide(); else if (!dialog) showAround() }
      else if (dialog) return
      else if (c && !e.altKey && (e.key === '/' || e.key === '?')) { e.preventDefault(); openDialog({ kind: 'shortcuts' }) }
      else if (c && e.shiftKey && e.key.toLowerCase() === 'f') { e.preventDefault(); go('/search') }
      else if (e.altKey && !c && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) { e.preventDefault(); step(e.key === 'ArrowDown' ? 1 : -1, e.shiftKey) }
    }
    addEventListener('keydown', f, true); return () => removeEventListener('keydown', f, true)
  }, [])
}

/** On a phone the drawer and the details panel are screens, so Back closes them. */
function usePhoneHistory(phone: boolean) {
  const panel = usePanel((s) => s.panel); const had = useRef(false)
  useEffect(() => { const f = () => { if (useNav.getState().drawer && !history.state?.drawer) useNav.setState({ drawer: false }); if (had.current && !history.state?.panel) { had.current = false; openPanel(null) } }; addEventListener('popstate', f); return () => removeEventListener('popstate', f) }, [])
  useEffect(() => {
    if (panel && phone && !had.current) { had.current = true; history.pushState({ ...history.state, panel: true }, '') }
    else if (!panel && had.current) { had.current = false; if (history.state?.panel) history.back() }
  }, [panel, phone])
  useEffect(() => { // leaving for another screen closes the panel that covers it
    if (!phone) return; let at = location.pathname; const f = () => { if (location.pathname !== at) { at = location.pathname; if (had.current) { had.current = false; openPanel(null) } } }, see = () => { at = location.pathname } // the drawer replaces the address instead of adding one
    addEventListener('pushState', f); addEventListener('replaceState', f); addEventListener('popstate', see); return () => { removeEventListener('pushState', f); removeEventListener('replaceState', f); removeEventListener('popstate', see) }
  }, [phone])
}

function BottomBar() {
  const [loc] = useLocation(); const catchUp = useStore((s) => s.catchUpCount), threads = useStore((s) => s.threadUnread), drawer = useNav((s) => s.drawer)
  const unread = useStore((s) => Object.values(s.channels).some((c) => c.unread > 0 && !c.muted && !c.archivedAt))
  const b = (label: string, icon: ReactNode, on: boolean, run: () => void, mark?: ReactNode) => <button aria-current={on ? 'page' : undefined} className="sh-bar-btn" onClick={run}><span className="sh-bar-icon">{icon}{mark}</span>{label}</button>
  const to = (p: string) => () => { if (drawer) go(p); else if (location.pathname !== p) go(p) }
  return <nav className="sh-bar" aria-label="Main">
    {b('Catch up', <Bell size={21} />, !drawer && loc === '/catch-up', to('/catch-up'), catchUp > 0 && <Flag count={catchUp} label={`${catchUp} waiting on you`} />)}
    {b('Channels', <List size={21} />, drawer || loc.startsWith('/c/'), () => (drawer ? closeDrawer() : openDrawer()), unread && <span className="side-dot" role="img" aria-label="Unread messages" />)}
    {b('Threads', <MessagesSquare size={21} />, !drawer && loc === '/threads', to('/threads'), threads > 0 && <span className="side-dot" role="img" aria-label={`${threads} unread threads`} />)}
    {b('Work', <KanbanSquare size={21} />, !drawer && loc.startsWith('/work'), to('/work'))}
    {b('You', <CircleUser size={21} />, !drawer && loc.startsWith('/settings'), to('/settings'))}
  </nav>
}
