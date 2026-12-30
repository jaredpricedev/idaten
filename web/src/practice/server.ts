// The other side of the practice space: a small team that is made up, kept in memory and gone after a reload. It answers
// the calls the interface makes in the shapes of api/types.ts, and says what changed through the same events as the
// real server. What it does not know it refuses in words, so nothing looks as if it had worked.
import { Failure } from '@/api/client'
import type { AlertState, Board, Card, Channel, FileInfo, ID, JiraIssue, JiraIssueDetail, Me, Message, MessagePage, MyChannel, Page, Playbook, PublicSettings, Run, RunDetail, RunningVersion, Scheduled, SidebarSection, Team, ThreadSummary, Upgrade, UpgradeEvent, UpgradeStep, User } from '@/api/types'
import { emit } from '@/state/socket'
import type { Shift } from '@/work/shift'
import { practiceShift } from './shift'
import { CHANNELS, KEY, PEOPLE, SAID, TEAM, WORK, id } from './ids'

type Query = Record<string, unknown>
const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR
const iso = (t: number) => new Date(t).toISOString()
export interface Options { me: Partial<Me> & Pick<Me, 'displayName' | 'username'>; settings: PublicSettings | null; live: boolean /* says what changed, and people answer */ }
export function create({ me: who, settings, live }: Options) {
  const t0 = Date.now(); let last = 2000
  const fresh = () => id(++last)
  const person = (i: ID, username: string, displayName: string, title: string, p: Partial<User> = {}): User => ({ id: i, username, displayName, title, email: `${username}@example.com`, kind: 'person', isGuest: false, roles: [], avatarFileId: null, presence: 'online', statusEmoji: '', statusText: '', statusUntil: null, timezone: who.timezone || 'UTC', deactivatedAt: null, ...p })
  const me: Me = { ...person(who.id ?? id(10), who.username, who.displayName, who.title ?? ''), permissions: [], prefs: { ...who.prefs, lastTeamId: TEAM, setupTeam: null, catchUpSeen: true, timezoneChosen: true, quietHours: undefined, sound: false }, termsRequired: null, authSource: 'local', jiraLinked: true }
  const A = PEOPLE.maya, B = PEOPLE.theo, C = PEOPLE.ines, D = PEOPLE.kofi, ME = me.id
  const users: Record<ID, User> = Object.fromEntries([me, person(A, 'maya', 'Maya Lindholm', 'Platform engineer'), person(B, 'theo', 'Theo Marsh', 'Site reliability engineer'), person(C, 'ines', 'Ines Duarte', 'Change lead', { presence: 'away' }), person(D, 'kofi', 'Kofi Mensah', 'Software engineer'), person(PEOPLE.alerts, 'alertmanager', 'Alertmanager', '', { kind: 'bot' })].map((u) => [u.id, u]))
  const team: Team = { id: TEAM, slug: 'practice', name: 'Practice team', description: 'Made up, to try things in.', open: true, role: 'member', memberCount: 5, retentionDays: null, archivedAt: null }
  const pub: PublicSettings = { siteName: 'Idaten', banner: { enabled: false, text: '', tone: 'info', dismissible: true }, classification: { enabled: false, system: '', markings: [] }, linkPreviews: false, pushPublicKey: '', maxUploadBytes: 1e8, editWindowSeconds: -1, allowBurnOnRead: true, allowReceipts: true, teamCreation: 'admins', oidc: { enabled: false, name: '', autoRedirect: false }, localLogin: true, version: '', ...settings, callsEnabled: false, aiEnabled: false, jiraEnabled: true }

  // ── what is said
  const messages: Message[] = []; let seq = 100
  const chans: Record<ID, MyChannel> = {}, bookmarks: Record<ID, unknown[]> = {}
  const channel = (i: ID, slug: string, header: string, p: Partial<MyChannel> = {}) => { chans[i] = { id: i, teamId: TEAM, kind: 'public', slug, name: slug, purpose: header, header, posting: 'everyone', classification: '', accessPolicy: null, retentionDays: null, creatorId: C, archivedAt: null, createdAt: iso(t0 - 200 * DAY), lastSeq: 0, lastMessageAt: null, sharedTeamIds: [], receiptsSince: null, role: 'member', lastReadSeq: 0, unread: 0, mentionCount: 0, notify: 'default', muted: false, hidden: false, canPost: true, canManage: true, memberIds: [], liveCallId: null, edited: 0, ...p } }
  channel(CHANNELS.general, 'general', 'News for everyone'); channel(CHANNELS.help, 'platform-help', 'Questions about the clusters', { receiptsSince: 0 }); channel(CHANNELS.upgrades, 'upgrades', 'What goes where, and when'); channel(CHANNELS.incidents, 'incidents', 'One thread for each incident', { receiptsSince: 0 })
  channel(CHANNELS.alerts, 'alerts', 'From Alertmanager'); channel(CHANNELS.network, 'network', 'Firewalls, DNS and VPN'); channel(CHANNELS.random, 'random', 'Everything else'); channel(CHANNELS.theo, '', '', { teamId: null, kind: 'dm', name: '', memberIds: [ME, B] })
  const say = (at: number, i: ID, ch: ID, user: ID, body: string, p: Partial<Message> = {}): Message => {
    const m: Message = { id: i, seq: ++seq, channelId: ch, userId: user, rootId: null, kind: 'user', body, props: {}, priority: '', ackRequested: false, persistent: false, burnSeconds: null, burned: false, expiresAt: null, clientId: null, pinnedAt: null, replyCount: 0, lastReplyAt: null, repliers: [], editedAt: null, deletedAt: null, createdAt: iso(at), files: [], reactions: [], acks: [], saved: false, ...p }
    messages.push(m); const root = m.rootId && find(m.rootId); if (root) { root.replyCount++; root.lastReplyAt = m.createdAt; if (!root.repliers.includes(user)) root.repliers.push(user) }
    const c = chans[ch]; c.lastSeq = seq; c.lastMessageAt = m.createdAt; return m
  }
  const find = (i: ID | null | undefined) => messages.find((m) => m.id === i)
  const file = (name: string, mime: string, size: number): FileInfo => ({ id: fresh(), name, mime, size, width: null, height: null, hasThumb: false })
  const alert = (at: number, p: Partial<AlertState> = {}): AlertState => ({ state: 'firing', owner: null, takenAt: null, firstTakenAt: null, firedAt: iso(at), resolvedAt: null, ...p })
  const fromAlerts = (title: string, text: string, color: string, a: AlertState): Partial<Message> => ({ kind: 'bot', props: { attachments: [{ title, text, color, fields: [{ title: 'Cluster', value: 'test', short: true }, { title: 'Severity', value: 'warning', short: true }] }], alert: a } })

  say(t0 - 2 * DAY - 5 * HOUR, fresh(), CHANNELS.general, C, 'Welcome. This is where news for the whole team goes.')
  say(t0 - 2 * DAY, fresh(), CHANNELS.random, D, 'The coffee machine on the second floor works again.', { reactions: [{ emoji: 'tada', userIds: [A, B] }] })
  say(t0 - 27 * HOUR, fresh(), CHANNELS.network, B, 'The firewall change for the lab network is done.')
  const early = t0 - 26 * HOUR
  const disk = say(early, fresh(), CHANNELS.alerts, PEOPLE.alerts, '', fromAlerts('NodeDiskFilling', 'worker-3 has 8% of its disk left.', '#8f5200', alert(early, { state: 'resolved', owner: B, takenAt: iso(early + 12 * MIN), firstTakenAt: iso(early + 4 * MIN), resolvedAt: iso(early + 38 * MIN) })))
  const owners: Shift['changes'] = [
    { messageId: disk.id, at: iso(early + 12 * MIN), actorId: A, action: 'handed', userId: B },
    { messageId: disk.id, at: iso(early + 4 * MIN), actorId: A, action: 'took', userId: A },
  ]
  say(early + 17 * MIN, fresh(), CHANNELS.alerts, B, 'Drain worker-3 before expanding the disk.', { props: { mark: { kind: 'decision', by: B, at: iso(early + 18 * MIN) } } })
  say(t0 - 25 * HOUR, SAID.stay, CHANNELS.upgrades, C, 'We stay on Kubernetes 1.34 in prod until the new Cilium is out of beta. 1.35 goes to dev only.')
  say(t0 - 24 * HOUR, SAID.downtime, CHANNELS.upgrades, ME, 'Does the 18.4.3 stop need downtime?')
  say(t0 - 5 * HOUR, fresh(), CHANNELS.help, A, 'Backups of the test cluster finished at 03:12, all of them.', { files: [file('restore-report.pdf', 'application/pdf', 184_320)] })
  say(t0 - 4 * HOUR, SAID.runners, CHANNELS.help, D, 'Which node pool do the GitLab runners use on test?')
  say(t0 - 3.8 * HOUR, id(1003), CHANNELS.help, C, 'The old one, I think.', { rootId: SAID.runners })
  say(t0 - 3.5 * HOUR, SAID.answer, CHANNELS.help, A, '`runners-b`, since Monday. The old pool goes away on Friday.', { rootId: SAID.runners })
  say(t0 - 3 * HOUR, SAID.plan, CHANNELS.incidents, A, '@channel The ingress controller image has a serious flaw. Please confirm that you have read the plan in this thread before you restart anything.', { priority: 'urgent', ackRequested: true, acks: [{ userId: B, at: iso(t0 - 2.9 * HOUR) }] })
  say(t0 - 2.9 * HOUR, fresh(), CHANNELS.incidents, A, 'The plan: patch dev first, wait an hour, then test. Prod goes last, with Ines watching.', { rootId: SAID.plan, props: { mark: { kind: 'decision', by: A, at: iso(t0 - 2.8 * HOUR) } } })
  say(t0 - 2.5 * HOUR, SAID.vpn, CHANNELS.help, D, 'The VPN drops every time I join from the lab network. Is that known?')
  say(t0 - 2 * HOUR, SAID.cert, CHANNELS.help, A, 'The registry certificate on dev runs out in two weeks. Somebody should renew it before then.')
  say(t0 - 100 * MIN, fresh(), CHANNELS.upgrades, C, 'About five minutes, while the database is migrated.', { rootId: SAID.downtime })
  say(t0 - 80 * MIN, SAID.dev, CHANNELS.upgrades, C, `@${me.username} dev is yours today. The playbook is ready when you are.`)
  say(t0 - 30 * MIN, SAID.alert, CHANNELS.alerts, PEOPLE.alerts, '', fromAlerts('KubePodCrashLooping', 'registry-cache in namespace harbor has restarted 6 times in 15 minutes.', '#b3261e', alert(t0 - 30 * MIN)))
  say(t0 - 20 * MIN, fresh(), CHANNELS.random, A, 'Lunch at noon?')
  say(t0 - 12 * MIN, SAID.dm, CHANNELS.theo, B, 'Can I restart the test runners now, or are you still using them?')
  find(SAID.stay)!.reactions = [{ emoji: 'thumbsup', userIds: [A, B] }]

  // ── where I am in it
  const followUps = new Set<ID>(), handled = new Set<ID>()
  const reads: Record<ID, number> = {}, follows: Record<ID, boolean> = { [SAID.downtime]: true }, threadReads: Record<ID, number> = { [SAID.downtime]: find(SAID.downtime)!.seq }, owed = new Set<ID>([SAID.plan, SAID.dm, SAID.dev]), cleared = new Set<ID>(), saved = new Map<ID, string | null>([[SAID.stay, null]])
  for (const c of Object.values(chans)) reads[c.id] = c.lastSeq
  for (const [ch, i] of [[CHANNELS.incidents, SAID.plan], [CHANNELS.upgrades, SAID.dev], [CHANNELS.theo, SAID.dm]] as const) reads[ch] = find(i)!.seq - 1
  for (const ch of [CHANNELS.random, CHANNELS.alerts]) reads[ch] = chans[ch].lastSeq - 1
  const top = (ch: ID) => messages.filter((m) => m.channelId === ch && (!m.rootId || m.props.broadcast) && !m.deletedAt)
  const thread = (root: ID) => messages.filter((m) => m.rootId === root && !m.deletedAt)
  const mine = (ch: ID) => [...owed].map(find).filter((m) => m?.channelId === ch && !m.rootId && m.seq > reads[ch]).length
  const view = (i: ID): MyChannel => { const c = chans[i] ?? no(); return { ...c, lastReadSeq: reads[i], unread: top(i).filter((m) => m.seq > reads[i] && m.userId !== ME).length, mentionCount: mine(i) } }
  const place = (ch: ID) => ({ id: ch, name: chans[ch].kind === 'dm' ? users[chans[ch].memberIds.find((x) => x !== ME)!].displayName : chans[ch].name, kind: chans[ch].kind })
  const seen = (m: Message): Message => ({ ...m, saved: saved.has(m.id) })
  const everyone = () => Object.values(users)
  const page = (l: Message[]): MessagePage => {
    const newReplies: NonNullable<MessagePage['newReplies']> = {}, answers: NonNullable<MessagePage['answers']> = {}
    for (const m of l) { const n = thread(m.id).filter((r) => r.userId !== ME && r.seq > (threadReads[m.id] ?? reads[m.channelId])); if (n.length) newReplies[m.id] = { count: n.length, first: n[0].id }; const a = find(m.props.answered); if (a) answers[m.id] = { id: a.id, userId: a.userId, text: a.body.split('\n')[0].replaceAll('`', '') } }
    return { messages: l.map(seen), users: everyone(), hasOlder: false, hasNewer: false, newReplies, answers }
  }
  const summary = (root: Message): ThreadSummary => { const l = thread(root.id), at = threadReads[root.id] ?? 0; return { root: seen(root), lastReply: l.at(-1) ? seen(l.at(-1)!) : null, unread: l.filter((m) => m.seq > at && m.userId !== ME).length, mentionCount: 0, following: !!follows[root.id], lastReadSeq: at, channel: place(root.channelId) } }
  const drafts = [{ channelId: CHANNELS.general, rootId: null, body: 'Maintenance on Friday evening: ', props: {}, updatedAt: iso(t0 - 3 * HOUR) }]
  const tomorrow = (h: number) => { const d = new Date(t0 + DAY); d.setHours(h, 0, 0, 0); return d.toISOString() }
  let scheduled: Scheduled[] = [{ id: id(51), channelId: CHANNELS.upgrades, rootId: null, body: 'Dev goes to GitLab 18.5.1 at 10:00. Expect it to be slow for a few minutes.', fileIds: [], priority: '', sendAt: tomorrow(9), error: '' }]
  const sections: SidebarSection[] = [{ id: id(52), name: 'Watch closely', position: 0, collapsed: false, sort: 'manual', channelIds: [CHANNELS.incidents, CHANNELS.alerts] }]

  // ── Jira
  const issue = (n: number, summary: string, status: string, assignee: string, p: Partial<JiraIssue> = {}): JiraIssue => ({ key: `${KEY}-${n}`, url: '', project: KEY, summary, description: '', status, statusCategory: status === 'Done' ? 'done' : status === 'To Do' ? 'todo' : 'in_progress', type: 'Task', typeIcon: '', priority: 'Medium', assignee, assigneeDisplay: everyone().find((u) => u.username === assignee)?.displayName ?? '', reporterDisplay: 'Ines Duarte', labels: [], epicKey: '', epicName: '', fixVersions: [], dueDate: null, updated: iso(t0 - 6 * HOUR), stale: false, ...p })
  const day = (n: number) => iso(t0 + n * DAY).slice(0, 10)
  const issues: JiraIssue[] = [issue(107, 'Serious flaw in the ingress controller image', 'In Progress', 'maya', { priority: 'Highest', type: 'Bug', labels: ['security'], description: 'Patch every cluster. Dev first, then test, then prod.' }), issue(101, 'Upgrade GitLab to 18.5.1', 'In Progress', me.username, { priority: 'High', description: 'By way of 18.4.3, which GitLab requires.' }), issue(104, 'Rotate the Vault root certificate before it runs out', 'To Do', me.username, { priority: 'High', dueDate: day(9) }), issue(109, 'Move the runner cache to object storage', 'To Do', 'theo'), issue(98, 'Write a restore test for etcd', 'Done', me.username, { reporterDisplay: me.displayName })]
  const comments: Record<string, JiraIssueDetail['comments']> = { [`${KEY}-101`]: [{ id: '1', author: 'Ines Duarte', body: 'Approved for dev and test.', created: iso(t0 - DAY) }] }
  const FLOW: [string, string, string][] = [['11', 'Start work', 'In Progress'], ['21', 'Ask for review', 'In Review'], ['31', 'Finish', 'Done'], ['41', 'Put back', 'To Do']]
  const theIssue = (k: string) => issues.find((i) => i.key === k) ?? no()
  const detail = (k: string): JiraIssueDetail => { const i = theIssue(k); return { ...i, comments: comments[k] ?? [], links: [], subtasks: [], transitions: FLOW.filter(([, , to]) => to !== i.status).map(([x, name, to]) => ({ id: x, name, to, toCategory: to === 'Done' ? 'done' : to === 'To Do' ? 'todo' : 'in_progress', requiredFields: [] })), messages: messages.filter((m) => !m.deletedAt && m.props.jiraKeys?.includes(k)).map((m) => ({ messageId: m.id, channelId: m.channelId, relation: 'mentioned' })) } }
  const search = (q: Query) => { const text = String(q.jql ?? q.q ?? ''), l = text.toLowerCase(); if (l.startsWith('reporter = currentuser')) return issues.filter((i) => i.reporterDisplay === me.displayName); const word = /["'~=]\s*"?([\w -]{3,})/.exec(q.q ? `="${text}` : text)?.[1]?.toLowerCase(); return issues.filter((i) => (!l.includes('currentuser()') || i.assignee === me.username) && (!/statuscategory != done/.test(l) || i.statusCategory !== 'done') && (l.includes('currentuser()') || !word || word === KEY.toLowerCase() || (i.key + ' ' + i.summary).toLowerCase().includes(word))) }

  // ── boards, playbooks and runs
  const board: Board = { id: WORK.board, teamId: TEAM, channelId: null, name: 'Platform', description: 'What we are on this week', kind: 'local', jql: '', columns: [{ id: 'next', name: 'Next' }, { id: 'doing', name: 'Doing', limit: 3 }, { id: 'blocked', name: 'Blocked' }, { id: 'done', name: 'Done', done: true }], archivedAt: null, openCount: 0, canEdit: true }
  const card = (columnId: string, title: string, assigneeId: ID | null, p: Partial<Card> = {}): Card => ({ id: fresh(), boardId: WORK.board, columnId, position: 0, title, body: '', assigneeId, dueOn: null, labels: [], jiraKey: null, jira: null, messageId: null, doneAt: columnId === 'done' ? iso(t0 - DAY) : null, version: 1, ...p })
  let cards: Card[] = [card('next', 'Write down how to add a node pool', ME, { dueOn: day(2), labels: ['docs'] }), card('next', 'Try the new storage class on dev', B), card('doing', 'Clean up unused images in the registry', A, { labels: ['registry'] }), card('blocked', 'Second network card for worker-3', D), card('done', 'Alert when a certificate has two weeks left', ME)]
  const boards = () => [{ ...board, openCount: cards.filter((c) => c.columnId !== 'done').length }]
  const definition = (lists: [string, string[]][]): Playbook['definition'] => ({ checklists: lists.map(([name, l]) => ({ name, tasks: l.map((title) => ({ title, assignee: 'owner' as const })) })), channel: { mode: 'existing', channelId: CHANNELS.upgrades, private: false, inviteUserIds: [], inviteGroupIds: [] }, severities: [], updateEveryMinutes: null, broadcastChannelIds: [], retrospectiveTemplate: '', createJira: null, triggerPhrases: [], welcome: '' })
  const book = (i: ID, name: string, description: string, lists: [string, string[]][]): Playbook => ({ id: i, teamId: TEAM, name, description, definition: definition(lists), canEdit: true, activeRuns: 0, updatedAt: iso(t0 - 9 * DAY) })
  const playbooks: Playbook[] = [book(WORK.playbook, 'GitLab upgrade', 'One environment at a time', [['Before', ['Read the release notes', 'Check that the last backup restores']], ['Upgrade', ['Set the new version and let Flux apply it', 'Sign in and clone one repository']]]), book(WORK.incident, 'Incident', 'From the first alert to the write-up', [['First', ['Say who leads', 'Open a bridge']], ['After', ['Write down what happened']]])]
  const runs: RunDetail[] = []
  const counts = (r: RunDetail): Run['taskCounts'] => ({ total: r.tasks.length, done: r.tasks.filter((x) => x.state === 'done' || x.state === 'skipped').length, overdue: r.tasks.filter((x) => x.state === 'open' && x.dueAt && +new Date(x.dueAt) < Date.now()).length })
  const start = (p: Playbook, name: string, ownerId: ID, at: number, i = fresh(), upgrade: RunDetail['upgrade'] = null, channelId: ID = CHANNELS.upgrades): RunDetail => {
    const r: RunDetail = { id: i, playbookId: p.id, teamId: TEAM, channelId, name, summary: '', ownerId, status: 'active', severity: '', severities: [], updateEveryMinutes: null, nextUpdateAt: null, retrospective: '', retrospectiveDoneAt: null, jiraKey: null, startedAt: iso(at), finishedAt: null, taskCounts: { total: 0, done: 0, overdue: 0 }, upgrade, timeline: [{ id: 1, kind: 'started', actorId: ownerId, messageId: null, text: '', at: iso(at) }], tasks: p.definition.checklists.flatMap((l) => l.tasks.map((x, n) => ({ id: fresh(), checklist: l.name, position: n, title: x.title, description: '', command: '', assigneeId: ownerId, dueAt: null, state: 'open' as const, changedBy: null, changedAt: null }))) }
    r.taskCounts = counts(r); runs.unshift(r); return r
  }
  const flaw = start(playbooks[1], 'Incident: ingress flaw', A, t0 - 3 * HOUR, WORK.run, null, CHANNELS.incidents); Object.assign(flaw.tasks[0], { state: 'done', changedBy: A, changedAt: iso(t0 - 2.9 * HOUR) }); flaw.tasks[2].assigneeId = ME; flaw.tasks[2].dueAt = iso(t0 + 3 * HOUR); flaw.taskCounts = counts(flaw)
  const theRun = (i: ID) => runs.find((r) => r.id === i) ?? no()
  const runView = (r: RunDetail): RunDetail => (r.upgrade && upgrade(), { ...r, taskCounts: counts(r), upgrade: r.upgrade && { ...r.upgrade, state: step(r.upgrade.stepId)?.state ?? '', offer: step(r.upgrade.stepId)?.offer === 'confirm' } })

  // ── one upgrade on its way
  const flow = { approvedStatuses: ['Approved', 'In Progress'], ticketRole: 'Platform engineer', approvedRole: 'Change lead', roles: [{ name: 'Platform engineer', userIds: [ME, A] }, { name: 'Change lead', userIds: [C] }], channelId: null, version: 1, stages: [['dev', ['dev1', 'dev2']], ['test', ['test1']], ['prod', ['prod1']]].map(([s, e]) => ({ id: s as string, name: s as string, environments: e as string[], pauseName: 'PAUSE', pauseRole: 'Change lead', upgradeRole: 'Platform engineer', signoffs: [], playbookId: WORK.playbook })) }
  const mark = (userId: ID, at: number, text = '') => ({ userId, at: iso(at), text, for: '', from: null, to: null })
  const st = (i: string, kind: UpgradeStep['kind'], label: string, stageId = '', version = '', role = 'Platform engineer'): UpgradeStep => ({ id: i, kind, label, role, stageId, version, state: 'later', mark: null, seen: null, liftedAt: null, differs: '', detail: '', playbook: null, run: null, offer: '' })
  const steps: UpgradeStep[] = [st('ticket', 'ticket', 'Ticket filed'), st('approved', 'approved', 'Approved', '', '', 'Change lead'), ...['dev', 'test', 'prod'].flatMap((s) => [...(s === 'prod' ? [st('pause:prod', 'pause', 'PAUSE on prod', 'prod', '', 'Change lead')] : []), ...['18.4.3', '18.5.1'].map((v) => st(`upgraded:${s}:${v}`, 'upgraded', `${s} on ${v}`, s, v))])]
  steps[0].mark = mark(ME, t0 - 3 * DAY); steps[1].mark = mark(C, t0 - 2 * DAY); steps[2].mark = mark(ME, t0 - 26 * HOUR)
  const events: UpgradeEvent[] = [{ id: 1, action: 'start', step: '', text: '', data: { versions: ['18.4.3', '18.5.1'], ticket: `${KEY}-101` }, userId: ME, at: iso(t0 - 3 * DAY) }, { id: 2, action: 'done', step: 'approved', text: '', data: {}, userId: C, at: iso(t0 - 2 * DAY) }, { id: 3, action: 'done', step: 'upgraded:dev:18.4.3', text: '', data: {}, userId: ME, at: iso(t0 - 26 * HOUR) }]
  const step = (i: string) => steps.find((s) => s.id === i)
  const up: Upgrade = { id: WORK.upgrade, teamId: TEAM, app: 'GitLab', fromVersion: '18.2.4', versions: ['18.4.3', '18.5.1'], ticket: { key: `${KEY}-101`, title: 'Upgrade GitLab to 18.5.1', status: 'In Progress', category: 'in_progress' }, stageTickets: {}, steps, currentId: '', blocked: null, liftable: [], since: iso(t0 - 26 * HOUR), startsAt: null, endsAt: null, ended: null, how: '', creatorId: ME, createdAt: iso(t0 - 3 * DAY), messageId: null, events }
  const upgrade = (): Upgrade => {
    const now = steps.findIndex((s) => !s.mark); up.currentId = steps[now]?.id ?? ''
    steps.forEach((s, n) => { s.state = s.mark ? 'done' : n === now ? (up.blocked ? 'blocked' : 'now') : 'later'
      const r = runs.find((x) => x.upgrade?.stepId === s.id); s.run = r ? { id: r.id, name: r.name, status: r.status, ownerId: r.ownerId, done: counts(r).done, total: counts(r).total, canOpen: true } : null
      s.playbook = s.kind === 'upgraded' ? { id: WORK.playbook, name: 'GitLab upgrade', removed: false, runName: `GitLab ${s.version} on ${s.stageId}` } : null; s.offer = s.kind !== 'upgraded' || n !== now || up.blocked || up.ended ? '' : !r ? 'start' : r.status === 'finished' ? 'confirm' : '' })
    up.liftable = steps.filter((s) => s.kind === 'pause' && s.mark && !s.liftedAt && step('upgraded:prod:18.5.1')?.mark).map((s) => s.id); return up
  }
  const pauses = [{ id: id(53), stageId: 'test', text: 'Load test by the data team', from: iso(t0 + 2 * DAY), to: iso(t0 + 3 * DAY), userId: B, upgradeId: null, liftedAt: null }]
  const sha = (c: string) => 'sha256:' + c.repeat(64).slice(0, 64)
  const runningNow = (environment: string, app: string, version: string, d: string, ownerId: ID | null, p: Partial<RunningVersion> = {}): RunningVersion => ({ environment, app, versions: [version], digests: [sha(d)], state: 'healthy', stateSince: iso(t0 - 30 * HOUR), healthySince: iso(t0 - 30 * HOUR), changedAt: iso(t0 - 30 * HOUR), ownerId, decisionId: null, reportedAt: iso(t0 - 4 * MIN), reporterId: PEOPLE.alerts, ...p })
  const running: RunningVersion[] = [...(['dev1', 'dev2'] as const).map((e) => runningNow(e, 'GitLab', '18.4.3', '4f1a', ME)), runningNow('test1', 'GitLab', '18.2.4', '9c3e', ME), runningNow('prod1', 'GitLab', '18.2.4', '9c3e', ME), ...['dev1', 'dev2', 'test1', 'prod1'].map((e) => runningNow(e, 'Harbor', '2.14.1', e === 'test1' ? '77b0' : 'a2d4', B, e === 'test1' ? { state: 'failing', healthySince: null, stateSince: iso(t0 - 30 * MIN) } : {})), ...['dev1', 'test1', 'prod1'].map((e) => runningNow(e, 'Vault', '1.21.0', 'e05d', A))]

  // ── pages
  const pages: Page[] = ([[WORK.page, 'How we upgrade GitLab', '🧭'], [id(49), 'Handing over on-call', '📟']] as const).map(([i, title, emoji], position) => ({ id: i, channelId: CHANNELS.help, parentId: null, title, emoji, creatorId: C, updatedBy: C, position, createdAt: iso(t0 - 20 * DAY), updatedAt: iso(t0 - 2 * DAY), canEdit: true }))
  const TEXT: Record<ID, string> = { [WORK.page]: '# How we upgrade GitLab\n\nOne environment at a time, and never on a Friday.\n\n## Before\n\n- [x] Read the release notes\n- [ ] Check that the last backup restores\n\n## Order\n\n1. dev\n2. test\n3. prod, after the pause begins\n' }

  // ── saying what changed
  const copy = <T,>(x: T): T => (x === undefined ? x : (JSON.parse(JSON.stringify(x)) as T))
  const tell = (type: string, d: unknown) => { if (live) { const c = copy(d); setTimeout(() => emit(type, c)) } }
  const later = (ms: number, f: () => void) => { if (live) setTimeout(f, ms) }
  const refresh = () => tell('catchup.changed', {})
  const changed = (m: Message) => { tell('message.updated', { message: seen(m) }); return seen(m) }
  function post(ch: ID, user: ID, body: string, p: Partial<Message> = {}): Message {
    const keys = [...body.matchAll(new RegExp(`\\b${KEY}-\\d+\\b`, 'g'))].map((x) => x[0]).filter((k) => issues.some((i) => i.key === k))
    const m = say(Date.now(), fresh(), ch, user, body, { ...p, props: { ...p.props, ...(keys.length ? { jiraKeys: keys } : {}) } })
    if (user === ME) { if (m.rootId) { threadReads[m.rootId] = m.seq; follows[m.rootId] = true } else reads[ch] = m.seq }
    if (user !== ME && (m.kind === 'user' || m.kind === 'bot')) {
      for (const id of followUps) {
        const old = find(id), date = saved.get(id)
        if (!old || old.channelId !== ch || !date || +new Date(date) <= Date.now()) continue
        if (m.rootId ? m.rootId === (old.rootId ?? id) : !old.rootId && chans[ch].kind === 'dm') {
          saved.set(id, null); followUps.delete(id)
          tell('saved.changed', { messageId: id, saved: true })
        }
      }
    }
    tell('message.new', { message: seen(m), mentions: [], user: users[user] }); const root = find(m.rootId); if (root) tell('thread.updated', { rootId: root.id, channelId: ch, replyCount: root.replyCount, lastReplyAt: root.lastReplyAt, repliers: root.repliers })
    return m
  }
  /** Somebody types for a moment and then answers. */
  const reply = (user: ID, ch: ID, body: string, after: number, p: Partial<Message> = {}) => { later(after, () => tell('typing', { channelId: ch, rootId: p.rootId ?? null, userId: user })); later(after + 1800, () => { post(ch, user, body, p) }) }
  const readTo = (ch: ID, to: number) => { reads[ch] = to; const v = view(ch); tell('channel.read', { channelId: ch, seq: to, unread: v.unread, mentionCount: v.mentionCount }) }
  const direct = (i: ID) => chans[find(i)!.channelId].kind === 'dm'
  const catchUp = () => {
    const items = [...owed].filter((i) => !cleared.has(i)).map((i) => find(i)!).filter((m) => m && !m.deletedAt).map((m) => m.ackRequested ? { type: 'ack', message: seen(m), channel: place(m.channelId), at: m.createdAt } : { type: 'mention', reason: direct(m.id) ? 'dm' : 'direct', count: 1, message: seen(m), root: null, channel: place(m.channelId), at: m.createdAt })
    for (const [id, at] of saved) {
      const m = find(id)
      if (m && !m.deletedAt && !handled.has(id) && at && +new Date(at) <= Date.now()) {
        items.push({ type: 'reminder', message: seen(m), channel: place(m.channelId), at } as never)
      }
    }
    const u = upgrade(), now = step(u.currentId); if (now && now.role === 'Platform engineer' && !u.blocked) items.push({ type: 'upgrade', upgradeId: u.id, teamId: TEAM, app: u.app, label: now.label, at: u.since, stepId: now.id, offer: now.offer || (now.run?.status === 'active' ? 'running' : ''), runId: now.run?.id ?? null, openTasks: 0 } as never)
    for (const r of runs) for (const x of r.tasks) if (r.status === 'active' && x.assigneeId === ME && x.state === 'open' && x.dueAt) items.push({ type: 'task', runId: r.id, runName: r.name, taskId: x.id, title: x.title, dueAt: x.dueAt, at: r.startedAt } as never)
    return { items, channels: Object.keys(chans).map(view).filter((c) => c.unread && !c.mentionCount && !c.muted).map((c) => ({ channelId: c.id, unread: c.unread, edited: 0, latest: top(c.id).at(-1) ?? null })), users: everyone() }
  }
  const find_ = (q: string) => { // a small part of the real search: words, and the filters the walkthrough uses
    const words = q.toLowerCase().split(/\s+/).filter(Boolean), ops = words.filter((w) => /^[a-z]+:/.test(w)).map((w) => w.split(':')), plain = words.filter((w) => !w.includes(':'))
    const hit = (m: Message) => ops.every(([o, v]) => !v || (o === 'from' ? users[m.userId].username.startsWith(v.replace('@', '')) : o === 'in' ? chans[m.channelId].slug === v : o === 'has' ? (v === 'file' ? m.files.length > 0 : v === 'pin' ? !!m.pinnedAt : v === 'reaction' ? m.reactions.length > 0 : /https?:/.test(m.body)) : o === 'is' ? (v === 'decision' ? m.props.mark?.kind === 'decision' : v === 'answer' ? m.props.mark?.kind === 'answer' : v === 'thread' ? !!m.rootId || m.replyCount > 0 : v === 'saved' ? saved.has(m.id) : m.seq > reads[m.channelId]) : true)) && plain.every((w) => m.body.toLowerCase().includes(w))
    const l = messages.filter((m) => !m.deletedAt && m.body && hit(m)).reverse(), esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]!)
    const snip = (s: string) => plain.reduce((x, w) => x.replace(new RegExp(`(${w.replace(/[^\p{L}\p{N}]/gu, '')})`, 'giu'), (y) => (w.replace(/[^\p{L}\p{N}]/gu, '') ? `<mark>${y}</mark>` : y)), esc(s))
    return { messages: l.map((m) => ({ message: seen(m), channel: place(m.channelId), snippet: snip(m.body) })), files: l.flatMap((m) => m.files.map((f) => ({ file: f, messageId: m.id, channelId: m.channelId, userId: m.userId, createdAt: m.createdAt }))), pages: ops.length ? [] : pages.filter((p) => plain.length && plain.every((w) => p.title.toLowerCase().includes(w))).map((p) => ({ id: p.id, channelId: p.channelId, title: p.title, snippet: '' })), users: everyone(), nextCursor: '', tookMs: 1 }
  }
  const audience = (i: ID) => { const c = chans[i] ?? no(), dm = c.kind === 'dm'; return { people: dm ? 2 : 5, members: dm ? 2 : 5, teams: dm ? [] : [{ id: TEAM, name: team.name, people: 5, home: true, open: true }], guests: [], guestCount: 0, users: [], auditors: false } }
  const list = <T,>(items: T[]) => ({ items, nextCursor: '' })
  const people = () => everyone().filter((u) => u.kind === 'person')

  // ── the calls
  type Handler = (p: string[], q: Query, b: any) => unknown
  const routes: [string, RegExp, Handler][] = []
  const on = (what: string, f: Handler) => { const [m, p] = what.split(' '); routes.push([m, new RegExp('^' + p.replace(/:\w+/g, '([^/]+)') + '$'), f]) }
  on('GET /public', () => pub); on('GET /bootstrap', () => ({ me, teams: [team], channels: Object.keys(chans).map(view), sections: { [TEAM]: sections }, users: everyone(), drafts, groups: [], emoji: [], eventId: 1, threadUnread: Object.keys(follows).filter((r) => follows[r] && summary(find(r)!).unread).length, catchUpCount: catchUp().items.length }))
  on('PATCH /me', (_, __, b) => { Object.assign(me, { ...b, prefs: { ...me.prefs, ...b.prefs } }); return me })
  on('PUT /me/status', (_, __, b) => { Object.assign(me, { presence: b.manualStatus || 'online', statusEmoji: b.emoji ?? me.statusEmoji, statusText: b.text ?? me.statusText }); tell('user.updated', { user: me }); return me })
  on('PUT /me/muted', (_, __, b) => { for (const i of b.channelIds) { chans[i].muted = b.muted; tell('membership.changed', { channelId: i, joined: true }) } return { changed: b.channelIds.length } })
  on('GET /me/sessions', () => list([{ id: id(54), userAgent: navigator.userAgent, ip: '192.0.2.10', createdAt: iso(t0 - DAY), lastSeenAt: iso(t0), current: true }])); on('GET /me/tokens', () => list([])); on('GET /notifications/log', () => list([]))
  on('GET /users', (_, q) => { const w = String(q.q ?? '').toLowerCase(); return list(people().filter((u) => !w || u.username.includes(w) || u.displayName.toLowerCase().includes(w))) })
  on('GET /users/by-ids', (_, q) => list(String(q.ids ?? '').split(',').map((i) => users[i]).filter(Boolean))); on('GET /users/:id', ([i]) => users[i] ?? no())
  on('GET /teams', () => list([team])); on('GET /teams/:id/members', (_, q) => list(people().filter((u) => u.displayName.toLowerCase().includes(String(q.q ?? '').toLowerCase())).map((user) => ({ user, role: 'member' }))))
  on('GET /teams/:id/channels', (_, q) => list(Object.values(chans).filter((c) => c.kind === 'public' && c.name.includes(String(q.q ?? '').toLowerCase())).map((c) => ({ channel: c, memberCount: 5, joined: true }))))
  on('POST /teams/:id/channels', (_, __, b) => { const i = fresh(); channel(i, String(b.name).trim().toLowerCase().replace(/\s+/g, '-'), b.purpose ?? '', { kind: b.kind ?? 'public', role: 'admin', name: b.name }); reads[i] = 0; return view(i) })
  on('PUT /teams/:id/sections', (_, __, b) => { sections.splice(0, sections.length, ...b.sections); return undefined })
  on('GET /channels/:id', ([i]) => view(i)); on('PATCH /channels/:id', ([i], _, b) => { Object.assign(chans[i], b); tell('channel.updated', { channel: chans[i] as Channel }); return view(i) }); on('PATCH /channels/:id/me', ([i], _, b) => { Object.assign(chans[i], b); return view(i) })
  on('POST /direct', (_, __, b) => { const i = b.userIds[0]; const old = Object.values(chans).find((c) => c.kind === 'dm' && c.memberIds.includes(i)); if (old) return view(old.id); const n = fresh(); channel(n, '', '', { teamId: null, kind: 'dm', name: '', memberIds: [ME, i] }); reads[n] = 0; return view(n) })
  on('GET /channels/:id/members', () => ({ ...list(people().map((user) => ({ user, role: user.id === C ? 'admin' : 'member', joinedAt: iso(t0 - 100 * DAY) }))), total: 5 })); on('GET /channels/:id/teams', () => list([{ id: TEAM, name: team.name, home: true, members: 5, teamSize: 5, canEnd: false }])); on('GET /channels/:id/audience', ([i]) => audience(i))
  on('GET /channels/:id/receipts', ([i], q) => { const ms = q.root ? thread(String(q.root)) : top(i); return { since: chans[i].receiptsSince, items: chans[i].receiptsSince === null ? [] : [A, B, C].map((userId, n) => ({ userId, seq: ms.at(-1 - n)?.seq ?? 0 })) } })
  on('GET /channels/:id/messages', ([i], q) => { let l = top(i); if (q.after) l = l.filter((m) => m.seq > Number(q.after)); if (q.before) l = l.filter((m) => m.seq < Number(q.before)); return page(l) }); on('GET /channels/:id/edits', ([i]) => ({ items: [], users: [], position: chans[i].lastSeq })); on('POST /channels/:id/edits/seen', () => undefined)
  on('POST /channels/:id/read', ([i], _, b) => { readTo(i, Number(b.seq)); if (!b.keepCleared) { for (const o of [...owed]) { const m = find(o)!; if (m.channelId === i && m.seq <= b.seq && !m.ackRequested) owed.delete(o) } refresh() } return undefined })
  on('GET /channels/:id/shift', ([i]) => practiceShift(i, messages, owners, runs, everyone()))
  on('GET /channels/:id/pins', ([i]) => list(messages.filter((m) => m.channelId === i && m.pinnedAt).map(seen))); on('GET /channels/:id/marks', ([i]) => list(messages.filter((m) => m.channelId === i && m.props.mark).reverse().map((m) => ({ message: seen(m), root: find(m.rootId) ?? null })))); on('GET /channels/:id/files', ([i]) => list(messages.filter((m) => m.channelId === i).flatMap((m) => m.files.map((f) => ({ file: f, messageId: m.id, channelId: i, userId: m.userId, createdAt: m.createdAt })))))
  on('GET /channels/:id/bookmarks', ([i]) => list(bookmarks[i] ?? [])); on('POST /channels/:id/bookmarks', ([i], _, b) => { const x = { id: fresh(), fileId: null, emoji: '', position: 0, ...b }; (bookmarks[i] ??= []).push(x); tell('bookmarks.changed', { channelId: i }); return x })
  on('GET /channels/:id/rota', ([i]) => ({ rota: i === CHANNELS.alerts ? { userIds: [ME, B], turnDays: 7, startsOn: day(-3), changeAt: '09:00', timezone: 'UTC' } : null, onCall: i === CHANNELS.alerts ? { userId: ME, until: iso(t0 + 4 * DAY), swap: false } : null, swaps: [], users: [] }))
  on('GET /channels/:id/alerts', ([i], q) => { const l = messages.filter((m) => m.channelId === i && m.props.alert); return { ...list(l.filter((m) => !q.state || q.state === (m.props.alert!.state === 'resolved' ? 'resolved' : m.props.alert!.owner ? 'taken' : 'open')).map((m) => ({ ...m.props.alert!, messageId: m.id, title: m.props.attachments![0].title }))), firing: l.filter((m) => m.props.alert!.state === 'firing').length, unowned: l.filter((m) => m.props.alert!.state === 'firing' && !m.props.alert!.owner).length, users: everyone() } })
  on('GET /channels/:id/jira/subscriptions', () => list([])); on('GET /channels/:id/call', () => null); on('GET /teams/:id/webhooks/incoming', () => list([])); on('GET /teams/:id/webhooks/outgoing', () => list([]))
  on('GET /teams/:id/commands', () => list([['remind', '[what] [in 20 minutes]', 'Get a reminder'], ['poll', '"question" "first" "second"', 'Ask the channel'], ['jira', 'create SUMMARY', 'Work with Jira issues'], ['status', '[text]', 'Change your status']].map(([trigger, hint, description]) => ({ id: null, teamId: null, trigger, hint, description })))); on('POST /channels/:id/commands', () => ({ ephemeral: 'Commands do not run in the practice space.' }))
  on('POST /channels/:id/messages', ([i], _, b) => {
    const m = post(i, ME, b.body, { rootId: b.rootId ?? null, clientId: b.clientId, priority: b.priority ?? '', ackRequested: !!b.ackRequested, persistent: !!b.persistent, burnSeconds: b.burnSeconds ?? null, props: { ...(b.broadcast ? { broadcast: true } : {}) } })
    if (m.ackRequested) [B, A, D].forEach((u, n) => later(1500 + n * 1500, () => { m.acks.push({ userId: u, at: iso(Date.now()) }); tell('message.acked', { messageId: m.id, channelId: i, acks: m.acks }) }))
    if (chans[i].kind === 'dm') later(1600, () => { m.reactions = [{ emoji: 'thumbsup', userIds: [chans[i].memberIds.find((x) => x !== ME)!] }]; tell('reaction.changed', { messageId: m.id, channelId: i, reactions: m.reactions }) })
    return seen(m)
  })
  const msg = ([i]: string[]) => find(i) ?? no()
  on('GET /messages/:id', (p) => seen(msg(p))); on('PATCH /messages/:id', (p, _, b) => { const m = msg(p); m.body = b.body; m.editedAt = iso(Date.now()); return changed(m) }); on('DELETE /messages/:id', (p) => { const m = msg(p); m.deletedAt = iso(Date.now()); tell('message.deleted', { id: m.id, channelId: m.channelId, rootId: m.rootId }) }); on('GET /messages/:id/revisions', () => list([]))
  on('GET /messages/:id/thread', (p) => { const m = msg(p); return { ...page([m, ...thread(m.id)]), thread: summary(m) } }); on('PUT /messages/:id/follow', ([i], _, b) => { follows[i] = b.following }); on('POST /messages/:id/thread/read', ([i], _, b) => { threadReads[i] = Math.max(threadReads[i] ?? 0, b.seq); tell('thread.read', { rootId: i, seq: b.seq }) })
  const react = (add: boolean): Handler => (p) => { const m = msg(p), e = decodeURIComponent(p[1]), r = m.reactions.find((x) => x.emoji === e); if (add) r ? r.userIds.push(ME) : m.reactions.push({ emoji: e, userIds: [ME] }); else if (r) r.userIds = r.userIds.filter((u) => u !== ME); m.reactions = m.reactions.filter((x) => x.userIds.length); tell('reaction.changed', { messageId: m.id, channelId: m.channelId, reactions: m.reactions }) }
  on('PUT /messages/:id/reactions/:e', react(true)); on('DELETE /messages/:id/reactions/:e', react(false)); on('PUT /messages/:id/pin', (p) => { msg(p).pinnedAt = iso(Date.now()); changed(msg(p)) }); on('DELETE /messages/:id/pin', (p) => { msg(p).pinnedAt = null; changed(msg(p)) })
  on('PUT /messages/:id/saved', ([i], _, b) => {
    const date = b.remindAt ?? null
    saved.set(i, date); handled.delete(i)
    if (date && b.ifNoReply) followUps.add(i); else followUps.delete(i)
    tell('saved.changed', { messageId: i, saved: true })
    if (date) {
      const delay = +new Date(date) - Date.now()
      if (delay < 2147483647) later(delay + 1, () => {
        if (saved.get(i) === date && !handled.has(i)) {
          followUps.delete(i); tell('saved.changed', { messageId: i, saved: true }); refresh()
        }
      })
    }
    refresh()
  })
  on('DELETE /messages/:id/saved', ([i]) => { saved.delete(i); followUps.delete(i); tell('saved.changed', { messageId: i, saved: false }); refresh() })
  on('GET /saved', (_, q) => list([...saved].reverse().flatMap(([i, date]) => {
    const m = find(i), remindAt = handled.has(i) ? null : date
    const ifNoReply = !!remindAt && followUps.has(i) && +new Date(remindAt) > Date.now()
    if (!m || m.deletedAt || (q.followUps && !ifNoReply)) return []
    return [{ message: seen(m), channel: place(m.channelId), remindAt, ifNoReply }]
  })))
  on('POST /practice/reply', (_, __, b) => {
    const m = find(b.id) ?? no()
    post(m.channelId, direct(m.id) ? B : A, 'Confirmed. Everything is ready.', { rootId: m.rootId ?? (direct(m.id) ? null : m.id) })
  })
  on('POST /messages/:id/ack', (p) => { const m = msg(p); if (!m.acks.some((a) => a.userId === ME)) m.acks.push({ userId: ME, at: iso(Date.now()) }); owed.delete(m.id); readTo(m.channelId, Math.max(reads[m.channelId], m.seq)); tell('message.acked', { messageId: m.id, channelId: m.channelId, acks: m.acks }); refresh() }); on('POST /messages/:id/reveal', (p) => seen(msg(p)))
  on('PUT /messages/:id/mark', (p, _, b) => {
    const m = msg(p), old = m.props.mark, at = iso(Date.now())
    const mark = b.ended && old?.kind === 'decision' ? old : { kind: b.kind, by: ME, at }
    m.props = { ...m.props, mark: b.ended ? { ...mark, ended: at } : mark }
    const root = find(m.rootId)
    if (root && b.kind === 'answer') { root.props = { ...root.props, answered: m.id }; changed(root) }
    return changed(m)
  })
  on('DELETE /messages/:id/mark', (p) => { const m = msg(p), { mark: _, ...props } = m.props; m.props = props; const root = find(m.rootId); if (root?.props.answered === m.id) { const { answered: __, ...rest } = root.props; root.props = rest; changed(root) } return changed(m) })
  on('GET /messages/:id/alert', (p) => ({ alert: msg(p).props.alert!, history: owners.filter((x) => x.messageId === msg(p).id), users: everyone() }))
  on('PUT /messages/:id/alert/owner', (p, _, b) => { const m = msg(p), a = m.props.alert!, at = iso(Date.now())
    if (a.owner !== b.userId) owners.unshift({ messageId: m.id, at, actorId: ME, action: !b.userId ? 'released' : b.userId === ME ? 'took' : 'handed', userId: b.userId })
    m.props = { ...m.props, alert: { ...a, owner: b.userId, takenAt: b.userId ? at : null, firstTakenAt: a.firstTakenAt ?? at } }; changed(m); if (b.userId && b.userId !== ME) reply(b.userId, m.channelId, 'I have it. Looking now.', 1200, { rootId: m.id }); return m.props.alert })
  on('POST /messages/:id/forward', (p, _, b) => post(b.channelId, ME, `${b.comment ? b.comment + '\n\n' : ''}> ${msg(p).body}`))
  on('POST /messages/move', (_, __, b) => {
    const l = (b.messageIds as ID[]).map((i) => find(i)!).sort((x, y) => x.seq - y.seq), from = l[0].channelId, to: ID = b.channelId ?? from, old = l.map((m) => m.rootId).filter((x): x is ID => !!x); const all = l.flatMap((m) => [m, ...thread(m.id)])
    const root = b.rootId ?? (b.together || (old.length && l.length > 1) ? l[0].id : null)
    for (const m of all) { const child = l.every((x) => x !== m); m.channelId = to; if (!child) { m.props = { ...m.props, moved: { by: ME, at: iso(Date.now()), channelId: from } }; m.rootId = root === m.id ? null : root } m.seq = ++seq }
    for (const m of messages) if (!m.rootId) { const r = thread(m.id); m.replyCount = r.length; m.lastReplyAt = r.at(-1)?.createdAt ?? null; m.repliers = [...new Set(r.map((x) => x.userId))] }
    chans[to].lastSeq = seq; reads[to] = seq
    if (b.note && to !== from) say(Date.now(), fresh(), from, ME, `@${me.username} moved ${all.length === 1 ? 'a message' : `${all.length} messages`} to ~${chans[to].slug}.`, { kind: 'system', props: { system: { type: 'moved' } } }); reads[from] = chans[from].lastSeq
    messages.sort((x, y) => x.seq - y.seq); tell('messages.moved', { channelId: from, toChannelId: to, messageIds: all.map((m) => m.id), rootId: root, oldRootIds: old }); return { moved: all.length, channelId: to, messageId: l[0].id, rootId: root }
  })
  on('GET /threads', (_, q) => { const l = Object.keys(follows).filter((r) => follows[r]).map((r) => summary(find(r)!)).filter((x) => q.filter === 'all' || x.unread); return { items: l, users: everyone(), nextCursor: '' } })
  on('GET /catch-up', catchUp)
  on('POST /catch-up/done', (_, __, b) => {
    for (const i of b.all ? messages.map((m) => m.id) : b.messageIds ?? []) {
      b.undo ? cleared.delete(i) : cleared.add(i)
      const date = saved.get(i)
      if (date && +new Date(date) <= Date.now()) b.undo ? handled.delete(i) : handled.add(i)
    }
    refresh()
  })
  on('PUT /drafts', () => undefined); on('GET /scheduled', () => list(scheduled)); on('POST /scheduled', (_, __, b) => { const s: Scheduled = { id: fresh(), rootId: null, fileIds: [], priority: '', error: '', ...b }; scheduled.push(s); return s })
  on('PATCH /scheduled/:id', ([i], _, b) => Object.assign(scheduled.find((s) => s.id === i) ?? no(), b)); on('DELETE /scheduled/:id', ([i]) => { scheduled = scheduled.filter((s) => s.id !== i) }); on('POST /scheduled/:id/send', ([i]) => { const s = scheduled.find((x) => x.id === i) ?? no(); scheduled = scheduled.filter((x) => x !== s); post(s.channelId, ME, s.body, { rootId: s.rootId }) })
  on('GET /search', (_, q) => find_(String(q.q ?? '')))

  on('GET /jira/status', () => ({ configured: true, flavor: 'dc', url: '', linked: true, username: me.username, displayName: me.displayName })); on('GET /jira/filters', () => list([])); on('GET /jira/projects', () => list([{ key: KEY, name: 'Practice' }])); on('GET /jira/projects/:key/types', () => list([{ id: '1', name: 'Task', fields: [] }, { id: '2', name: 'Bug', fields: [] }]))
  on('GET /jira/users', (_, q) => list(people().filter((u) => (u.username + ' ' + u.displayName.toLowerCase()).includes(String(q.q ?? '').toLowerCase())).map((u) => ({ username: u.username, displayName: u.displayName })))); on('GET /jira/issues', (_, q) => list(search(q))); on('GET /jira/cards', (_, q) => list(issues.filter((i) => String(q.keys).split(',').includes(i.key)))); on('GET /jira/issues/:key', ([k]) => detail(k))
  const touch = (i: JiraIssue) => { i.updated = iso(Date.now()); tell('jira.updated', { issue: i }) }
  on('PATCH /jira/issues/:key', ([k], _, b) => { const i = theIssue(k); Object.assign(i, b, b.assignee !== undefined ? { assigneeDisplay: people().find((u) => u.username === b.assignee)?.displayName ?? '' } : {}); touch(i); return detail(k) })
  on('POST /jira/issues/:key/transition', ([k], _, b) => { const i = theIssue(k), t = FLOW.find(([x]) => x === b.id) ?? no(); i.status = t[2]; i.statusCategory = t[2] === 'Done' ? 'done' : t[2] === 'To Do' ? 'todo' : 'in_progress'; touch(i); return detail(k) }); on('POST /jira/issues/:key/comments', ([k], _, b) => { (comments[k] ??= []).push({ id: fresh(), author: me.displayName, body: b.body, created: iso(Date.now()) }); return detail(k) })
  on('POST /jira/issues', (_, __, b) => { const i = issue(110 + issues.length, b.summary, 'To Do', '', { type: b.type === '2' ? 'Bug' : 'Task', description: b.description ?? '', reporterDisplay: me.displayName, updated: iso(Date.now()) }); issues.unshift(i); const m = find(b.messageId); if (m) { m.props = { ...m.props, jiraKeys: [i.key] }; changed(m); post(m.channelId, ME, `Created ${i.key} from this message.`, { rootId: m.rootId ?? m.id }) } return i })
  on('POST /jira/issues/:key/attach-thread', ([k], _, b) => { const m = msg([b.messageId]); m.props = { ...m.props, jiraKeys: [k] }; changed(m); return detail(k) })

  on('GET /me/work', () => ({ tasks: runs.filter((r) => r.status === 'active').flatMap((r) => r.tasks.filter((x) => x.assigneeId === ME && x.state === 'open').map((task) => ({ task, runId: r.id, runName: r.name }))), cards: cards.filter((c) => c.assigneeId === ME && c.columnId !== 'done').map((c) => ({ card: c, boardName: board.name, column: board.columns.find((x) => x.id === c.columnId)!.name })) }))
  on('GET /teams/:id/boards', () => list(boards())); on('GET /boards/:id', () => ({ board: boards()[0], cards })); on('POST /boards/:id/cards', (_, __, b) => { const c = card(b.columnId, b.title, null, { position: 99 }); cards.push(c); return c })
  on('PATCH /cards/:id', ([i], _, b) => { const c = cards.find((x) => x.id === i) ?? no(); Object.assign(c, b, { version: c.version + 1 }); return c }); on('DELETE /cards/:id', ([i]) => { cards = cards.filter((c) => c.id !== i) })
  on('POST /cards/:id/move', ([i], _, b) => { const c = cards.find((x) => x.id === i) ?? no(); const l = cards.filter((x) => x !== c && x.columnId === b.columnId).sort((x, y) => x.position - y.position); l.splice(b.position ?? l.length, 0, c); Object.assign(c, { columnId: b.columnId, version: c.version + 1, doneAt: b.columnId === 'done' ? iso(Date.now()) : null }); l.forEach((x, n) => { x.position = n }); tell('card.changed', { card: c }); return c })
  on('GET /teams/:id/playbooks', () => list(playbooks.map((p) => ({ ...p, activeRuns: runs.filter((r) => r.playbookId === p.id && r.status === 'active').length })))); on('GET /playbooks/:id', ([i]) => playbooks.find((p) => p.id === i) ?? no()); on('PUT /playbooks/:id', ([i], _, b) => Object.assign(playbooks.find((p) => p.id === i) ?? no(), b)); on('POST /teams/:id/playbooks', (_, __, b) => { const p = { ...book(fresh(), b.name, b.description, []), ...b }; playbooks.push(p); return p })
  on('POST /playbooks/:id/runs', ([i], _, b) => runView(start(playbooks.find((p) => p.id === i) ?? no(), b.name, b.ownerId ?? ME, Date.now())))
  on('GET /teams/:id/runs', (_, q) => list(runs.filter((r) => !q.status || r.status === q.status).map(runView))); on('GET /runs/:id', ([i]) => runView(theRun(i)))
  const moved = (r: RunDetail, kind: string, text = '') => { r.timeline.unshift({ id: r.timeline.length + 1, kind, actorId: ME, messageId: null, text, at: iso(Date.now()) }); tell('run.updated', { run: runView(r) }); if (r.upgrade) tell('upgrade.changed', { teamId: TEAM, upgradeId: up.id }); refresh(); return runView(r) }
  on('PATCH /runs/:id', ([i], _, b) => { const r = theRun(i); Object.assign(r, b); return moved(r, 'changed') }); on('POST /runs/:id/finish', ([i]) => { const r = theRun(i); r.status = 'finished'; r.finishedAt = iso(Date.now()); return moved(r, 'finished') }); on('POST /runs/:id/restore', ([i]) => { const r = theRun(i); r.status = 'active'; r.finishedAt = null; return moved(r, 'restored') })
  on('POST /runs/:id/timeline', ([i], _, b) => moved(theRun(i), 'note', b.text ?? '')); on('POST /runs/:id/updates', ([i], _, b) => moved(theRun(i), 'update', b.text)); on('POST /runs/:id/tasks', ([i], _, b) => { const r = theRun(i); r.tasks.push({ id: fresh(), checklist: b.checklist, position: 99, title: b.title, description: '', command: '', assigneeId: null, dueAt: null, state: 'open', changedBy: null, changedAt: null }); return moved(r, 'changed') })
  on('PATCH /run-tasks/:id', ([i], _, b) => { const r = runs.find((x) => x.tasks.some((y) => y.id === i)) ?? no(), x = r.tasks.find((y) => y.id === i)!; Object.assign(x, b, { changedBy: ME, changedAt: iso(Date.now()) }); tell('run.task', { runId: r.id, task: x }); moved(r, b.state === 'done' ? 'task_done' : 'changed', x.title); return x }); on('DELETE /run-tasks/:id', ([i]) => { for (const r of runs) r.tasks = r.tasks.filter((x) => x.id !== i) })

  on('GET /teams/:id/upgrades', (_, q) => ({ flow, upgrades: !!up.ended === !!q.ended ? [upgrade()] : [], pauses, running })); on('GET /upgrades/:id', () => upgrade())
  on('POST /upgrades/:id/events', (_, __, b) => {
    const s = step(b.step || up.currentId), at = Date.now(); if (b.action === 'done' && s) { s.mark = { ...mark(ME, at, b.text ?? ''), from: b.from ?? null, to: b.to ?? null }; up.since = iso(at); up.blocked = null } else if (b.action === 'undo' && s) s.mark = null; else if (b.action === 'lift' && s) s.liftedAt = iso(at); else if (b.action === 'blocked') up.blocked = mark(ME, at, b.text); else if (b.action === 'unblocked') up.blocked = null; else if (b.action === 'finish' || b.action === 'cancel') { up.ended = mark(ME, at, b.text ?? ''); up.how = b.action } else if (b.action === 'reopen') { up.ended = null; up.how = '' }
    events.push({ id: events.length + 1, action: b.action, step: b.step ?? '', text: b.text ?? '', data: {}, userId: ME, at: iso(at) }); tell('upgrade.changed', { teamId: TEAM, upgradeId: up.id }); for (const r of runs) if (r.upgrade) tell('run.updated', { run: runView(r) }); refresh(); return upgrade()
  })
  on('POST /upgrades/:id/runs', (_, __, b) => { const s = step(b.step) ?? no(); const r = start(playbooks[0], b.name, ME, Date.now(), fresh(), { id: up.id, app: up.app, version: s.version, stepId: s.id, label: s.label, state: 'now', offer: false }); events.push({ id: events.length + 1, action: 'run', step: s.id, text: '', data: { run: r.id }, userId: ME, at: iso(Date.now()) }); tell('upgrade.changed', { teamId: TEAM, upgradeId: up.id }); refresh(); return runView(r) })
  on('GET /teams/:id/running', () => ({ items: running, users: everyone(), decisions: {} })); on('GET /teams/:id/running/history', (_, q) => { const r = running.find((x) => x.app === q.app && x.environment === q.environment); return list(r ? [{ id: 1, at: r.changedAt, what: 'version', versions: r.versions, digests: r.digests, state: r.state, ownerId: null, decisionId: null, userId: PEOPLE.alerts }] : []) }); on('PATCH /teams/:id/running', (_, __, b) => { const r = running.find((x) => x.app === b.app && x.environment === b.environment) ?? no(); Object.assign(r, b); return r })

  on('GET /channels/:id/pages', ([i]) => list(pages.filter((p) => p.channelId === i))); on('GET /pages/:id', ([i]) => pages.find((p) => p.id === i) ?? no()); on('PATCH /pages/:id', ([i], _, b) => { const p = pages.find((x) => x.id === i) ?? no(); Object.assign(p, b); tell('page.changed', { page: p }); return p })
  on('POST /channels/:id/pages', ([i], _, b) => { const p: Page = { id: fresh(), channelId: i, parentId: b.parentId ?? null, title: b.title || 'Untitled', emoji: b.emoji ?? '', creatorId: ME, updatedBy: ME, position: pages.length, createdAt: iso(Date.now()), updatedAt: iso(Date.now()), canEdit: true }; pages.push(p); return { ...p, initialText: b.text ?? '' } })
  on('GET /pages/:id/state', async ([i], q) => { if (q.after || !TEXT[i]) return { updates: [], lastId: Number(q.after ?? 0) }; const [Y, { toB64 }] = await Promise.all([import('yjs'), import('@/pages/sync')]); const d = new Y.Doc(); d.getText('body').insert(0, TEXT[i]); return { updates: [toB64(Y.encodeStateAsUpdate(d))], lastId: 1 } })
  on('POST /pages/:id/updates', () => undefined); on('POST /pages/:id/compact', () => undefined); on('GET /pages/:id/versions', () => list([])); on('GET /emoji', () => list([]))

  function no(): never { throw new Failure(404, 'practice', 'This part does not work in the practice space.') }
  return {
    async handle(method: string, path: string, q: Query | undefined, body: unknown): Promise<unknown> {
      const [p, tail] = path.split('?'), query = { ...Object.fromEntries(new URLSearchParams(tail)), ...q }
      const r = routes.find(([m, x]) => m === method && x.test(p)); if (!r) return no()
      return copy(await r[2](r[1].exec(p)!.slice(1), query, body ?? {}))
    },
    channels: () => Object.keys(chans).map(view), users: everyone,
  }
}
export type Practice = ReturnType<typeof create>
