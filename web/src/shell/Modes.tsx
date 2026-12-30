import { useState } from 'react'
import { History, NotebookPen, PauseCircle, Siren, Sparkles, X } from 'lucide-react'
import { useLocation } from 'wouter'
import { api } from '@/api/client'
import type { AlertList, ID, Message, Prefs } from '@/api/types'
import { useReloadOn } from '@/state/useReloadOn'
import { channelTitle, savePrefs, useMe, useStore } from '@/state/store'
import { openPanel } from '@/state/panel'
import { Button, Dialog, IconButton, type MenuEntry } from '@/ui'
import { resume, unpark } from './personal'
import { parked, PROFILES } from './shortcuts'
import { fail, useLoad } from './hooks'
import { go } from './nav'

export function modeItems(p: Prefs): (MenuEntry | 'sep' | { heading: string })[] {
  const update = (v: Prefs) => () => void savePrefs(v).catch(fail)
  return [
    { heading: 'Focus profile' },
    ...PROFILES.map(([focusProfile, label]) => ({ label, checked: (p.focusProfile ?? 'available') === focusProfile, onSelect: update({ focusProfile }) })),
    'sep',
    { label: 'Incident mode', icon: <Siren size={16} />, checked: !!p.incidentMode, onSelect: update({ incidentMode: !p.incidentMode }) },
    { label: 'Ultra mode', icon: <Sparkles size={16} />, checked: !!p.ultra, onSelect: update({ ultra: !p.ultra }) },
    { label: 'Pause animations', hidden: !p.ultra, checked: !!p.ultraPaused, onSelect: update({ ultraPaused: !p.ultraPaused }) },
  ]
}

// Ask for the same counts as the Alerts panel, including alerts older than the loaded conversation.
function IncidentAlerts({ channelId }: { channelId: ID }) {
  const q = useLoad((signal) => api.get<AlertList>('/channels/' + channelId + '/alerts', { state: 'open' }, signal), [channelId])
  useReloadOn(['message.new', 'message.updated', 'message.deleted'], q.reload, (d: { channelId?: ID; message?: Message }) =>
    d.message ? d.message.channelId === channelId && !!d.message.props?.alert : d.channelId === channelId)
  if (q.error || !q.data?.firing) return null
  const { firing, unowned } = q.data
  return <Button className="incident-alerts" kind="quiet" small onClick={() => openPanel({ kind: 'channel', channelId, tab: 'alerts' })}>
    <span aria-live="polite">{firing} firing<span> · {unowned ? unowned + ' unclaimed' : 'all claimed'}</span></span>
  </Button>
}

export function IncidentBar() {
  const enabled = useStore((s) => s.me?.prefs.incidentMode)
  const [loc] = useLocation()
  const id = loc.match(/^\/c\/([^/]+)/)?.[1]
  const teamChannel = useStore((s) => id && s.channels[id]?.teamId ? id : null)
  const showAlerts = useStore((s) => teamChannel && !!s.teams[s.channels[teamChannel]?.teamId ?? '']?.role)
  if (!enabled) return null
  const show = (to: string) => {
    openPanel(null)
    const channel = teamChannel || (loc.startsWith('/work/') && new URLSearchParams(location.search).get('channel'))
    go('/work/' + to + (channel ? '?channel=' + encodeURIComponent(channel) : ''))
  }
  return <div className="incident-strip" role="region" aria-label="Incident mode">
    <Siren size={16} aria-hidden /><b>Incident mode</b>
    {showAlerts && teamChannel && <IncidentAlerts key={teamChannel} channelId={teamChannel} />}
    <Button className="incident-catch" kind="quiet" small onClick={() => { openPanel(null); go('/catch-up') }}>Catch up</Button>
    <Button kind="quiet" small onClick={() => show('replay')}><History size={15} aria-hidden />Replay</Button>
    <Button kind="quiet" small onClick={() => show('handover')}><NotebookPen size={15} aria-hidden />Handover</Button>
    <IconButton small label="End Incident mode" onClick={() => void savePrefs({ incidentMode: false }).catch(fail)}><X size={16} /></IconButton>
  </div>
}

export function ParkedMenu() {
  const items = parked(useMe().prefs), channels = useStore((s) => s.channels)
  const [open, setOpen] = useState(false)
  if (!items.length) return null
  return <>
    <button type="button" className="side-row side-parked" onClick={() => setOpen(true)}><span className="side-icon"><PauseCircle size={17} /></span>Parked<span className="side-count num">{items.length}</span></button>
    {open && <Dialog open title="Parked conversations" onClose={() => setOpen(false)}>
      <p className="muted">Resume where you stopped reading. Parking leaves notifications unchanged.</p>
      {items.map((p) => {
        const c = channels[p.channelId], title = c?.role ? channelTitle(c) : 'Unavailable conversation'
        return <div className="row" key={p.channelId}>
          <button type="button" className="sh-pick grow" disabled={!c?.role} onClick={() => { setOpen(false); resume(p) }}><span className="truncate grow">{title}</span><span className="small muted">{p.rootId ? 'Thread' : 'Channel'}</span></button>
          <IconButton label={'Remove ' + title} onClick={() => { if (items.length === 1) setOpen(false); void unpark(p.channelId) }}><X size={16} /></IconButton>
        </div>
      })}
    </Dialog>}
  </>
}
