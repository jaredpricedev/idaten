import { useState } from 'react'
import { Play, PencilLine, Trash2 } from 'lucide-react'
import { Button, IconButton, Input, Select, ask } from '@/ui'
import { useMe, savePrefs } from '@/state/store'
import { fail } from '@/shell/hooks'
import { runMacro } from '@/shell/personal'
import { macros, plan, steps } from '@/shell/shortcuts'

const groups = [...new Set(Object.values(steps).map((step) => step.group))]
const example = ['focus-on-call', 'incident', 'work/replay']
export function Macros() {
  const list = macros(useMe().prefs)
  const [name, setName] = useState(''), [actions, setActions] = useState(example), [edit, setEdit] = useState(-1), [busy, setBusy] = useState(false)
  const title = name.trim(), duplicate = !!title && list.some((m, i) => i !== edit && m.name.toLowerCase() === title.toLowerCase())
  const nextAction = Object.keys(steps).find((key) => !actions.some((id) => steps[id].group === steps[key].group))
  function reset() { setEdit(-1); setName(''); setActions(example) }
  async function store(remove = -1) {
    const next = [...list]
    if (remove >= 0) {
      if (!(await ask({ title: 'Delete this macro?', body: list[remove].name, action: 'Delete', danger: true }))) return
      next.splice(remove, 1)
    } else next.splice(edit < 0 ? next.length : edit, edit < 0 ? 0 : 1, { name: title, actions })
    setBusy(true)
    try { await savePrefs({ macros: next }); reset() } catch (e) { fail(e) } finally { setBusy(false) }
  }
  return <div className="sh-form macro-form">
    <p className="muted">Combine personal settings with a destination. Run a macro here or type &gt; and its name in Find anything.</p>
    {list.map((m, i) => <div key={i} className="set-row">
      <div className="grow"><b>{m.name}</b><span className="sh-block small muted">{m.actions.map((id) => steps[id].label).join(' · ')}</span></div>
      <div className="row">
        <IconButton label={'Run ' + m.name} onClick={() => void runMacro(m)}><Play size={16} /></IconButton>
        <IconButton label={'Edit ' + m.name} onClick={() => { setEdit(i); setName(m.name); setActions(m.actions) }}><PencilLine size={16} /></IconButton>
        <IconButton label={'Delete ' + m.name} onClick={() => void store(i)}><Trash2 size={16} /></IconButton>
      </div>
    </div>)}
    {list.length < 10 || edit >= 0 ? <form className="sh-form" onSubmit={(e) => { e.preventDefault(); if (!duplicate && title && plan(actions) && !busy) void store() }}>
      <h3>{edit >= 0 ? 'Edit macro' : 'New macro'}</h3>
      <Input aria-label="Macro name" value={name} placeholder="Name, e.g. Start my shift" maxLength={48} onChange={(e) => setName(e.target.value)} />
      {duplicate && <p role="alert">Choose a different name.</p>}
      {actions.map((id, i) => <div className="row" key={i}>
        <Select className="grow" aria-label={'Action ' + (i + 1)} value={id} onChange={(e) => setActions(actions.with(i, e.target.value))}>
          {groups.map((group) => <optgroup key={group} label={group} disabled={actions.some((a, j) => j !== i && steps[a].group === group)}>
            {Object.entries(steps).filter(([, step]) => step.group === group).map(([key, step]) => <option key={key} value={key}>{step.label}</option>)}
          </optgroup>)}
        </Select>
        <IconButton label={'Remove action ' + (i + 1)} disabled={actions.length <= 2} onClick={() => setActions(actions.filter((_, j) => j !== i))}><Trash2 size={16} /></IconButton>
      </div>)}
      <div className="row wrap">
        <Button disabled={!nextAction} onClick={() => nextAction && setActions([...actions, nextAction])}>Add action</Button>
        <span className="grow" />
        {edit >= 0 && <Button onClick={reset}>Cancel</Button>}
        <Button kind="primary" type="submit" disabled={!title || duplicate || !plan(actions)} busy={busy}>Save macro</Button>
      </div>
    </form> : <p className="muted">You have ten macros. Remove one to create another.</p>}
  </div>
}
