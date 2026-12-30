import { useState, type ReactNode } from 'react'
import { Button, Dialog, Field, Input } from '@/ui'
import { localInput, whenText } from './actions'

export function When({ title, action, onClose, onPick, intro }: { intro?: ReactNode; title: string; action: string; onClose: () => void; onPick: (d: Date) => void }) {
  const [v, setV] = useState(() => localInput(new Date(Date.now() + 3600000))); const d = new Date(v), ok = +d > Date.now()
  return <Dialog open onClose={onClose} title={title} width={400} onSubmit={() => ok && onPick(d)} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" disabled={!ok}>{action}</Button></>}>
    {intro && <p className="muted">{intro}</p>}
    <Field label="Date and time" hint={ok ? `${whenText(d)[0].toUpperCase()}${whenText(d).slice(1)}, your time` : undefined} error={ok ? undefined : 'Choose a time in the future.'}>{(a) => <Input {...a} type="datetime-local" value={v} min={localInput(new Date())} onChange={(e) => setV(e.target.value)} />}</Field></Dialog>
}
