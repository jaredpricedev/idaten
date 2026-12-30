// What posts into a channel and what listens to it, with ready snippets for the platform's tools.
import { Copy, Plus, Trash2 } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { api, Failure, type List } from '@/api/client'
import type { ID, IncomingWebhook, OutgoingWebhook, SlashCommand } from '@/api/types'
import { openPanel } from '@/state/panel'
import { useStore } from '@/state/store'
import { ago } from '@/lib/time'
import { Button, Field, IconButton, Input, Switch, Tabs, ask, toast } from '@/ui'
import { Alerts, OnCall } from './Alerts'
import { ErrorBox, Loading, copy, failed, useLoad } from './common'

export function ChannelIntegrations({ channelId, teamId }: { channelId: ID; teamId: ID }) {
  return <div className="wk-integrations">
    <Incoming channelId={channelId} teamId={teamId} />
    <section><h3>Alerts</h3><p className="muted small">Anything Alertmanager, Grafana or Flux posts here becomes an alert one person can take. A rota says who hears about it first.</p>
      <div><Button small onClick={() => openPanel({ kind: 'channel', channelId, tab: 'alerts' })}>Alerts and on call</Button></div></section>
    <Outgoing channelId={channelId} teamId={teamId} />
    <Commands teamId={teamId} />
  </div>
}

export function ChannelAlerts({ channelId }: { channelId: ID }) { return <div className="wk-integrations"><OnCall channelId={channelId} /><Alerts channelId={channelId} /></div> }

function Section({ title, about, add, children }: { title: string; about: string; add: (close: () => void) => ReactNode; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  return <section><h3>{title}</h3><p className="muted small">{about}</p>{children}
    {open ? add(() => setOpen(false)) : <div><Button small onClick={() => setOpen(true)}><Plus size={14} aria-hidden />Add</Button></div>}
  </section>
}
/** A small form that reports the server's words next to the fields. */
function MiniForm({ submit, close, ready, label, children }: { submit: () => Promise<void>; close: () => void; ready: boolean; label: string; children: (errors: Record<string, string>) => ReactNode }) {
  const [busy, setBusy] = useState(false); const [error, setError] = useState<Failure>()
  return <form className="wk-miniform" aria-label={label} onSubmit={async (e) => { e.preventDefault(); setBusy(true); setError(undefined); try { await submit(); close() } catch (x) { setError(x as Failure) } finally { setBusy(false) } }}>
    {error && <ErrorBox error={error} />}{children(error?.fields ?? {})}
    <div className="row"><Button type="submit" small kind="primary" busy={busy} disabled={!ready}>{label}</Button><Button small onClick={close}>Cancel</Button></div>
  </form>
}
const Code = ({ text, label }: { text: string; label: string }) => <div className="wk-code"><pre tabIndex={0} aria-label={label}>{text}</pre><IconButton small label={'Copy ' + label} onClick={() => void copy(text)}><Copy size={14} /></IconButton></div>
const remove = async (what: string, name: string, path: string, then: () => unknown) => { if (await ask({ title: `Delete this ${what}?`, body: `“${name}” stops working at once.`, action: `Delete ${what}`, danger: true })) { try { await api.del(path); await then() } catch (e) { failed(e) } } }

function Incoming({ channelId, teamId }: { channelId: ID; teamId: ID }) {
  const q = useLoad('in' + teamId, async () => (await api.get<List<IncomingWebhook>>(`/teams/${teamId}/webhooks/incoming`)).items)
  const [name, setName] = useState(''); const [locked, setLocked] = useState(true); const [openId, setOpen] = useState<ID | null>(null)
  return <Section title="Incoming webhooks" about="A web address that other systems post to. Messages appear in this channel. Anyone who has the address can post, so treat it as a secret."
    add={(close) => <MiniForm label="Create webhook" close={close} ready={!!name.trim()} submit={async () => { const h = await api.post<IncomingWebhook>(`/teams/${teamId}/webhooks/incoming`, { name: name.trim(), channelId, lockedChannel: locked }); setName(''); setOpen(h.id); await q.reload() }}>{(e) => <>
      <Field label="Name" error={e.name}>{(a) => <Input {...a} autoFocus placeholder="Alertmanager" value={name} onChange={(x) => setName(x.target.value)} />}</Field>
      <label className="wk-check"><input type="checkbox" checked={locked} onChange={(x) => setLocked(x.target.checked)} />Only post to this channel</label>
    </>}</MiniForm>}>
    <Loading q={q} lines={2}>{(all) => { const list = all.filter((h) => h.channelId === channelId); return !list.length ? <p className="muted small">None yet.</p> : <ul className="wk-plainlist">{list.map((h) => <li key={h.id}>
      <div className="row"><span className="grow truncate"><strong>{h.name}</strong> <span className="muted small">{h.lastUsedAt ? 'used ' + ago(h.lastUsedAt) : 'never used'}</span></span>
        <Button small aria-expanded={openId === h.id} onClick={() => setOpen(openId === h.id ? null : h.id)}>{openId === h.id ? 'Hide' : 'Set up'}</Button>
        <IconButton small label={'Delete ' + h.name} onClick={() => void remove('webhook', h.name, '/webhooks/incoming/' + h.id, q.reload)}><Trash2 size={14} /></IconButton></div>
      {openId === h.id && <Setup url={h.url} channelId={channelId} />}
    </li>)}</ul> }}</Loading>
  </Section>
}

type Tool = 'curl' | 'alertmanager' | 'gitlab' | 'grafana' | 'flux' | 'gatus'
function Setup({ url, channelId }: { url: string; channelId: ID }) {
  const [tool, setTool] = useState<Tool>('alertmanager')
  const slug = useStore((s) => s.channels[channelId]?.slug ?? 'channel')
  return <div className="wk-setup">
    <Code text={url} label="webhook address" />
    <Tabs label="Snippet for" value={tool} onChange={setTool} items={[{ id: 'alertmanager', label: 'Alertmanager' }, { id: 'gitlab', label: 'GitLab' }, { id: 'grafana', label: 'Grafana' }, { id: 'flux', label: 'Flux' }, { id: 'gatus', label: 'Gatus' }, { id: 'curl', label: 'curl' }]} />
    {tool === 'curl' && <Code label="curl command" text={`curl -sS -H 'Content-Type: application/json' \\\n  -d '{"text":"Test from the command line"}' \\\n  '${url}'`} />}
    {tool === 'alertmanager' && <Code label="Alertmanager receiver" text={`receivers:
  - name: idaten
    webhook_configs:
      - url: '${url}'
        send_resolved: true
route:
  receiver: idaten`} />}
    {tool === 'gitlab' && <><ol className="wk-steps"><li>In the project or group, open Settings, then Integrations.</li><li>Choose Mattermost notifications and turn it on.</li><li>Pick the events, paste the address below as the webhook, and save. Use Test settings to check it.</li></ol><Code label="GitLab webhook address" text={url} /></>}
    {tool === 'grafana' && <><ol className="wk-steps"><li>Open Alerting, then Contact points, then Add contact point.</li><li>Choose the Webhook integration.</li><li>Paste the address below as URL, press Test, and save.</li></ol><Code label="Grafana webhook URL" text={url} /></>}
    {tool === 'flux' && <Code label="Flux notification manifests" text={`apiVersion: v1
kind: Secret
metadata:
  name: idaten-webhook
  namespace: flux-system
stringData:
  address: ${url}
---
apiVersion: notification.toolkit.fluxcd.io/v1beta3
kind: Provider
metadata:
  name: idaten
  namespace: flux-system
spec:
  type: generic
  secretRef:
    name: idaten-webhook
  # With a private CA, add certSecretRef pointing at a Secret that holds ca.crt.
---
apiVersion: notification.toolkit.fluxcd.io/v1beta3
kind: Alert
metadata:
  name: idaten
  namespace: flux-system
spec:
  providerRef:
    name: idaten
  eventSeverity: info # recoveries are info events; errors alone would leave alerts firing
  eventSources:
    - kind: Kustomization
      name: '*'
    - kind: HelmRelease
      name: '*'`} />}
    {tool === 'gatus' && <Code label="Gatus configuration" text={`alerting:
  mattermost:
    webhook-url: "${url}"
    default-alert:
      failure-threshold: 3
      success-threshold: 2
      send-on-resolved: true

endpoints:
  - name: kube-apiserver
    url: "https://kube.example.internal:6443/readyz"
    conditions:
      - "[STATUS] == 200"
    alerts:
      - type: mattermost`} />}
  </div>
}

function Secret({ name, secret, done }: { name: string; secret: string; done: () => void }) {
  return <div className="wk-note"><p>Signing secret for {name}. It is shown only now; copy it into the receiving system.</p><Code text={secret} label="signing secret" /><Button small onClick={done}>I have copied it</Button></div>
}

function Outgoing({ channelId, teamId }: { channelId: ID; teamId: ID }) {
  const q = useLoad('out' + teamId, async () => (await api.get<List<OutgoingWebhook>>(`/teams/${teamId}/webhooks/outgoing`)).items)
  const [name, setName] = useState(''); const [words, setWords] = useState(''); const [url, setUrl] = useState(''); const [secret, setSecret] = useState<{ name: string; secret: string }>()
  const test = async (h: OutgoingWebhook) => {
    try { const r = await api.post<{ status?: number; error?: string; lastStatus?: number; lastError?: string } | undefined>(`/webhooks/outgoing/${h.id}/test`); const err = r?.error || r?.lastError; const code = r?.status ?? r?.lastStatus
      if (err) toast(`${h.name}: ${err}`, { error: true }); else toast(`${h.name} answered${code ? ' ' + code : ''}`); await q.reload() } catch (e) { failed(e) }
  }
  return <Section title="Outgoing webhooks" about="Idaten calls your address when a message in this channel starts with a trigger word."
    add={(close) => <MiniForm label="Create outgoing webhook" close={close} ready={!!name.trim() && !!url.trim()} submit={async () => { const h = await api.post<OutgoingWebhook>(`/teams/${teamId}/webhooks/outgoing`, { name: name.trim(), channelId, triggerWords: words.split(/[,\s]+/).filter(Boolean), url: url.trim(), enabled: true }); if (h.secret) setSecret({ name: h.name, secret: h.secret }); setName(''); setWords(''); setUrl(''); await q.reload() }}>{(e) => <>
      <Field label="Name" error={e.name}>{(a) => <Input {...a} autoFocus value={name} onChange={(x) => setName(x.target.value)} />}</Field>
      <Field label="Trigger words" error={e.triggerWords} hint="Separate with spaces. Leave empty to send every message.">{(a) => <Input {...a} value={words} onChange={(x) => setWords(x.target.value)} />}</Field>
      <Field label="Address to call" error={e.url}>{(a) => <Input {...a} type="url" placeholder="https://" value={url} onChange={(x) => setUrl(x.target.value)} />}</Field>
    </>}</MiniForm>}>
    {secret && <Secret {...secret} done={() => setSecret(undefined)} />}
    <Loading q={q} lines={2}>{(all) => { const list = all.filter((h) => h.channelId === channelId || !h.channelId); return !list.length ? <p className="muted small">None yet.</p> : <ul className="wk-plainlist">{list.map((h) => <li key={h.id}>
      <div className="row"><strong className="grow truncate">{h.name}</strong>
        <Switch label={'Turn ' + h.name + ' on'} checked={h.enabled} onChange={(enabled) => void api.patch('/webhooks/outgoing/' + h.id, { enabled }).then(q.reload, failed)} />
        <Button small onClick={() => void test(h)}>Test</Button>
        <IconButton small label={'Delete ' + h.name} onClick={() => void remove('webhook', h.name, '/webhooks/outgoing/' + h.id, q.reload)}><Trash2 size={14} /></IconButton></div>
      <div className="muted small wk-break">{h.triggerWords.length ? 'On ' + h.triggerWords.join(', ') : 'On every message'} to {h.url}</div>
      {h.lastError && <div className="wk-bad small">Last attempt failed: {h.lastError}</div>}
    </li>)}</ul> }}</Loading>
  </Section>
}

function Commands({ teamId }: { teamId: ID }) {
  const q = useLoad('cmd' + teamId, async () => (await api.get<List<SlashCommand>>(`/teams/${teamId}/commands`)).items)
  const [trigger, setTrigger] = useState(''); const [url, setUrl] = useState(''); const [description, setDescription] = useState(''); const [hint, setHint] = useState(''); const [secret, setSecret] = useState<{ name: string; secret: string }>()
  return <Section title="Slash commands" about="Typing /name in any channel of this team calls your address and shows the answer."
    add={(close) => <MiniForm label="Create command" close={close} ready={!!trigger.trim() && !!url.trim()} submit={async () => { const c = await api.post<SlashCommand>(`/teams/${teamId}/commands`, { trigger: trigger.trim().replace(/^\//, ''), url: url.trim(), description, hint }); if (c.secret) setSecret({ name: '/' + c.trigger, secret: c.secret }); setTrigger(''); setUrl(''); setDescription(''); setHint(''); await q.reload() }}>{(e) => <>
      <Field label="Command" error={e.trigger}>{(a) => <Input {...a} autoFocus className="mono" placeholder="deploy" value={trigger} onChange={(x) => setTrigger(x.target.value)} />}</Field>
      <Field label="Address to call" error={e.url}>{(a) => <Input {...a} type="url" placeholder="https://" value={url} onChange={(x) => setUrl(x.target.value)} />}</Field>
      <Field label="Description">{(a) => <Input {...a} value={description} onChange={(x) => setDescription(x.target.value)} />}</Field>
      <Field label="Argument hint (optional)">{(a) => <Input {...a} placeholder="[environment]" value={hint} onChange={(x) => setHint(x.target.value)} />}</Field>
    </>}</MiniForm>}>
    {secret && <Secret {...secret} done={() => setSecret(undefined)} />}
    <Loading q={q} lines={2}>{(all) => { const list = all.filter((c) => c.id); const built = all.filter((c) => !c.id); return <>
      {!list.length ? <p className="muted small">No custom commands yet.</p> : <ul className="wk-plainlist">{list.map((c) => <li key={c.id}>
        <div className="row"><code className="grow truncate">/{c.trigger} {c.hint}</code><IconButton small label={'Delete /' + c.trigger} onClick={() => void remove('command', '/' + c.trigger, '/commands/' + c.id, q.reload)}><Trash2 size={14} /></IconButton></div>
        <div className="muted small wk-break">{c.description} {c.url}</div></li>)}</ul>}
      {built.length > 0 && <details className="small"><summary>Built-in commands</summary><ul className="wk-plainlist">{built.map((c) => <li key={c.trigger}><code>/{c.trigger} {c.hint}</code> <span className="muted">{c.description}</span></li>)}</ul></details>}
    </> }}</Loading>
  </Section>
}
