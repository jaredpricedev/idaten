import { useState } from 'react'
import { Plus } from 'lucide-react'
import { api, type List } from '@/api/client'
import type { AccessToken, Bot, ID, IncomingWebhook, OutgoingWebhook, SlashCommand, Team } from '@/api/types'
import { Button, Dialog, Field, Input, Pill, Select, ask, toast } from '@/ui'
import { can, channelTitle, displayName, need, useStore } from '@/state/store'
import { Load, fail, useLoad } from '@/shell/hooks'
import { ago, stamp } from '@/lib/time'
import { ChannelPicker, ReadOnly, Section, Table, words, type Pick } from './lib'

export function Integrations() {
  const teams = useLoad(() => api.get<List<Team>>(can('teams.manage') ? '/admin/teams' : '/teams').then((r) => r.items), [])
  return <Section title="Integrations and bots" intro="Webhooks and slash commands belong to a team. Bots are accounts that act through access tokens.">
    <Bots />
    <Load from={teams}>{(t) => <Hooks teams={t} />}</Load>
  </Section>
}

/** A secret or token is shown once, here, and never again. */
function Once({ label, value, onClose }: { label: string; value: string; onClose: () => void }) {
  return <Dialog open onClose={onClose} title={label} footer={<><Button onClick={() => navigator.clipboard.writeText(value).then(() => toast('Copied'), () => toast('Select the text and copy it yourself.', { error: true }))}>Copy</Button><Button kind="primary" onClick={onClose}>Done</Button></>}>
    <p>Copy it now. It is not shown again.</p><code className="adm-secret">{value}</code>
  </Dialog>
}

function Bots() {
  const q = useLoad(() => api.get<List<Bot>>('/bots').then((r) => { need(r.items.map((b) => b.ownerId)); return r.items }), [])
  const users = useStore((s) => s.users)
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<ID | null>(null)
  const bot = q.data?.find((b) => b.user.id === open)
  return <>
    <div className="adm-head sub"><h3>Bots</h3>{can('integrations.manage') && <Button small onClick={() => setAdding(true)}><Plus size={15} />New bot</Button>}</div>
    <Load from={q} lines={2}>{(bots) => <Table label="Bots" head={['Bot', 'Owner', 'Tokens', 'Status']} empty={!bots.length && 'No bots yet.'}>
      {bots.map((b) => <tr key={b.user.id}><td><button type="button" className="adm-link" onClick={() => setOpen(b.user.id)}>{b.user.displayName || b.user.username}<span className="muted"> @{b.user.username}</span></button></td>
        <td>{displayName(users[b.ownerId])}</td><td className="num">{b.tokens.length}</td><td>{b.user.deactivatedAt ? <Pill tone="danger">Off</Pill> : 'Active'}</td></tr>)}
    </Table>}</Load>
    {adding && <NewBot onClose={() => setAdding(false)} onDone={() => { setAdding(false); q.reload() }} />}
    {bot && <BotDialog bot={bot} onClose={() => setOpen(null)} onChanged={q.reload} />}
  </>
}

function NewBot({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [username, setUsername] = useState('')
  const [name, setName] = useState('')
  const save = async () => { try { await api.post('/bots', { username, displayName: name }); onDone() } catch (e) { fail(e) } }
  return <Dialog open onClose={onClose} title="New bot" onSubmit={save} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" disabled={!username}>Create bot</Button></>}>
    <Field label="Username">{(a) => <Input {...a} autoFocus required value={username} onChange={(e) => setUsername(e.target.value)} />}</Field>
    <Field label="Display name">{(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} />}</Field>
  </Dialog>
}

function BotDialog({ bot, onClose, onChanged }: { bot: Bot; onClose: () => void; onChanged: () => void }) {
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const off = !!bot.user.deactivatedAt
  const create = async () => { try { const t = await api.post<AccessToken>(`/bots/${bot.user.id}/tokens`, { name, expiresAt: null }); setToken(t.token ?? ''); setName(''); onChanged() } catch (e) { fail(e) } }
  const revoke = async (t: AccessToken) => {
    if (!(await ask({ title: `Revoke ${t.name}?`, body: 'Anything using this token stops working at once.', action: 'Revoke token', danger: true }))) return
    try { await api.del(`/bots/${bot.user.id}/tokens/${t.id}`); onChanged() } catch (e) { fail(e) }
  }
  const toggle = async () => {
    if (!off && !(await ask({ title: `Turn off @${bot.user.username}?`, body: 'Its tokens are revoked. Its messages stay.', action: 'Turn off bot', danger: true }))) return
    try { await api.patch('/bots/' + bot.user.id, { deactivated: !off }); onChanged() } catch (e) { fail(e) }
  }
  return <Dialog open onClose={onClose} title={bot.user.displayName || bot.user.username} footer={<><Button kind={off ? undefined : 'danger'} onClick={toggle}>{off ? 'Turn on bot' : 'Turn off bot'}</Button><span className="grow" /><Button onClick={onClose}>Close</Button></>}>
    <ul className="adm-rows">{bot.tokens.map((t) => <li key={t.id}><span className="grow">{t.name}<span className="muted small">, {t.lastUsedAt ? `used ${ago(t.lastUsedAt)}` : 'never used'}</span></span><Button small kind="danger" onClick={() => revoke(t)}>Revoke</Button></li>)}
      {!bot.tokens.length && <li className="muted small">No tokens.</li>}</ul>
    {!off && <form className="adm-inline" onSubmit={(e) => { e.preventDefault(); void create() }}>
      <Field label="New token for">{(a) => <Input {...a} required placeholder="What will use it" value={name} onChange={(e) => setName(e.target.value)} />}</Field><Button type="submit" disabled={!name.trim()}>Create token</Button></form>}
    {token && <Once label="New token" value={token} onClose={() => setToken('')} />}
  </Dialog>
}

type Kind = 'incoming' | 'outgoing' | 'command'

function Hooks({ teams }: { teams: Team[] }) {
  const [team, setTeam] = useState(teams[0]?.id ?? '')
  const channels = useStore((s) => s.channels)
  const q = useLoad(async () => {
    if (!team) return null
    const [i, o, c] = await Promise.all([api.get<List<IncomingWebhook>>(`/teams/${team}/webhooks/incoming`), api.get<List<OutgoingWebhook>>(`/teams/${team}/webhooks/outgoing`), api.get<List<SlashCommand>>(`/teams/${team}/commands`)])
    return { incoming: i.items, outgoing: o.items, commands: c.items.filter((x) => x.id) }
  }, [team])
  const [adding, setAdding] = useState<Kind | null>(null)
  const [secret, setSecret] = useState('')
  const where = (id: ID | null) => (!id ? 'All public channels' : channels[id] ? channelTitle(channels[id]) : <span className="mono">{id.slice(-8)}</span>)
  const del = async (path: string, what: string) => {
    if (!(await ask({ title: `Delete ${what}?`, body: 'Whatever uses it stops working.', action: 'Delete', danger: true }))) return
    try { await api.del(path); q.reload() } catch (e) { fail(e) }
  }
  const test = async (h: OutgoingWebhook) => { try { await api.post(`/webhooks/outgoing/${h.id}/test`); toast('Test sent'); q.reload() } catch (e) { fail(e) } }
  const add = (kind: Kind, label: string) => <Button small onClick={() => setAdding(kind)}><Plus size={15} />{label}</Button>
  if (!teams.length) return <p className="muted small">Create a team first.</p>
  return <>
    <div className="adm-filters"><label className="adm-check">Team <Select value={team} onChange={(e) => setTeam(e.target.value)}>{teams.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}</Select></label></div>
    <Load from={q}>{(d) => d && <>
      <div className="adm-head sub"><h3>Incoming webhooks</h3>{add('incoming', 'New incoming webhook')}</div>
      <Table label="Incoming webhooks" head={['Name', 'Posts to', 'Address', 'Last used', '']} empty={!d.incoming.length && 'None in this team.'}>
        {d.incoming.map((h) => <tr key={h.id}><td>{h.name}</td><td>{where(h.channelId)}</td>
          <td>{h.url ? <button type="button" className="adm-link" onClick={() => setSecret(h.url)}>Show address</button> : <span className="muted">Hidden</span>}</td>
          <td>{h.lastUsedAt ? stamp(h.lastUsedAt) : 'Never'}</td><td><Button small kind="danger" onClick={() => del('/webhooks/incoming/' + h.id, h.name)}>Delete</Button></td></tr>)}
      </Table>
      <div className="adm-head sub"><h3>Outgoing webhooks</h3>{add('outgoing', 'New outgoing webhook')}</div>
      <Table label="Outgoing webhooks" head={['Name', 'From', 'Trigger words', 'Sends to', 'Last result', '']} empty={!d.outgoing.length && 'None in this team.'}>
        {d.outgoing.map((h) => <tr key={h.id}><td>{h.name}{!h.enabled && <> <Pill tone="warn">Off</Pill></>}</td><td>{where(h.channelId)}</td><td>{h.triggerWords.join(', ') || 'Every message'}</td><td className="mono adm-url">{h.url}</td>
          <td className={h.lastError ? 'adm-bad' : ''}>{h.lastError || (h.lastStatus ? `HTTP ${h.lastStatus}` : 'Not run')}</td>
          <td className="adm-rowacts"><Button small onClick={() => test(h)}>Test</Button><Button small onClick={async () => { try { await api.patch('/webhooks/outgoing/' + h.id, { enabled: !h.enabled }); q.reload() } catch (e) { fail(e) } }}>{h.enabled ? 'Turn off' : 'Turn on'}</Button><Button small kind="danger" onClick={() => del('/webhooks/outgoing/' + h.id, h.name)}>Delete</Button></td></tr>)}
      </Table>
      <div className="adm-head sub"><h3>Slash commands</h3>{add('command', 'New slash command')}</div>
      <Table label="Slash commands" head={['Command', 'Description', 'Sends to', '']} empty={!d.commands.length && 'None in this team.'}>
        {d.commands.map((c) => <tr key={c.id}><td className="mono">/{c.trigger}</td><td>{c.description}</td><td className="mono adm-url">{c.url}</td><td><Button small kind="danger" onClick={() => del('/commands/' + c.id, '/' + c.trigger)}>Delete</Button></td></tr>)}
      </Table>
    </>}</Load>
    {adding && <NewHook kind={adding} team={team} onClose={() => setAdding(null)} onDone={(s) => { setAdding(null); if (s) setSecret(s); q.reload() }} />}
    {secret && <Once label="Copy this" value={secret} onClose={() => setSecret('')} />}
  </>
}

function NewHook({ kind, team, onClose, onDone }: { kind: Kind; team: ID; onClose: () => void; onDone: (secret?: string) => void }) {
  const [name, setName] = useState('')
  const [url, setUrl] = useState('')
  const [triggers, setTriggers] = useState('')
  const [channel, setChannel] = useState<Pick[]>([])
  const title = { incoming: 'New incoming webhook', outgoing: 'New outgoing webhook', command: 'New slash command' }[kind]
  const save = async () => {
    try {
      if (kind === 'incoming') onDone((await api.post<IncomingWebhook>(`/teams/${team}/webhooks/incoming`, { name, channelId: channel[0]?.id })).url)
      else if (kind === 'outgoing') onDone((await api.post<OutgoingWebhook>(`/teams/${team}/webhooks/outgoing`, { name, url, channelId: channel[0]?.id ?? null, triggerWords: words(triggers) })).secret)
      else onDone((await api.post<SlashCommand>(`/teams/${team}/commands`, { trigger: name, url, description: triggers, hint: '' })).secret)
    } catch (e) { fail(e) }
  }
  return <Dialog open onClose={onClose} title={title} onSubmit={save} footer={<><Button onClick={onClose}>Cancel</Button><Button kind="primary" type="submit" disabled={!name || (kind !== 'incoming' && !url) || (kind === 'incoming' && !channel.length)}>Create</Button></>}>
    <Field label={kind === 'command' ? 'Command word' : 'Name'}>{(a) => <Input {...a} autoFocus required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
    {kind !== 'command' && <ChannelPicker one label={kind === 'incoming' ? 'Channel it posts to' : 'Channel it watches (empty: all public channels)'} chosen={channel} onChange={setChannel} />}
    {kind !== 'incoming' && <Field label="Address to send to">{(a) => <Input {...a} type="url" required value={url} onChange={(e) => setUrl(e.target.value)} />}</Field>}
    {kind === 'outgoing' && <Field label="Trigger words" hint="Separated by commas. Empty sends every message from the chosen channel.">{(a) => <Input {...a} value={triggers} onChange={(e) => setTriggers(e.target.value)} />}</Field>}
    {kind === 'command' && <Field label="Description">{(a) => <Input {...a} value={triggers} onChange={(e) => setTriggers(e.target.value)} />}</Field>}
    <ReadOnly>Internal addresses work only when the server is configured to allow that host.</ReadOnly>
  </Dialog>
}
