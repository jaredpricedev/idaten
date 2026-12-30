import React from 'react'
import { useSelector } from 'react-redux'
import { PLUGIN_ID, changes, go, show, useNav } from './api'
import css from './styles.css'
import { Tickets } from './Tickets'
import { Button, HeaderIcon, iconURL } from './ui'
import { UpgradeList, UpgradeOne } from './Upgrades'
import { findKey, readCommand } from './words'

const TITLE = 'Upgrades and tickets'
const CHANGED = `custom_${PLUGIN_ID}_changed`

function Panel() {
  const nav = useNav(); const teamId = useSelector((s) => s.entities.teams.currentTeamId) as string
  return <div className="upg-root">
    <div className="upg-seg upg-tabs" role="group" aria-label="What to show">{(['upgrades', 'tickets'] as const).map((t) => <button key={t} type="button" aria-pressed={nav.tab === t} onClick={() => go({ tab: t, back: undefined })}>{t === 'upgrades' ? 'Upgrades' : 'Tickets'}</button>)}</div>
    <div className="upg-body">
      {nav.tab === 'tickets' ? <Tickets nav={nav} /> : nav.upgrade ? <UpgradeOne key={nav.upgrade} id={nav.upgrade} /> : teamId ? <UpgradeList key={teamId} teamId={teamId} ended={nav.ended} /> : <p className="upg-muted">Open a team to see its upgrades.</p>}
    </div>
  </div>
}

class Plugin {
  private style?: HTMLStyleElement

  initialize(registry: any, store: any) {
    this.style = document.head.appendChild(document.createElement('style'))
    this.style.textContent = css

    const rhs = registry.registerRightHandSidebarComponent(Panel, TITLE)
    const toggle = () => store.dispatch(rhs.toggleRHSPlugin)
    const open = () => store.dispatch(rhs.showRHSPlugin)
    registry.registerAppBarComponent(iconURL, toggle, TITLE)
    // Mattermost leaves this one out while the app bar is on, so there is never a second button.
    registry.registerChannelHeaderButtonAction(<HeaderIcon />, toggle, TITLE, TITLE)

    registry.registerWebSocketEventHandler(CHANGED, (m: { data: { teamId: string; upgradeId?: string } }) => changes.emit(m.data))
    registry.registerReconnectHandler(() => changes.emit({}))

    registry.registerSlashCommandWillBePostedHook((message: string, args: object) => {
      const c = readCommand(message)
      if (!c) return { message, args }
      show(c); open()
      return {} // handled here, so nothing is sent
    })

    const keyOf = (postId: string) => findKey(store.getState().entities.posts.posts[postId]?.message ?? '')
    registry.registerPostDropdownMenuAction('Open ticket in side panel', (postId: string) => { const ticket = keyOf(postId); if (ticket) { show({ tab: 'tickets', ticket }); open() } }, (postId: string) => !!keyOf(postId))

    registry.registerPostMessageAttachmentComponent(({ postId }: { postId: string }) => {
      const id = useSelector((s) => s.entities.posts.posts[postId]?.props?.upgradeId) as unknown
      // Anybody can put anything in a post's props: only something shaped like an id is used.
      if (typeof id !== 'string' || !/^[a-z0-9]{26}$/.test(id)) return null
      return <div><Button onClick={() => { show({ upgrade: id }); open() }}>Open upgrade</Button></div>
    })
  }

  uninitialize() {
    this.style?.remove()
  }
}

window.registerPlugin(PLUGIN_ID, new Plugin())
