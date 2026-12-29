// What an upgrade step shows of its stage's playbook: the offer to start it, the run, and the offer to mark the step.
import { ListChecks } from 'lucide-react'
import { Link } from 'wouter'
import type { ID, Upgrade, UpgradeStep } from '@/api/types'
import { openDialog } from '@/state/panel'
import { Button } from '@/ui'
import { Person } from './common'
import { progress, stepName } from './upgrades'

/** Marking after a run is the ordinary "done", naming the run, so that the server holds it to the offer. */
export const confirmRun = (send: (action: string, step: string, more: Record<string, unknown>) => Promise<boolean>, step: UpgradeStep) => send('done', step.id, { run: step.run!.id })
export const openTasks = (n: number) => (n > 0 ? `${n} ${n === 1 ? 'task was' : 'tasks were'} left open.` : '')

export function Confirm({ label, open, busy, confirm }: { label: string; open: number; busy?: boolean; confirm: () => void }) {
  return <div className="up-offer" role="group" aria-label={`Mark ${label} done`}>
    <span>The run is finished. Mark {label} done? {open > 0 && <span className="up-warn">▲ {openTasks(open)}</span>}</span>
    <Button small kind="primary" busy={busy} onClick={confirm}>Mark it done</Button>
  </div>
}

export function RunOfStep({ u, step, teamId, busy, confirm }: { u: Upgrade; step: UpgradeStep; teamId: ID; busy: boolean; confirm: () => void }) {
  const { run, playbook, offer } = step
  return <>
    {run && <div className="up-rowline"><ListChecks size={15} aria-hidden />
      {run.canOpen ? <Link href={'/work/runs/' + run.id}>{run.name}</Link> : <span>A run in a channel you are not in</span>}
      <span className="muted">{run.status === 'finished' ? 'Finished' : 'Under way'}{run.canOpen && `, ${progress(run)}`}</span><Person id={run.ownerId} teamId={teamId} /></div>}
    {offer === 'confirm' && <Confirm label={stepName(step.label, step.id)} open={run!.canOpen ? run!.total - run!.done : 0} busy={busy} confirm={confirm} />}
    {offer === 'start' && <div className="up-offer"><span>Playbook for this stage: <strong>{playbook!.name}</strong></span>
      <Button small kind={run ? 'quiet' : 'primary'} onClick={() => openDialog({ kind: 'run-start', upgradeId: u.id, step: step.id })}>{run ? 'Start another run' : 'Start the playbook'}</Button></div>}
    {playbook?.removed && step.state !== 'done' && <p className="muted">The playbook was removed. This step is marked as usual.</p>}
  </>
}
