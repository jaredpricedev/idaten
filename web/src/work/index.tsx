// Jira, boards, playbooks and runs.
import { useEffect, useRef, type RefObject } from 'react'
import { Link, Redirect, Route, Switch, useLocation, useSearch } from 'wouter'
import { openDialog, type AppDialog } from '@/state/panel'
import { useStore } from '@/state/store'
import { Button, Empty, Select } from '@/ui'
import { useTeam } from './common'
import { Boards } from './Boards'
import { BoardView } from './BoardView'
import { CreateIssue } from './CreateIssue'
import { JiraSearch } from './JiraSearch'
import { MyWork } from './MyWork'
import { PlaybookPage, Playbooks } from './Playbooks'
import { RunPage, Runs } from './RunView'
import { StartRun, StartStepRun } from './StartRun'
import { UpgradePage, Upgrades } from './Upgrades'
import { Running } from './Running'
import { Week } from './Week'
import { ShiftView } from './ShiftView'

export { JiraPanel } from './JiraPanel'
export { JiraCards } from './JiraCards'
export { RunPanel, RunCard } from './RunView'
export { UpgradeEmbed } from './Upgrades'
export { RunningPanel } from './RunningPanel'
export { ChannelAlerts, ChannelIntegrations } from './Integrations'
export { JiraSubscriptions } from './Subscriptions'

export function WorkDialogs({ dialog, onClose }: { dialog: AppDialog | null; onClose: () => void }) {
  if (dialog?.kind === 'jira-create') return <CreateIssue key={dialog.messageId} messageId={dialog.messageId} channelId={dialog.channelId} rootId={dialog.rootId} summary={dialog.summary} onClose={onClose} />
  if (dialog?.kind === 'run-start') return dialog.upgradeId ? <StartStepRun upgradeId={dialog.upgradeId} step={dialog.step!} onClose={onClose} /> : <StartRun playbookId={dialog.playbookId} messageId={dialog.messageId} onClose={onClose} />
  return null
}

const TABS = [['/work', 'My work'], ['/work/week', 'This week'], ['/work/jira', 'Jira'], ['/work/boards', 'Boards'], ['/work/upgrades', 'Upgrades'], ['/work/running', 'What runs where'], ['/work/playbooks', 'Playbooks'], ['/work/runs', 'Runs'], ['/work/replay', 'Incident replay'], ['/work/handover', 'Shift handover']] as const

/** The tabs stay on one line and scroll sideways when there is no room: the current one stays in sight, and a side
 * with more beyond it fades. */
function useTabs(ref: RefObject<HTMLElement | null>, here: string) {
  useEffect(() => {
    const el = ref.current; if (!el) return
    const fade = () => { el.toggleAttribute('data-before', el.scrollLeft > 1); el.toggleAttribute('data-after', el.scrollLeft + el.clientWidth < el.scrollWidth - 1) }
    const show = () => {
      const tab = el.querySelector<HTMLElement>('[aria-current]')
      if (tab) { const t = tab.getBoundingClientRect(), n = el.getBoundingClientRect(); if (t.left < n.left + 24) el.scrollLeft += t.left - n.left - 24; else if (t.right > n.right - 24) el.scrollLeft += t.right - n.right + 24 }
      fade()
    }
    // A panel opening or the window changing size moves what is in sight.
    const o = new ResizeObserver(show); o.observe(el); el.addEventListener('scroll', fade, { passive: true }); show()
    return () => { o.disconnect(); el.removeEventListener('scroll', fade) }
  }, [ref, here])
}

export function WorkRoutes() {
  const [path, nav] = useLocation(); const search = useSearch(); const guest = useStore((s) => !!s.me?.isGuest), jira = useStore((s) => !!s.settings?.jiraEnabled)
  const [team, setTeam, teams] = useTeam()
  const here = TABS.slice(1).find(([to]) => path === to || path.startsWith(to + '/'))?.[0] ?? '/work'
  const title = TABS.find(([to]) => to === here)![1]
  // A link may name the team, so that it opens the same record for everybody.
  const asked = new URLSearchParams(search).get('team')
  useEffect(() => { if (asked && asked !== team?.id && teams.some((t) => t.id === asked)) setTeam(asked) }, [asked, teams.length]) // eslint-disable-line react-hooks/exhaustive-deps
  const chooseTeam = (id: string) => { setTeam(id); if (asked) { const p = new URLSearchParams(search); p.delete('team'); nav(path + (p.size ? '?' + p : ''), { replace: true }) } }
  const tabs = useRef<HTMLElement>(null); useTabs(tabs, here)
  useEffect(() => { document.title = `${title} - Work` }, [title])
  const needTeam = here !== '/work' && here !== '/work/jira' && here !== '/work/replay' && here !== '/work/handover'
  return <div className="wk">
    <header className="view-head wk-head">
      <h1>Work</h1>
      <nav aria-label="Work" ref={tabs}>{TABS.filter(([to]) => (jira || to !== '/work/jira') && (!guest || (to !== '/work/playbooks' && to !== '/work/upgrades' && to !== '/work/running'))).map(([to, label]) => <Link key={to} href={to} aria-current={here === to ? 'page' : undefined}>{label}</Link>)}</nav>
      <span className="wk-headend">
        {needTeam && teams.length > 1 && <Select aria-label="Team" value={team?.id ?? ''} onChange={(e) => chooseTeam(e.target.value)}>{teams.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}</Select>}
        {jira && <Button small onClick={() => openDialog({ kind: 'jira-create' })}>New issue</Button>}
      </span>
    </header>
    <div className="view-body scroll">
      {here === '/work/running' && asked && team && !guest && !teams.some((t) => t.id === asked) && <p className="wk-note wk-elsewhere" role="status">That link is for a team you are not in. This is {team.name}.</p>}
      {guest && (here === '/work/upgrades' || here === '/work/running' || here === '/work/playbooks') ? <Empty title="Guests cannot see this">It is for the members of a team. Your boards and tasks are under My work.</Empty>
      : needTeam && !team ? <Empty title="You are not in a team yet">Join or create a team to use boards and playbooks.</Empty> : <Switch>
        <Route path="/work"><MyWork /></Route>
        <Route path="/work/week">{() => <Week key={team!.id} team={team!} />}</Route>
        <Route path="/work/replay"><ShiftView mode="replay" /></Route>
        <Route path="/work/handover"><ShiftView mode="handover" /></Route>
        <Route path="/work/jira"><JiraSearch /></Route>
        <Route path="/work/boards"><Boards teamId={team?.id ?? ''} /></Route>
        <Route path="/work/boards/:id">{(p) => <BoardView key={p.id} boardId={p.id} />}</Route>
        <Route path="/work/upgrades">{() => <Upgrades key={team!.id} teamId={team!.id} />}</Route>
        <Route path="/work/upgrades/:id">{(p) => <UpgradePage key={p.id} id={p.id} />}</Route>
        <Route path="/work/running">{() => <Running key={team!.id} teamId={team!.id} />}</Route>
        <Route path="/work/playbooks"><Playbooks teamId={team?.id ?? ''} /></Route>
        <Route path="/work/playbooks/:id">{(p) => <PlaybookPage key={p.id} id={p.id} teamId={team?.id ?? ''} />}</Route>
        <Route path="/work/runs"><Runs teamId={team?.id ?? ''} /></Route>
        <Route path="/work/runs/:id">{(p) => <RunPage key={p.id} runId={p.id} />}</Route>
        <Route><Redirect to="/work" replace /></Route>
      </Switch>}
    </div>
  </div>
}
