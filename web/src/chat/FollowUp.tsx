import { useState } from 'react'
import { When } from './When'
import { AlarmClock } from 'lucide-react'
import type { Message } from '@/api/types'
import { fail } from '@/shell/hooks'
import { go } from '@/shell/nav'
import { saveMessage, useStore } from '@/state/store'
import { Button, toast } from '@/ui'
import { whenText } from './actions'
import './follow-up.css'

export function FollowUp({ message }: { message: Message }) {
  const [open, setOpen] = useState(false)
  return <>
    <Button small kind="quiet" aria-label="Remind me if no reply" title="Remind me if no reply" onClick={() => setOpen(true)}>
      <AlarmClock size={16} aria-hidden /><span className="follow-label">If no reply</span>
    </Button>
    {open && <FollowUpDialog message={message} onClose={() => setOpen(false)} />}
  </>
}

export function FollowUpDialog({ message, onClose }: { message: Message; onClose: () => void }) {
  const direct = useStore((s) => !message.rootId && s.channels[message.channelId]?.kind === 'dm')
  const schedule = async (time: Date) => {
    onClose()
    try {
      await saveMessage(message, true, time.toISOString(), true)
      toast(`If nobody replies, you’ll be reminded ${whenText(time)}.`, {
        ms: 6500, action: { label: 'See follow-ups', run: () => go('/saved?followUps=true') },
      })
    } catch (e) { fail(e) }
  }
  return <When title="Remind me if no reply" action="Set follow-up" onClose={onClose} onPick={(time) => void schedule(time)}
    intro={<>A new reply from someone else {direct ? 'in this direct conversation or its thread' : 'in this thread'} cancels the reminder. The message stays in Saved. This replaces any existing reminder on this message.</>} />
}
