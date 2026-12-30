// Says all the time that nothing here is real, and leads out of it.
import { FlaskConical } from 'lucide-react'
import { showWalks } from '@/guide/state'
import { Button } from '@/ui'
import { leave } from './on'
import './bar.css'

export function PracticeBar() {
  return <div className="pr-bar" role="region" aria-label="Practice space"><FlaskConical size={16} aria-hidden /><p><b>Practice space.</b> Nothing here is real<span>: the people and messages are made up, and nothing you do reaches anybody</span>.</p>
    <Button small onClick={showWalks}>Walkthroughs</Button><Button small kind="primary" onClick={leave}>Leave</Button></div>
}
