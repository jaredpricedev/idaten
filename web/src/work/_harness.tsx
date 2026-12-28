import { createRoot } from 'react-dom/client'
import { useEffect, useState } from 'react'
import '@/styles/base.css'
import '@/shell/shell.css'
import { start, useStore } from '@/state/store'
import { useDialog, usePanel, openDialog } from '@/state/panel'
import { AskHost, TipProvider, Toasts } from '@/ui'
import { ChannelIntegrations, JiraCards, JiraPanel, JiraSubscriptions, RunCard, RunPanel, WorkDialogs } from '.'

const q = new URLSearchParams(location.search)
function H() {
  const ready = useStore((s) => s.phase === 'ready'), theme = q.get('theme') ?? 'light'
  const panel = usePanel((s) => s.panel), dialog = useDialog((s) => s.dialog)
  const [ids, setIds] = useState<any>(null)
  useEffect(() => { document.documentElement.dataset.theme = theme; const d = q.get('dialog'); if (ready && d) openDialog(JSON.parse(d)); setIds(JSON.parse(q.get('ids') ?? '{}')) }, [ready, theme])
  if (!ready || !ids) return null
  const view = q.get('view')
  return <TipProvider><div style={{ display: 'flex', background: 'var(--surface)', color: 'var(--ink)', minHeight: '100vh', flexWrap: 'wrap', alignItems: 'flex-start' }}>
    <div style={{ padding: 16, flex: '1 1 340px', minWidth: 0, maxWidth: 600 }}>
      {view === 'cards' && <><JiraCards keys={[ids.cil, 'PLAT-4', 'PLAT-4', 'NOPE-1']} /><JiraCards keys={['SEC-1']} /><RunCard runId={ids.run} /></>}
      {view === 'integrations' && <><ChannelIntegrations channelId={ids.plat} teamId={ids.team} /><JiraSubscriptions channelId={ids.plat} /></>}
    </div>
    {panel && <aside className="panel" style={{ width: 'min(420px,100vw)', height: '100vh', display: 'flex', flexDirection: 'column', borderLeft: '1px solid var(--line)', marginLeft: 'auto' }}>{panel.kind === 'jira' && <JiraPanel key={panel.key} issueKey={panel.key} />}{panel.kind === 'run' && <RunPanel runId={panel.runId} />}</aside>}
    <WorkDialogs dialog={dialog} onClose={() => openDialog(null)} />
  </div><Toasts /><AskHost /></TipProvider>
}
createRoot(document.getElementById('root')!).render(<H />)
void start()
