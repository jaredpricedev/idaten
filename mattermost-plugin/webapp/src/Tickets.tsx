// Jira tickets, read and changed with each person's own token.
import React, { useState } from 'react'
import { api, changes, go, openTicket, useDebounced, useDraft, useLoad, type ApiError, type Nav } from './api'
import { Button, ErrorText, Ext, Field, Loaded, Plain, useAction } from './ui'
import { findKey, when } from './words'

interface Me { jiraUrl: string; cloud: boolean; configured: boolean; linked: boolean; name: string }
interface Issue {
  key: string; url: string; summary: string; description: string; status: string; category: string; type: string; priority: string; assignee: string; assigneeId: string; reporter: string; labels: string[]; dueDate: string
  comments: { id: string; author: string; body: string; at: string }[]; moreBefore: number; transitions: { id: string; name: string; to: string; category: string; fields: boolean }[]
}
const MARK: Record<string, string> = { done: '✓', in_progress: '◐', todo: '○' }
const Status = ({ i }: { i: Issue }) => <span className="upg-status"><span aria-hidden>{MARK[i.category] ?? '○'}</span> {i.status}</span>

export function Tickets({ nav }: { nav: Nav }) {
  const q = useLoad('me', () => api<Me>('/me'), (c) => !c.teamId)
  const a = useAction()
  const back = nav.back ? () => go({ back: undefined, ...nav.back }) : () => go({ ticket: '' })
  return <>
    {nav.ticket && <div><Button kind="quiet" onClick={back}>{nav.back?.tab === 'upgrades' ? 'Back to upgrades' : 'Back to tickets'}</Button></div>}
    <Loaded q={q}>{(me) => {
      if (!me.configured) return <p className="upg-muted">Jira is not set up. A system admin adds its address and generates the encryption key in the plugin’s settings.</p>
      const relink = () => <Link me={me} done={async () => { await q.reload(); changes.emit({}) }} /> // what failed on the old token loads again
      if (!me.linked) return relink()
      return <>
        {nav.ticket ? <One key={nav.ticket} issueKey={nav.ticket} relink={relink()} /> : <List relink={relink()} />}
        {!nav.ticket && <div className="upg-row"><span className="upg-muted">Linked to Jira as {me.name}</span><Button kind="link" busy={a.busy} onClick={() => void a.run(async () => { await api('/me/jira', 'DELETE'); await q.reload() })}>Unlink</Button></div>}
        <ErrorText error={a.error} />
      </>
    }}</Loaded>
  </>
}

function Link({ me, done }: { me: Me; done: () => unknown }) {
  const [token, setToken] = useState(''); const a = useAction()
  return <form className="upg-col" onSubmit={(e) => { e.preventDefault(); void a.run(async () => { await api('/me/jira', 'PUT', { token: token.trim() }); setToken(''); await done() }) }}>
    <h2>Link your Jira account</h2>
    <p className="upg-muted">{me.cloud ? 'Create an API token in your Atlassian account, then write your email, a colon and the token: email:api-token.' : 'In Jira, open your profile, then Personal Access Tokens, and create a token.'} It is stored encrypted and used only to act as you. <Ext href={me.jiraUrl}>Open Jira</Ext></p>
    <Field label={me.cloud ? 'Email and API token' : 'Personal access token'} error={a.error?.fields.token}><input type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} /></Field>
    {!a.error?.fields.token && <ErrorText error={a.error} />}
    <div><Button type="submit" kind="primary" busy={a.busy} disabled={!token.trim()}>Link account</Button></div>
  </form>
}

const expired = (e?: ApiError) => e?.code === 'jira_not_linked'

function List({ relink }: { relink: React.ReactNode }) {
  const [text, setText] = useDraft('ticket-search', ''); const [query, setQuery] = useDraft('ticket-query', '')
  const q = useLoad(query, async () => (await api<{ items: Issue[] }>(`/tickets${query ? '?q=' + encodeURIComponent(query) : ''}`)).items)
  const search = () => {
    const t = text.trim()
    const key = /^[a-z]\w*-\d+$/i.test(t) ? findKey(t.toUpperCase()) : t.includes('/browse/') ? findKey(t) : ''
    if (key) openTicket(key)
    else setQuery(t)
  }
  return <>
    <form className="upg-row" role="search" onSubmit={(e) => { e.preventDefault(); search() }}><input type="search" aria-label="Search tickets" placeholder="Words, or a key such as OPS-120" value={text} onChange={(e) => { setText(e.target.value); if (!e.target.value) setQuery('') }} /><Button type="submit">Search</Button></form>
    <h2>{query ? `Found for “${query}”` : 'My open tickets'}</h2>
    {expired(q.error) && relink}
    <Loaded q={q}>{(items) => <>
      {!items.length && <p className="upg-muted">{query ? 'No tickets match.' : 'No open tickets are assigned to you.'}</p>}
      <ul className="upg-list">{items.map((i) => <li key={i.key}><Button kind="link" onClick={() => openTicket(i.key)}>{i.key} {i.summary}</Button><p className="upg-muted"><Status i={i} />, {i.assignee || 'unassigned'}</p></li>)}</ul>
    </>}</Loaded>
  </>
}

function One({ issueKey, relink }: { issueKey: string; relink: React.ReactNode }) {
  const path = '/tickets/' + encodeURIComponent(issueKey)
  const q = useLoad(issueKey, () => api<Issue>(path))
  const a = useAction()
  const change = (body: object) => a.run(async () => { const i = await api<Issue>(path, 'PATCH', body); q.set(() => i) })
  const [move, setMove] = useState(''); const [comment, setComment, clearComment] = useDraft('comment:' + issueKey, '')
  const send = async () => { if (comment.trim() && !a.busy && await change({ comment })) clearComment() }
  return <>
    {(expired(q.error) || expired(a.error)) && relink}
    <Loaded q={q}>{(i) => { const t = i.transitions.find((x) => x.id === move); return <div className="upg-col">
      <div><h2>{i.key} {i.summary}</h2><p className="upg-muted">{[i.type, i.priority && `${i.priority} priority`, i.dueDate && `due ${i.dueDate}`].filter(Boolean).join(', ')}</p></div>
      <p><Ext href={i.url}>Open in Jira</Ext></p>
      <Field label="Status"><select value={move} onChange={(e) => setMove(e.target.value)}><option value="">{i.status}</option>{i.transitions.map((x) => <option key={x.id} value={x.id}>{x.name === x.to ? x.name : `${x.name}, to ${x.to}`}{x.fields ? ' (in Jira)' : ''}</option>)}</select></Field>
      {t && (t.fields ? <p>Jira asks for more on this step. Do it in Jira. <Ext href={i.url}>Open {i.key}</Ext></p>
        : <div className="upg-row"><Button kind="primary" busy={a.busy} onClick={async () => { if (await change({ transition: t.id })) setMove('') }}>Change status</Button><Button kind="quiet" onClick={() => setMove('')}>Cancel</Button></div>)}
      <Assignee issue={i} busy={a.busy} assign={(assignee) => change({ assignee })} />
      <p className="upg-muted">Reported by {i.reporter || 'unknown'}{i.labels.length > 0 && `. Labels: ${i.labels.join(', ')}`}</p>
      <ErrorText error={a.error} />
      <h3>Comments</h3>
      {i.moreBefore > 0 && <p className="upg-muted">{i.moreBefore} older comments are only in Jira.</p>}
      {!i.comments.length && <p className="upg-muted">No comments yet.</p>}
      <ol className="upg-list">{i.comments.map((c) => <li key={c.id}><p><strong>{c.author}</strong> <time className="upg-muted" dateTime={c.at}>{when(c.at)}</time></p><Plain text={c.body} /></li>)}</ol>
      <form className="upg-col" onSubmit={(e) => { e.preventDefault(); void send() }}>
        <textarea aria-label="Comment" placeholder="Add a comment" rows={3} value={comment} onChange={(e) => setComment(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void send() } }} />
        <div className="upg-row"><Button type="submit" busy={a.busy} disabled={!comment.trim()}>Comment</Button><span className="upg-muted">or Ctrl+Enter</span></div>
      </form>
      <h3>Description</h3>
      {i.description ? <Plain text={i.description} /> : <p className="upg-muted">No description.</p>}
    </div> }}</Loaded>
  </>
}

function Assignee({ issue, busy, assign }: { issue: Issue; busy: boolean; assign: (id: string) => Promise<boolean> }) {
  const [text, setText] = useState(''); const term = useDebounced(text.trim())
  const found = useLoad(term, async () => (term ? (await api<{ items: { id: string; name: string }[] }>(`/tickets/${issue.key}/people?q=${encodeURIComponent(term)}`)).items : []), () => false)
  const pick = async (id: string) => { if (await assign(id)) setText('') }
  return <div className="upg-col">
    <p>Assigned to <strong>{issue.assignee || 'nobody'}</strong></p>
    <div className="upg-row"><input type="search" aria-label="Assign to somebody" placeholder="Assign to somebody" value={text} onChange={(e) => setText(e.target.value)} /><Button busy={busy} onClick={() => void pick('me')}>Assign to me</Button>{issue.assigneeId && <Button kind="quiet" busy={busy} onClick={() => void pick('')}>Unassign</Button>}</div>
    <ErrorText error={found.error} />
    {term && found.data && <ul className="upg-options">{found.data.map((u) => <li key={u.id}><button type="button" disabled={busy} onClick={() => void pick(u.id)}>{u.name}</button></li>)}{!found.data.length && <li className="upg-muted">Nobody by that name can take this ticket.</li>}</ul>}
  </div>
}
