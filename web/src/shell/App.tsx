import { lazy, Suspense, useEffect, type ComponentType } from 'react'
import { Route, Router, Switch, Redirect } from 'wouter'
import { AskHost, Button, Empty, Skeleton, TipProvider, Toasts } from '@/ui'
import { applyPrefs, start, useStore } from '@/state/store'
import { usePanel } from '@/state/panel'
import { useLink } from '@/state/socket'
import { Sidebar } from './Sidebar'
import { Banners } from './Banners'
import { Dialogs } from './Dialogs'
import { SignIn, Terms } from './SignIn'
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
const PagesView = part(() => import('@/pages'), 'PagesView')
const CallDock = part(() => import('@/calls'), 'CallDock')
const SettingsView = part(() => import('@/settings'), 'SettingsView')
const AdminRoutes = part(() => import('@/admin'), 'AdminRoutes')

export function App() {
  const phase = useStore((s) => s.phase), error = useStore((s) => s.error), me = useStore((s) => s.me), theme = useStore((s) => s.me?.prefs.theme), density = useStore((s) => s.me?.prefs.density)
  useEffect(() => { applyPrefs(); const m = matchMedia('(prefers-color-scheme: dark)'); m.addEventListener('change', applyPrefs); return () => m.removeEventListener('change', applyPrefs) }, [theme, density])
  return <TipProvider>
    {phase === 'loading' ? <div className="boot"><Skeleton lines={8} /></div>
      : phase === 'failed' ? <Empty title="Muster could not start" action={<Button kind="primary" onClick={() => { useStore.setState({ phase: 'loading' }); void start() }}>Try again</Button>}>{error}</Empty>
      : phase === 'signed-out' ? <SignIn />
      : me?.termsRequired ? <Terms terms={me.termsRequired} /> : <Workspace />}
    <Toasts /><AskHost />
  </TipProvider>
}

function Workspace() {
  const panel = usePanel((s) => s.panel), link = useLink()
  return <Router><div className="app" data-panel={panel ? '' : undefined}>
    <Banners />
    {link.state === 'offline' && <div className="offline" role="status">Reconnecting. Messages you send now go out when the connection is back.</div>}
    <Sidebar />
    <main className="main"><Suspense fallback={<Skeleton />}><Switch>
      <Route path="/"><Redirect to="/catch-up" replace /></Route>
      <Route path="/catch-up"><CatchUpView /></Route><Route path="/threads"><ThreadsView /></Route><Route path="/saved"><SavedView /></Route><Route path="/drafts"><DraftsView /></Route><Route path="/search"><SearchView /></Route>
      <Route path="/m/:id">{(p) => <Permalink id={p.id} />}</Route>
      <Route path="/c/:id">{(p) => <ChannelView key={p.id} channelId={p.id} />}</Route>
      <Route path="/c/:id/pages/:page?">{(p) => <PagesView channelId={p.id} pageId={p.page} />}</Route>
      <Route path="/work/*?"><WorkRoutes /></Route><Route path="/settings/:tab?">{(p) => <SettingsView tab={p.tab} />}</Route><Route path="/admin/*?"><AdminRoutes /></Route>
      <Route><Empty title="There is nothing at this address">Pick a channel on the left, or check the link.</Empty></Route>
    </Switch></Suspense></main>
    {panel && <aside className="panel" aria-label="Details"><Suspense fallback={<Skeleton />}>
      {panel.kind === 'thread' && <ThreadPanel key={panel.rootId} rootId={panel.rootId} focusId={panel.focusId} />}{panel.kind === 'channel' && <ChannelPanel key={panel.channelId} channelId={panel.channelId} tab={panel.tab} />}{panel.kind === 'user' && <UserPanel key={panel.userId} userId={panel.userId} />}{panel.kind === 'jira' && <JiraPanel key={panel.key} issueKey={panel.key} />}{panel.kind === 'run' && <RunPanel key={panel.runId} runId={panel.runId} />}
    </Suspense></aside>}
    <Suspense><CallDock /></Suspense><Dialogs />
  </div></Router>
}
