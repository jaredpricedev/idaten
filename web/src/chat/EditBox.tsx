import { useRef, useState } from 'react'
import type { Message } from '@/api/types'
import { editMessage } from '@/state/store'
import { Button } from '@/ui'
import { Editor, type EditorHandle } from './Editor'
import { remove } from './actions'

/** What was typed survives an accidental close, until the edit is saved or cancelled. */
const kept = new Map<string, string>()
export function EditBox({ m, done }: { m: Message; done: () => void }) {
  const [text, setText] = useState(() => kept.get(m.id) ?? m.body), [busy, setBusy] = useState(false), [error, setError] = useState(''); const ed = useRef<EditorHandle>(null)
  const change = (v: string) => { setText(v); kept.set(m.id, v) }
  const end = () => { kept.delete(m.id); done() }
  const save = async () => {
    if (busy) return; if (text === m.body) return end(); if (!text.trim() && !m.files.length) { end(); return void remove(m) }
    setBusy(true); setError(''); try { await editMessage(m.id, text); end() } catch (e) { setError((e as Error).message); setBusy(false) }
  }
  return <div className="editbox"><div className="cmp-box"><Editor ref={ed} value={text} onChange={change} onSubmit={() => void save()} onEscape={end} channelId={m.channelId} label="Edit message" autoFocus /></div>
    {error && <p className="error small" role="alert">{error}</p>}<div className="row"><Button small kind="primary" busy={busy} onClick={() => void save()}>Save</Button><Button small kind="quiet" onClick={end}>Cancel</Button></div></div>
}
