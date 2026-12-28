import { useEffect, useRef } from 'react'
import { Link, useLocation } from 'wouter'
import { Empty } from '@/ui'
import { can } from '@/state/store'
import { Overview } from './Overview'
import { People } from './People'
import { Groups } from './Groups'
import { Roles } from './Roles'
import { Teams } from './Teams'
import { Integrations } from './Integrations'
import { Settings } from './Settings'
import { Audit } from './Audit'
import { Compliance } from './Compliance'
import './admin.css'

const PAGES = [
  ['overview', 'Overview', 'settings.read'], ['people', 'People', 'users.read'], ['groups', 'Groups', 'groups.manage'], ['roles', 'Roles', 'roles.manage'],
  ['teams', 'Teams and channels', 'teams.manage'], ['integrations', 'Integrations and bots', 'integrations.manage'], ['settings', 'Settings', 'settings.read'],
  ['audit', 'Audit log', 'audit.read'], ['compliance', 'Compliance', 'compliance.manage'],
] as const

export function AdminRoutes() {
  const [path, go] = useLocation()
  const [, , page = '', tab = '', arg] = path.split('/')
  const allowed = PAGES.filter(([, , p]) => can(p))
  const current = allowed.find(([id]) => id === page)
  useEffect(() => { if (!page && allowed[0]) go('/admin/' + allowed[0][0], { replace: true }) }, [page, allowed[0]?.[0]])
  const nav = useRef<HTMLElement>(null)
  // On a narrow screen the sections scroll sideways; keep the current one in sight.
  useEffect(() => { nav.current?.querySelector('[aria-current]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' }) }, [page])
  if (!allowed.length) return <Empty title="Administration">Your account has no administrative permissions. Ask a system admin if you need them.</Empty>
  return <div className="adm">
    <header className="view-head"><h1>Administration</h1></header>
    <div className="adm-cols">
      <nav ref={nav} className="adm-nav" aria-label="Administration">{allowed.map(([id, label]) => <Link key={id} href={'/admin/' + id} aria-current={page === id ? 'page' : undefined}>{label}</Link>)}</nav>
      <div className="adm-main scroll">
        {!current ? (page ? <Empty title="You cannot see this page">It does not exist, or your account lacks the permission for it.</Empty> : null)
          : page === 'overview' ? <Overview /> : page === 'people' ? <People /> : page === 'groups' ? <Groups /> : page === 'roles' ? <Roles />
          : page === 'teams' ? <Teams /> : page === 'integrations' ? <Integrations /> : page === 'settings' ? <Settings tab={tab} />
          : page === 'audit' ? <Audit /> : <Compliance tab={tab} arg={arg} />}
      </div>
    </div>
  </div>
}
