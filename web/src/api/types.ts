// The contract between server and interface. Go structs must marshal to exactly these shapes.
export type ID = string // UUIDv7
export type Time = string // RFC 3339

export type Presence = 'online' | 'away' | 'dnd' | 'offline'
export interface User {
  id: ID; username: string; displayName: string; email: string; title: string; kind: 'person' | 'bot'
  isGuest: boolean; roles: string[]; avatarFileId: ID | null; presence: Presence
  statusEmoji: string; statusText: string; statusUntil: Time | null; timezone: string; deactivatedAt: Time | null
}
export interface Me extends User {
  permissions: string[] // "*" means all
  prefs: Prefs
  termsRequired: { id: ID; body: string } | null
  authSource: 'oidc' | 'local' | 'bot' | 'import'
  jiraLinked: boolean
}
export type FocusProfile = 'available' | 'deep' | 'on-call'
export interface Parked { channelId: ID; messageId?: ID; offset?: number; rootId?: ID; replyId?: ID; replyOffset?: number }
export interface PinnedQuery { q: string; teamId?: ID }
export interface Macro { name: string; actions: string[] }
export interface Prefs {
  ultra?: boolean; ultraPaused?: boolean; ultraSounds?: boolean; incidentMode?: boolean
  focusProfile?: FocusProfile; undoSendSeconds?: number
  parked?: Parked[]; pinnedQueries?: PinnedQuery[]; macros?: Macro[]
  theme?: 'light' | 'dark' | 'system'; density?: 'comfortable' | 'compact'; clock24?: boolean; landscapes?: boolean
  notifyDesktop?: 'all' | 'mentions' | 'none'; notifyEmail?: 'immediate' | 'hourly' | 'never'; notifyPush?: 'all' | 'mentions' | 'none'
  keywords?: string[]; sound?: boolean; enterSends?: boolean; threadFollowOnReply?: boolean
  quietHours?: { enabled: boolean; from: string; to: string; days: number[] } // "22:00", 0 = Sunday
  lastTeamId?: ID; setupTeam?: ID | null /* the first team, while its setup steps are still shown */; showJoinMessages?: boolean; timezoneChosen?: boolean /* set by a person or taken from their first device */; sendReadReceiptsForAcks?: boolean
  catchUpSeen?: boolean /* this person has opened Catch up, so the sidebar no longer points at it */
}
export interface Team { id: ID; slug: string; name: string; description: string; open: boolean; role: 'member' | 'admin' | null; memberCount: number; retentionDays: number | null; archivedAt: Time | null }
export interface AccessRule { attr: string; op: 'in' | 'not_in' | 'has_all'; values: string[] }
export interface Channel {
  id: ID; teamId: ID | null; kind: 'public' | 'private' | 'dm' | 'group'; slug: string; name: string; purpose: string; header: string
  posting: 'everyone' | 'admins'; classification: string; accessPolicy: { all: AccessRule[] } | null; retentionDays: number | null
  creatorId: ID | null; archivedAt: Time | null; createdAt: Time; lastSeq: number; lastMessageAt: Time | null
  sharedTeamIds: ID[] /* teams it is shared with, beside teamId */; receiptsSince: number | null /* read receipts cover messages after this seq; null: off */
}
/** A channel in my sidebar: Channel plus my own state. */
export interface MyChannel extends Channel {
  role: 'member' | 'admin' | '' /* a public channel I am only looking at */; lastReadSeq: number; unread: number /* top-level messages after lastReadSeq, capped at 100 */; mentionCount: number
  notify: 'default' | 'all' | 'mentions' | 'none'; muted: boolean; hidden: boolean
  canPost: boolean; canManage: boolean
  memberIds: ID[] // dm and group only; empty otherwise
  liveCallId: ID | null
  edited: number // messages I had read that others changed since, capped at 20; see GET /channels/{id}/edits
}
export interface ChannelMember { user: User; role: 'member' | 'admin'; joinedAt: Time }
export interface SidebarSection { id: ID; name: string; position: number; collapsed: boolean; sort: 'manual' | 'alpha' | 'recent'; channelIds: ID[] }
export interface Bookmark { id: ID; title: string; url: string; fileId: ID | null; emoji: string; position: number }

export interface FileInfo { id: ID; name: string; mime: string; size: number; width: number | null; height: number | null; hasThumb: boolean }
export interface Reaction { emoji: string; userIds: ID[] } // emoji: shortcode without colons, e.g. "thumbsup" or a custom name
export interface Message {
  id: ID; seq: number; channelId: ID; userId: ID; rootId: ID | null
  kind: 'user' | 'system' | 'bot' | 'run' | 'jira' | 'call' | 'page'
  body: string // Markdown; mentions are plain @username, @group, @channel, @here
  props: MessageProps; priority: '' | 'important' | 'urgent'; ackRequested: boolean; persistent: boolean
  burnSeconds: number | null; burned: boolean; expiresAt: Time | null; clientId: string | null
  pinnedAt: Time | null; replyCount: number; lastReplyAt: Time | null; repliers: ID[]
  editedAt: Time | null; deletedAt: Time | null; createdAt: Time
  files: FileInfo[]; reactions: Reaction[]; acks: { userId: ID; at: Time }[]; saved: boolean
}
export interface MessageProps {
  system?: { type: string; [k: string]: unknown } // join | leave | rename | header | archived | call_started | call_ended …
  overrideName?: string; overrideIcon?: string    // webhooks
  attachments?: Attachment[]                       // Mattermost and Slack compatible
  previews?: { url: string; title: string; description: string; site: string }[]
  jiraKeys?: string[]                              // issue keys found in the body; render a live card for each
  mentionsSuppressed?: { limit: number; members: number } // @channel/@here reached more members than allowed; nobody was notified by it
  upgradeId?: ID; upgradeStep?: string /* a playbook is offered for this step */; runId?: ID; pageId?: ID; callId?: ID
  endedAt?: Time; durationSeconds?: number        // call messages, once the call has ended
  broadcast?: boolean                              // reply also shown in channel
  dataRemoved?: boolean                            // spillage removal; body is gone
  mark?: { kind: 'decision' | 'answer'; by: ID; at: Time; ended?: Time } // ended: a decision that no longer stands
  answered?: ID                                    // on a question: the reply marked as its answer
  moved?: { by: ID; at: Time; channelId?: ID; rootId?: ID } // where it was before; no channelId when that channel is private
  alert?: AlertState                               // webhook alerts that can be taken
}
/** Who has an alert. A copy of the server's record, kept on the message. */
export interface AlertState { state: 'firing' | 'resolved'; owner: ID | null; takenAt: Time | null /* since when the owner has had it */; firstTakenAt: Time | null; firedAt: Time; resolvedAt: Time | null }
export interface AlertHistory { alert: AlertState; history: { at: Time; actorId: ID; action: 'took' | 'handed' | 'released'; userId: ID | null }[] /* newest first */; users: User[] }
export interface AlertList { items: (AlertState & { messageId: ID; title: string })[]; nextCursor: string; firing: number; unowned: number; users: User[] }
export interface Rota { userIds: ID[]; turnDays: number; startsOn: string /* 2026-01-05 */; changeAt: string /* 09:00 */; timezone: string }
export interface RotaSwap { id: ID; userId: ID; startsAt: Time; endsAt: Time }
export interface RotaView { rota: Rota | null; onCall: { userId: ID; until: Time; swap: boolean } | null; swaps: RotaSwap[]; users: User[] }
export interface Attachment { fallback?: string; color?: string; pretext?: string; author_name?: string; author_link?: string; title?: string; title_link?: string; text?: string; fields?: { title: string; value: string; short?: boolean }[]; image_url?: string; footer?: string }
export interface MessagePage {
  messages: Message[]; users: User[]; hasOlder: boolean; hasNewer: boolean // oldest first
  newReplies?: Record<ID, { count: number /* at most 100 */; first: ID }> // by root id: replies of others I have not read
  answers?: Record<ID, { id: ID; userId: ID; text: string /* first line, plain */ }> // by question id, when the answer is not in this page
}
/** What happened in a channel since a position. See "Catching up" in docs/API.md. */
export interface ChannelChanges { changes: ChannelChange[] /* by position */; users: User[]; next: number /* pass as `after` */; more: boolean }
export interface ChannelChange { position: number; what: ('new' | 'edited' | 'deleted' | 'reactions' | 'marked' | 'arrived' | 'left')[]; id: ID; rootId: ID | null; message: Message | null /* null: it is no longer here */ }
export interface ChannelEdits { items: { message: Message; root: Message | null; position: number; at: Time }[] /* newest change first, at most 20 */; users: User[]; position: number /* pass to /edits/seen */ }
/** Who can read what is written in a channel. Bots and deactivated accounts are not counted. */
export interface Audience {
  people: number // everyone who can read it, me and guests included
  members: number // of the channel
  teams: { id: ID; name: string; people: number; home: boolean; open: boolean /* anybody who is not a guest may join it */ }[] // whose people can open it without being invited; empty for a private channel
  guests: ID[] /* at most 50 */; guestCount: number; users: User[] // the guests
  auditors: boolean // somebody holds a role that can export messages
}
export interface ThreadSummary { root: Message; lastReply: Message | null; unread: number; mentionCount: number; following: boolean; lastReadSeq: number; channel: { id: ID; name: string; kind: Channel['kind'] } }
export interface Marked { message: Message; root: Message | null }
export interface ChannelTeam { id: ID; name: string; home: boolean; members: number; teamSize: number; canEnd: boolean }
export interface Draft { channelId: ID; rootId: ID | null; body: string; props: Record<string, unknown>; updatedAt: Time }
export interface Scheduled { id: ID; channelId: ID; rootId: ID | null; body: string; fileIds: ID[]; priority: string; sendAt: Time; error: string }
export interface Saved { ifNoReply?: boolean; message: Message; channel: { id: ID; name: string; kind: Channel['kind'] }; remindAt: Time | null }

/** Catch up: one list of everything waiting on me, most pressing first. */
export interface CatchUp {
  items: CatchUpItem[]
  channels: { channelId: ID; unread: number; edited: number /* messages I had read that others changed since */; latest: Message | null }[] // unread or changed, but not addressed to me
  users: User[]
}
export type CatchUpItem =
  | { type: 'mention'; reason: 'direct' | 'channel' | 'here' | 'group' | 'thread' | 'dm' | 'keyword'; count: number; message: Message; root: Message | null; channel: { id: ID; name: string; kind: Channel['kind'] }; at: Time }
  | { type: 'ack'; message: Message; channel: { id: ID; name: string; kind: Channel['kind'] }; at: Time } // I still owe an acknowledgement
  | { type: 'reminder'; message: Message; channel: { id: ID; name: string; kind: Channel['kind'] }; at: Time }
  | { type: 'task'; runId: ID; runName: string; taskId: ID; title: string; dueAt: Time | null; at: Time }
  | { type: 'card'; boardId: ID; boardName: string; cardId: ID; title: string; dueOn: string | null; at: Time }
  | { type: 'upgrade'; upgradeId: ID; teamId: ID; app: string; label: string; at: Time; stepId: string; offer: '' | 'start' | 'running' | 'confirm'; runId: ID | null; openTasks: number } // the next step of an upgrade is mine

export interface SearchResult { messages: { message: Message; channel: { id: ID; name: string; kind: Channel['kind'] }; snippet: string /* HTML-escaped, matches wrapped in <mark> */ }[]; files: { file: FileInfo; messageId: ID; channelId: ID; userId: ID; createdAt: Time }[]; pages: { id: ID; channelId: ID; title: string; snippet: string }[]; users: User[]; nextCursor: string; tookMs: number }

// ─── work
export interface JiraIssue { key: string; url: string; project: string; summary: string; description: string; status: string; statusCategory: 'todo' | 'in_progress' | 'done'; type: string; typeIcon: string; priority: string; assignee: string; assigneeDisplay: string; reporterDisplay: string; labels: string[]; epicKey: string; epicName: string; fixVersions: string[]; dueDate: string | null; updated: Time; stale: boolean }
export interface JiraIssueDetail extends JiraIssue { comments: { id: string; author: string; body: string; created: Time }[]; transitions: { id: string; name: string; to: string; toCategory: string; requiredFields: JiraField[] }[]; links: { type: string; key: string; summary: string; status: string }[]; subtasks: { key: string; summary: string; status: string }[]; messages: { messageId: ID; channelId: ID; relation: string }[] }
export interface JiraField { id: string; name: string; required: boolean; type: 'text' | 'multiline' | 'select' | 'multiselect' | 'user' | 'date' | 'number' | 'labels' | 'unsupported'; options: { id: string; name: string }[] }
export interface JiraStatus { configured: boolean; flavor: string; url: string; linked: boolean; username: string; displayName: string }
export interface JiraSubscription { id: ID; channelId: ID; name: string; project: string; filter: { types?: string[]; labels?: string[]; priorities?: string[]; statuses?: string[] }; events: ('created' | 'transitioned' | 'commented' | 'assigned')[] }
export interface Board { id: ID; teamId: ID; channelId: ID | null; name: string; description: string; kind: 'local' | 'jira'; jql: string; columns: { id: string; name: string; statuses?: string[]; done?: boolean; limit?: number }[]; archivedAt: Time | null; openCount: number; canEdit: boolean }
export interface Card { id: ID; boardId: ID; columnId: string; position: number; title: string; body: string; assigneeId: ID | null; dueOn: string | null; labels: string[]; jiraKey: string | null; jira: JiraIssue | null; messageId: ID | null; doneAt: Time | null; version: number }
export interface MyWork { tasks: { task: RunTask; runId: ID; runName: string }[]; cards: { card: Card; boardName: string; column: string }[] }
export interface Playbook { id: ID; teamId: ID; name: string; description: string; definition: PlaybookDefinition; canEdit: boolean; activeRuns: number; updatedAt: Time }
export interface PlaybookDefinition { checklists: { name: string; tasks: { title: string; description?: string; command?: string; assignee?: 'owner' | 'starter' | ID | null; dueMinutes?: number | null }[] }[]; channel: { mode: 'new' | 'existing'; channelId?: ID | null; private: boolean; inviteUserIds: ID[]; inviteGroupIds: ID[] }; severities: string[]; updateEveryMinutes: number | null; broadcastChannelIds: ID[]; retrospectiveTemplate: string; createJira?: { project: string; issueType: string } | null; triggerPhrases: string[]; welcome: string }
export interface Run { id: ID; playbookId: ID | null; teamId: ID; channelId: ID | null; name: string; summary: string; ownerId: ID | null; status: 'active' | 'finished'; severity: string; severities: string[]; updateEveryMinutes: number | null; nextUpdateAt: Time | null; retrospective: string; retrospectiveDoneAt: Time | null; jiraKey: string | null; startedAt: Time; finishedAt: Time | null; taskCounts: { total: number; done: number; overdue: number } }
export interface RunTask { id: ID; checklist: string; position: number; title: string; description: string; command: string; assigneeId: ID | null; dueAt: Time | null; state: 'open' | 'in_progress' | 'done' | 'skipped'; changedBy: ID | null; changedAt: Time | null }
export interface RunDetail extends Run { tasks: RunTask[]; timeline: { id: number; kind: string; actorId: ID | null; messageId: ID | null; text: string; at: Time }[]; upgrade: { id: ID; app: string; version: string; stepId: string; label: string; state: UpgradeStep['state'] | ''; offer: boolean } | null }

// ─── upgrade paths. Idaten keeps the record; it approves, pauses and deploys nothing.
export interface UpgradeStage { id: string; name: string; environments: string[] /* empty: people mark it */; pauseName: string; pauseRole: string; upgradeRole: string; signoffs: { id: string; name: string; role: string }[]; playbookId: ID | null /* followed to upgrade this stage */ }
/** The playbook of an upgrade step's stage, its run, and what is offered there. Nothing is started or marked by itself. */
export interface StepPlaybook { id: ID; name: string; removed: boolean; runName: string /* suggested */ }
export interface StepRun { id: ID; name: string; status: 'active' | 'finished'; ownerId: ID | null; done: number; total: number; canOpen: boolean /* false: name and counts are empty */ }
export interface UpgradeFlow { approvedStatuses: string[]; ticketRole: string; approvedRole: string; stages: UpgradeStage[]; roles: { name: string; userIds: ID[] }[]; channelId: ID | null; version: number /* 0: never saved */ }
export interface UpgradeMark { userId: ID | null; at: Time; text: string; for: string; from: Time | null; to: Time | null }
export interface UpgradeStep { id: string; kind: 'ticket' | 'approved' | 'signoff' | 'pause' | 'upgraded'; label: string; role: string; stageId: string; version: string; state: 'done' | 'now' | 'blocked' | 'unsure' | 'later'; mark: UpgradeMark | null; seen: UpgradeMark | null; liftedAt: Time | null; differs: string; detail: string; playbook: StepPlaybook | null; run: StepRun | null; offer: '' | 'start' | 'confirm' }
export interface UpgradeEvent { id: number; action: 'start' | 'path' | 'done' | 'saw' | 'undo' | 'lift' | 'blocked' | 'unblocked' | 'ticket' | 'finish' | 'cancel' | 'reopen' | 'run'; step: string; text: string; data: { versions?: string[]; ticket?: string; from?: Time; to?: Time; for?: string; run?: ID }; userId: ID | null; at: Time }
export interface Upgrade { id: ID; teamId: ID; app: string; fromVersion: string; versions: string[] /* the stops, in order; the last is the target */; ticket: { key: string; title: string; status: string; category: string } | null; stageTickets: Record<string, string>; steps: UpgradeStep[]; currentId: string; blocked: UpgradeMark | null; liftable: string[]; since: Time; startsAt: Time | null; endsAt: Time | null; ended: UpgradeMark | null; how: '' | 'finish' | 'cancel'; creatorId: ID | null; createdAt: Time; messageId: ID | null; events?: UpgradeEvent[] }
export interface Pause { id: string; stageId: string; text: string; from: Time; to: Time | null; userId: ID | null; upgradeId: ID | null; liftedAt: Time | null }
export type RunningState = 'healthy' | 'progressing' | 'failing' | 'unknown'
export interface RunningVersion {
  environment: string; app: string; versions: string[]; digests: string[] /* sha256:…; empty if not reported */
  state: RunningState; stateSince: Time | null; healthySince: Time | null /* null unless healthy */; changedAt: Time /* when this version or digest was first seen */
  ownerId: ID | null; decisionId: ID | null /* a message; null too if the reader may not see it */; reportedAt: Time; reporterId: ID | null
}
export interface RunningList { items: RunningVersion[]; users: User[]; decisions: Record<ID, { channelId: ID; text: string /* first line */; ended: boolean }> }
export interface RunningEvent { id: number; at: Time; what: 'version' | 'state' | 'owner' | 'decision'; versions: string[]; digests: string[]; state: RunningState; ownerId: ID | null; decisionId: ID | null; userId: ID | null /* who reported or changed it */ }
export interface UpgradeBoard { flow: UpgradeFlow; upgrades: Upgrade[]; pauses: Pause[]; running: RunningVersion[] }

// ─── pages and calls
export interface Page { id: ID; channelId: ID; parentId: ID | null; title: string; emoji: string; creatorId: ID | null; updatedBy: ID | null; position: number; createdAt: Time; updatedAt: Time; canEdit: boolean; initialText?: string /* only in the reply to create */ }
export interface PageState { updates: string[] /* base64 Yjs */; lastId: number }
export interface PageVersionContent { updates: string[]; state: string /* set when updates has one entry */; text: string }
export interface PageVersion { id: ID; title: string; userId: ID | null; createdAt: Time }
export interface Call { id: ID; channelId: ID; startedBy: ID | null; startedAt: Time; endedAt: Time | null; participants: { userId: ID; connId: ID | null /* socket to signal */; joinedAt: Time; muted: boolean; sharing: boolean; handRaised: boolean }[] }
export interface CallJoin { call: Call; iceServers: { urls: string[]; username?: string; credential?: string }[]; maxParticipants: number }

// ─── integrations
export interface IncomingWebhook { id: string; teamId: ID; channelId: ID; name: string; iconUrl: string; lockedChannel: boolean; url: string; creatorId: ID; lastUsedAt: Time | null }
export interface OutgoingWebhook { id: ID; teamId: ID; channelId: ID | null; name: string; triggerWords: string[]; url: string; enabled: boolean; creatorId: ID; secret?: string /* only on create */; lastStatus: number | null; lastError: string }
export interface SlashCommand { id: ID | null /* null = built in */; teamId: ID | null; trigger: string; description: string; hint: string; url?: string; secret?: string }
export interface Bot { user: User; ownerId: ID; tokens: AccessToken[] }
export interface AccessToken { id: ID; name: string; lastUsedAt: Time | null; expiresAt: Time | null; createdAt: Time; token?: string /* only on create */ }

// ─── admin
export interface AdminUser extends User { authSource: string; lastActiveAt: Time | null; createdAt: Time; attributes: Record<string, string[]>; sessionCount: number; groups: string[]; managedBy: string /* identity provider that rewrites roles, guest and attributes at next sign-in; "" = none */ }
export interface Group { id: ID; name: string; displayName: string; source: 'custom' | 'oidc'; externalId: string | null; mentionable: boolean; memberCount: number }
export interface GroupLink { id: ID; groupId: ID; kind: 'team' | 'channel' | 'role'; target: string; targetName: string; asAdmin: boolean }
export interface Role { name: string; displayName: string; permissions: string[]; builtIn: boolean; memberCount: number }
export interface AuditEntry { id: number; at: Time; actorId: ID | null; actorName: string; action: string; targetType: string; targetId: string; outcome: 'success' | 'denied' | 'failure'; ip: string; detail: Record<string, unknown> }
export interface LegalHold { id: ID; name: string; reason: string; userIds: ID[]; channelIds: ID[]; startsAt: Time | null; endsAt: Time | null; releasedAt: Time | null; createdAt: Time; messageCount: number }
export interface ComplianceExport { id: ID; name: string; params: { from: Time | null; to: Time | null; userIds: ID[]; channelIds: ID[]; format: 'jsonl' | 'csv' | 'eml'; includeFiles: boolean }; status: 'queued' | 'running' | 'done' | 'failed'; messages: number; error: string; fileId: ID | null; createdAt: Time; finishedAt: Time | null }
export interface SystemOverview { version: string; fips: boolean; pods: { name: string; users: number; updatedAt: Time }[]; counts: { users: number; activeToday: number; teams: number; channels: number; messages: number; messagesToday: number; files: number; storageBytes: number; databaseBytes: number }; health: { name: string; ok: boolean; off: boolean; detail: string }[]; jobs: { name: string; lastRunAt: Time | null; lastError: string }[]; messagesByDay: { day: string; count: number }[] }
export interface PublicSettings {
  siteName: string
  banner: { enabled: boolean; text: string; tone: 'info' | 'warning' | 'critical'; dismissible: boolean }
  classification: { enabled: boolean; system: string /* marking key */; markings: { key: string; label: string; background: string; color: string }[] }
  linkPreviews: boolean; callsEnabled: boolean; aiEnabled: boolean; jiraEnabled: boolean; pushPublicKey: string; maxUploadBytes: number
  editWindowSeconds: number /* -1 = no limit */; allowBurnOnRead: boolean; allowReceipts: boolean; teamCreation: 'admins' | 'members'; oidc: { enabled: boolean; name: string; autoRedirect: boolean }; localLogin: boolean; version: string
}
export interface AdminSettings { // PUT merges whichever sections are sent
  site: { name: string; editWindowSeconds: number; allowBurnOnRead: boolean; allowReceipts: boolean; teamCreation: 'admins' | 'members'; publicChannelCreation: 'admins' | 'members'; privateChannelCreation: 'admins' | 'members'; channelMentionLimit: number }
  banner: PublicSettings['banner']; classification: PublicSettings['classification']
  retention: { messageDays: number | null; fileDays: number | null; auditDays: number | null; purgeDeletedDays: number }
}
export interface ApiError { code: string; message: string; fields?: Record<string, string> }
