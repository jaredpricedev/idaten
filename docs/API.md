# Idaten API

Base path `/api/v1`. JSON in and out, camelCase. Shapes are the TypeScript types in `web/src/api/types.ts`; that file is the contract.

Auth is the `idaten_session` cookie, or `Authorization: Bearer <token>` for personal and bot tokens. Errors are `{"error": ApiError}`. Lists return `{"items": [...], "nextCursor": ""}` unless a named type is given. `204` when there is nothing to return. Ids are UUIDv7.

Times are RFC 3339 UTC. PATCH changes only the fields sent.

## Session (auth)
| | |
|---|---|
| `GET /public` | public → `PublicSettings` |
| `GET /auth/oidc/start?to=/path` | public → 302 to Keycloak (PKCE S256, state, nonce) |
| `GET /auth/oidc/callback` | public → sets cookie, 302 |
| `POST /auth/oidc/backchannel-logout` | public, machine; Keycloak posts `logout_token` |
| `POST /auth/local` `{username,password}` | public, rate limited, only if local login is on |
| `POST /auth/logout` | → `{"redirect": url}` RP-initiated logout |
| `GET /me` → `Me` · `PATCH /me` `{title,timezone,prefs}` (prefs merge; display name only when authSource is local) |
| `PUT /me/status` `{manualStatus:''\|'away'\|'dnd'\|'offline', emoji, text, until}` |
| `POST /me/avatar` multipart `file` · `POST /me/terms` `{id}` |
| `GET /me/sessions` `{items:[{id,userAgent,ip,createdAt,lastSeenAt,current}]}` · `DELETE /me/sessions/{id}` |
| `GET /me/tokens` · `POST /me/tokens` `{name,expiresAt}` → `AccessToken` with token · `DELETE /me/tokens/{id}` |

## Teams, people, channels (chat)
| | |
|---|---|
| `GET /bootstrap` | everything the app needs at start: `{me, teams, channels: MyChannel[], sections: {[teamId]: SidebarSection[]}, users: User[], drafts, groups, emoji:[{name,fileId}], eventId, threadUnread, catchUpCount}`. `users` = members of my DMs plus me. `eventId` is the socket resume point, read before the rest. |
| `GET /teams` (mine + open ones) · `POST /teams` `{name,slug,description,open}` · `PATCH /teams/{id}` · `POST /teams/{id}/join` · `POST /teams/{id}/leave` |
| `GET /teams/{id}/members?q&cursor` → items `{user,role}` · `POST /teams/{id}/members` `{userIds}` · `PATCH /teams/{id}/members/{userId}` `{role}` · `DELETE` |
| `GET /teams/{id}/channels?q&archived&cursor` | public channels to browse; items `{channel, memberCount, joined}` |
| `POST /teams/{id}/channels` `{name,kind,purpose,posting,memberIds,classification,accessPolicy}` → `MyChannel` |
| `PUT /teams/{id}/sections` `{sections: SidebarSection[]}` | whole-list save, per user |
| `POST /direct` `{userIds}` → `MyChannel` (dm for 1 other, group for 2–7) |
| `GET /channels/{id}` → `MyChannel` · `PATCH /channels/{id}` `{name,purpose,header,posting,classification,accessPolicy,kind,retentionDays,receipts}` (`receipts`: true or false; `receiptsSince` on the channel is the first sequence number they cover) |
| `GET /channels/{id}/teams` → items `ChannelTeam` · `PUT\|DELETE /channels/{id}/teams/{teamId}` | shares the channel with a team (up to 20), or ends that. Sharing needs an admin of the channel who is in the other team; an admin of the other team can end it too. `sharedTeamIds` on the channel lists them; the channel's own team is always `teamId` |
| `GET /channels/{id}/receipts?root` → `{since, items:[{userId,seq}]}` | how far each member has read, never below `since`; with `root`, in that thread. `since` is null and `items` empty when receipts are off for the server or the channel. Channels of up to 200 people |
| `POST /channels/{id}/join` · `/leave` · `/archive` · `/unarchive` |
| `GET /channels/{id}/members?q&cursor` → `ChannelMember` (the first page without `q` adds `total`) · `POST` `{userIds}` · `PATCH /channels/{id}/members/{userId}` `{role}` · `DELETE` |
| `PATCH /channels/{id}/me` `{notify,muted,hidden}` |
| `PUT /me/muted` `{channelIds,muted}` → `{changed}` | mutes or unmutes up to 500 of my channels at once |
| `GET /channels/{id}/audience` → `Audience` | who can read what is written here: how many people, whose teams, which guests. For anybody who can read the channel |
| `POST /channels/{id}/read` `{seq}` | marks read up to seq (may move backwards: "mark unread from here"); clears mention rows at or below it. Moving backwards puts back mentions after it unless `keepCleared` is true |
| `GET /channels/{id}/bookmarks` · `POST` · `PATCH /bookmarks/{id}` · `DELETE /bookmarks/{id}` |
| `GET /channels/{id}/files?q&cursor` · `GET /channels/{id}/export?format=jsonl\|csv` (channel admin; audited) |
| `GET /users?q&teamId&channelId&notInChannelId&limit` → items `User` (trigram search) · `GET /users/by-ids?ids=a,b` · `GET /users/{id}` |
| `GET /groups?q` → `Group` · `GET /groups/{id}/members` |

## Messages (chat)
| | |
|---|---|
| `GET /channels/{id}/messages?before=<seq>&after=<seq>&around=<seq>&limit=50` → `MessagePage` | top level plus broadcast replies |
| `GET /channels/{id}/changes?after=<position>&limit=100` → `ChannelChanges` | everything that happened in a channel since a position, in one order: new messages and replies (each with its `rootId`), edits, deletions, reactions, marks, and messages that moved away. See "Catching up" |
| `GET /channels/{id}/edits` → `ChannelEdits` · `POST /channels/{id}/edits/seen` `{position}` | messages I had read that somebody else changed more than two minutes after posting them, newest change first. "Seen" takes the changes up to `position` off my list |
| `POST /channels/{id}/messages` `{body,rootId,fileIds,priority,ackRequested,persistent,burnSeconds,clientId,broadcast,props}` → `Message` | idempotent on clientId: a retry returns the first message. `props` keeps only `attachments` (bots) and keys that start with `x-`; at most 128 KB |
| `GET /messages/{id}` · `PATCH /messages/{id}` `{body}` · `DELETE /messages/{id}` · `GET /messages/{id}/revisions` (author or channel admin) |
| `GET /messages/{id}/thread?after=<seq>&limit` → `MessagePage & {thread: ThreadSummary}` |
| `PUT\|DELETE /messages/{id}/reactions/{emoji}` · `PUT\|DELETE /messages/{id}/pin` · `POST /messages/{id}/ack` · `POST /messages/{id}/reveal` → `Message` with body |
| `POST /messages/{id}/forward` `{channelId, comment}` · `PUT\|DELETE /messages/{id}/saved` `{remindAt, ifNoReply?}` | With `ifNoReply: true`, a new thread reply from someone else before a future `remindAt` cancels the reminder and keeps the bookmark. On top-level one-to-one DMs, a new inline message from the recipient also counts. |
| `GET /channels/{id}/pins` → items `Message` · `GET /saved?followUps=true&cursor` → items `Saved` | Omit `followUps` for all saved messages. Set it to `true` to return only pending conditional reminders (`ifNoReply: true`). |
| `GET /threads?filter=unread\|all&cursor` → items `ThreadSummary` · `PUT /messages/{id}/follow` `{following}` · `POST /messages/{id}/thread/read` `{seq}` |
| `POST /messages/{id}/read` | from the message id alone, as a notification's "Mark read" does: reads the channel up to it, or the thread if it is a reply only in the thread. Never moves a read position back; leaves an owed acknowledgement owed. Emits what reading in the app emits |
| `GET /catch-up` → `CatchUp` · `POST /catch-up/done` `{messageIds}` or `{all:true}`; `{messageIds, undo:true}` puts back what the call that cleared them cleared |
| `PUT /drafts` `{channelId,rootId,body,props}` (empty body deletes; syncs to my other devices) |
| `GET /scheduled` · `POST /scheduled` `{channelId,rootId,body,fileIds,priority,sendAt}` · `PATCH /scheduled/{id}` · `DELETE /scheduled/{id}` · `POST /scheduled/{id}/send` |
| `GET /search?q&teamId&cursor` → `SearchResult` | operators: `from:user` `in:channel` `before:2026-01-31` `after:` `on:` `has:file\|link\|pin\|reaction` `is:thread\|saved\|unread\|decision\|answer\|answered` `"exact phrase"` `-word`; partial words match |

| `POST /messages/move` `{messageIds,channelId,rootId,together,note}` → `{moved,channelId,messageId,rootId}` | moves up to 200 messages of one channel; replies come along with their first message. `channelId` empty: the same channel. `rootId`: the conversation to join. `together`: several top-level messages become one conversation. `note`: leave a line where they were. You can move what you wrote, and conversations you started between public channels of one team; a channel admin can move the rest. You must be able to post at the other end. Messages of an alert, run, upgrade or call, and burn-on-read messages, stay where they are |
| `PUT\|DELETE /messages/{id}/mark` `{kind:'decision'\|'answer',ended}` → `Message` · `GET /channels/{id}/marks?kind&cursor` → items `Marked` | a decision is any message; an answer is a reply, one per question. `ended: true` says a decision no longer stands |

Catching up. One number line holds messages and changes: every change to a message takes the next number, as a new message does. So one number, a position, says how far you are.
- Ask `/changes` without `after` to get the position to start from, then read the channel, then ask with `after=<next>` each time. `next` is always set, also when nothing happened. `more: true` means ask again now.
- Each message comes at most once per reply, as it is now, at its latest change. `what` says what happened to it since `after`: `new`, `edited`, `deleted`, `reactions`, `marked`, `arrived` (moved here), `left` (moved away or erased; `message` is null).
- An edit to message 78 after you read to 100 comes at 101 or later, with the id of message 78.
- `edited` is also what the server changes in a message, such as who has an alert. A deleted message comes without its text and with `deletedAt`. Messages moved in one step have no order among them, so a reply can come before its question.
- Not listed: pins, acknowledgements, link previews, and the reply counters of a question. A new reply comes with its `rootId`; count from those.
- With `more: true` a page ends in the middle. A message that is new in one page and changed later comes again at its later position.
- Positions are kept for 90 days. An older one, or one this server never gave out, is answered with `410` and code `resync`, and `fields.next` holds the position to go on from: note it, read the channel again, then continue. It is never answered with an empty list.

A `MessagePage` of a channel also carries `newReplies` (root id → how many replies of others I have not read, at most 100, and the first of them; for a thread I do not follow, those after my place in the channel) and `answers` (question id → the answer's author and first line, when the answer is not in the page itself). `MyChannel.edited` and the channels in `CatchUp` count what `/edits` would list, at most 20. An edit counts only if I had read the message before it: what I read later, I read as it was then. When an entry of Catch up already stands for a channel, that channel is listed only if it has edits, with `unread` 0 and no `latest`.

Props the server sets: `mark` `{kind,by,at,ended?}` · `answered` (on the question, the id of the answer) · `moved` `{by,at,channelId?,rootId?}` (where it was; no `channelId` when that channel is private) · `alert` (an `AlertState`)

## Files (files)
| | |
|---|---|
| `POST /files?channelId=` multipart `file` → `FileInfo` (streams; sniffs type; thumbnails images; `Server-Timing` says how long the server waited for the bytes, `receive`, and how long it worked itself: `store`, `preview`, `total`) · `GET /files/{id}` (Range; attachment disposition except safe images, video, audio, PDF) · `GET /files/{id}/thumb` |
| `GET /users/{id}/avatar?v=` · `GET /emoji` · `POST /emoji` multipart `name`,`file` · `GET /emoji/{name}` · `DELETE /emoji/{name}` |

## Work (work)
| | |
|---|---|
| `GET /me/work` → `MyWork` | open run tasks and board cards assigned to me, in one call. Upgrade steps are in `/catch-up`, Jira issues in `/jira/issues` |
| `GET /jira/status` → `JiraStatus` · `PUT /jira/account` `{token}` (verified against Jira before saving) · `DELETE /jira/account` |
| `GET /jira/issues?jql=&q=&limit` → items `JiraIssue` · `GET /jira/issues/{key}` → `JiraIssueDetail` · `GET /jira/cards?keys=A-1,B-2` → items `JiraIssue` (cache first; used by message cards) |
| `POST /jira/issues` `{project,type,summary,description,fields,messageId,linkThread}` · `PATCH /jira/issues/{key}` `{summary,description,assignee,priority,labels,dueDate}` |
| `POST /jira/issues/{key}/transition` `{id,fields,comment}` · `POST /jira/issues/{key}/comments` `{body}` · `POST /jira/issues/{key}/attach-thread` `{messageId}` (posts the thread as a comment) |
| `GET /jira/projects` items `{key,name}` · `GET /jira/projects/{key}/types` items `{id,name,icon,fields:JiraField[]}` · `GET /jira/users?q&project` items `{username,displayName}` · `GET /jira/filters` items `{id,name,jql}` |
| `GET /channels/{id}/jira/subscriptions` · `POST` · `DELETE /jira/subscriptions/{id}` · `POST /hooks/jira?secret=` (public, machine; root path, not under /api/v1) |
| `GET /teams/{id}/boards` · `POST /teams/{id}/boards` · `GET /boards/{id}` → `{board,cards}` · `PATCH` · `DELETE` (archives) |
| `POST /boards/{id}/cards` · `PATCH /cards/{id}` `{…,version}` (409 if stale) · `POST /cards/{id}/move` `{columnId,position}` (on a Jira board this runs the matching transition) · `DELETE /cards/{id}` |
| `GET /teams/{id}/playbooks` · `POST` · `GET\|PUT\|DELETE /playbooks/{id}` · `POST /playbooks/{id}/runs` `{name,summary,ownerId}` → `RunDetail` |
| `GET /teams/{id}/runs?status` · `GET /runs/{id}` · `PATCH /runs/{id}` `{name,summary,ownerId,severity,retrospective,updateEveryMinutes}` · `POST /runs/{id}/updates` `{text,nextInMinutes}` · `POST /runs/{id}/finish` · `/restore` |
| `POST /runs/{id}/tasks` · `PATCH /run-tasks/{id}` `{title,description,assigneeId,dueAt,state,position,checklist}` · `DELETE /run-tasks/{id}` · `POST /channels/{id}/checklist` (a run without a playbook) · `POST /runs/{id}/timeline` `{messageId}` or `{text}` |
| `GET /teams/{id}/upgrades?ended=true` → `UpgradeBoard` · `POST /teams/{id}/upgrades` `{app,fromVersion,versions,ticket,text}` → `Upgrade` (409 if that target is tracked) · `GET /upgrades/{id}` → `Upgrade` with `events` |
| `POST /upgrades/{id}/events` `{action,step,text,ticket,from,to,versions}` → `Upgrade` | `action`: done, undo, lift, blocked, unblocked, ticket (`step` empty, or `ticket:<stage>`), path, finish, cancel, reopen. `finish` and `cancel` answer 409 while the upgrade's own pause is on: `lift` it first. With `done`, `run` takes up a finished run's offer and is refused (409) unless that offer stands |
| `POST /upgrades/{id}/runs` `{step,name,summary}` → `RunDetail` | starts the playbook of the step's stage, owned by the caller; `name` may be empty. If the step has a run under way, that run is returned (409 naming its owner if the caller cannot read it). Each upgrade step in a reply carries `playbook`, `run` and `offer` (`start`, `confirm` or empty); `RunDetail.upgrade` says which step a run is for. An upgrade item in Catch up also carries `stepId`, `offer` (`start`, `running`, `confirm` or empty), `runId` and `openTasks` |
| `PUT /teams/{id}/upgrade-flow` → `UpgradeFlow` (team admin; 409 if `version` is stale) · `PUT /teams/{id}/running` `{items:[{environment,app,version\|versions,digest\|digests,state}]}` (bot or team admin). `digest` and `state` may be left out |
| `GET /teams/{id}/running?owner=<id>\|me\|none&state=&q=` → `RunningList` · `PATCH /teams/{id}/running` `{environment,app,ownerId,decisionId}` → `RunningVersion` · `GET /teams/{id}/running/history?environment&app&cursor` → items `RunningEvent` · `DELETE /teams/{id}/running?environment=&app=` (team admin or bot; 404 if there is no such entry; its history goes too, and a later report starts it as new) | what runs where: version, image digest, state, since when it is healthy, who looks after it, and the decision behind it. Any member who is not a guest can set the owner and the decision; `decisionId` is a message marked as a decision that the caller can read |
| `POST /teams/{id}/pauses` `{stageId,text,from,to}` · `PATCH /pauses/{id}` `{from,to}` · `POST /pauses/{id}/lift` |

## Collaborate (collab)
| | |
|---|---|
| `GET /channels/{id}/pages` · `POST /channels/{id}/pages` `{title,parentId,template}` · `GET /pages/{id}` · `PATCH /pages/{id}` `{title,emoji,parentId,position}` · `DELETE /pages/{id}` |
| `GET /pages/{id}/state` → `{updates: base64[], lastId}` Yjs updates · `POST /pages/{id}/updates` `{update: base64, text, title}` · `POST /pages/{id}/compact` `{state: base64, upTo}` · `GET /pages/{id}/versions` · `POST /pages/{id}/versions` · `GET /pages/{id}/versions/{vid}` → `{state,text}` |
| `GET /channels/{id}/call` · `POST /channels/{id}/call` (start or join) → `CallJoin` · `POST /calls/{id}/leave` · `PATCH /calls/{id}/me` `{muted,sharing,handRaised}` |

Pages. The server stores and relays Yjs updates and never reads them.
- `POST /channels/{id}/pages`: `template` is `blank` (default), `meeting`, `runbook`, `incident-review` or `decision`. The reply is `Page` with `initialText` (Markdown) for the client to insert into the new document.
- `POST /pages/{id}/updates` `{update, text?, title?, connId?}` → `{id}`. `update` is at most 512 KB. `text` is the plain text kept for search. `connId` is echoed in `page.update` so the sender can skip its own.
- `page.update` omits `update` when it is over 32 KB: fetch `GET /pages/{id}/state?after=<last id you applied>`. `?after=` returns only newer updates.
- `POST /pages/{id}/compact` `{state, upTo}`: `state` (at most 2.9 MB) must include every update up to `upTo`, so take `upTo` from the `lastId` of a `/state` reply you have applied. `409` means someone else compacted: load the state again.
- `GET /pages/{id}/versions/{vid}` → `{updates: base64[], state, text}`. Apply `updates` in order to an empty document. `state` is set only when there is exactly one. An automatic version holds the page as it was before the write that made it.
- `canEdit` inside `page.changed` covers only what every member may do. Keep the value from your own `GET`.
- Edit: anyone who can post in the channel. Delete archives the page and moves its subpages up one level.
- Live events reach channel members only. A non-member reading a page in a public channel sees it as it was when loaded.

Calls.
- `GET /channels/{id}/call` → `Call`, or `204` when there is no live call. `PATCH /calls/{id}/me` and leave → `204`.
- Starting needs post rights; joining needs membership. `409` means the call is full.
- After joining, send `call.alive` at once and then every 15 s. It records your socket as `participants[].connId`; until then nobody can signal you, and you cannot signal. Send it again after a reconnect. Silent for 45 s means removed.
- `call.signal` is delivered only between current participants, to the one socket named. `data` may be up to 200 KB. It is not replayed: restart ICE if an answer never arrives.
- A new call in a DM or group message sends `call.ringing` `{callId, channelId, userId}` to the others.
- The call message has `props.callId`, then `props.endedAt` and `props.durationSeconds` when the call ends.
- TURN uses coturn's `use-auth-secret` with `static-auth-secret` equal to `IDATEN_CALLS_TURN_SECRET`. Passwords are HMAC-SHA1, which is all current coturn verifies. `IDATEN_CALLS_TURN_DIGEST=sha256` is for a TURN server that accepts HMAC-SHA256. Under `GODEBUG=fips140=only` SHA-1 is refused, so no TURN credentials are issued with the default digest (an error is logged).



## Integrations (integrations, notify)
| | |
|---|---|
| `POST /hooks/{id}` | root path; Mattermost/Slack-compatible payload (`text,channel,username,icon_url,attachments,props,priority`), JSON or form `payload=` |
| `GET\|POST /teams/{id}/webhooks/incoming` · `PATCH\|DELETE /webhooks/incoming/{id}` · same for `/outgoing` · `POST /webhooks/outgoing/{id}/test` |
| `GET /teams/{id}/commands` · `POST` · `DELETE /commands/{id}` · `POST /channels/{id}/commands` `{text,rootId}` → `{ephemeral?: string, message?: Message, open?: string}` |
| `GET /bots` · `POST /bots` `{username,displayName}` · `PATCH /bots/{id}` · `POST /bots/{id}/tokens` · `DELETE /bots/{id}/tokens/{tid}` |
| `POST /ai/summarize` `{channelId,sinceSeq}` or `{rootId}` → `{text, messageIds}` · `POST /ai/rewrite` `{text,instruction}` · `POST /ai/ask` `{question,channelId}` → `{text, sources: ID[]}` (only what the caller can read) |
| `PUT /messages/{id}/alert/owner` `{userId, expect}` → `AlertState` | take (`userId` = me), hand over, or let go (`userId` null). `expect` is who the caller believes has it (null: nobody); a mismatch is 409 naming the owner, with `fields.owner`. Needs posting rights in the channel; not guests |
| `GET /messages/{id}/alert` → `AlertHistory` · `GET /channels/{id}/alerts?state=open\|taken\|resolved` → `AlertList` | `open` is firing with no owner. `firing` and `unowned` count the whole channel; items are the newest 50 |
| `GET /channels/{id}/shift` → `{at,alerts,changes,decisions,work,names,limited}` | One read-only snapshot for Incident replay and Shift handover. Requires channel read access. Includes up to 100 firing and 100 resolved alerts, their latest 500 ownership changes, 100 recent channel decisions and 100 open run tasks and local board cards combined. Cards also require membership of the board’s team. `limited` flags truncation. No draft or copy is sent to the server. |
| `GET\|PUT\|DELETE /channels/{id}/rota` → `RotaView` (`PUT` takes a `Rota`) · `POST /channels/{id}/rota/swaps` `{userId,startsAt,endsAt}` · `DELETE /channels/{id}/rota/swaps/{swapId}` | changes need channel management; audited |
| `POST /push` `{endpoint,keys:{p256dh,auth}}` · `DELETE /push` `{endpoint}` · `POST /push/test` · `GET /notifications/log` items `{at,kind,messageId,outcome}` — tells a person why they were or were not notified |

## Admin (admin) — permission in brackets
| | |
|---|---|
| `GET /admin/overview` → `SystemOverview` [settings.read] · `GET\|PUT /admin/settings` → `AdminSettings` [settings.read / settings.manage] |
| `GET /admin/users?q&filter=active\|deactivated\|guests\|admins&cursor` → items `AdminUser` [users.read] · `PATCH /admin/users/{id}` `{roles,isGuest,deactivated,attributes}` [users.manage; only system_admin may grant roles] · `POST /admin/users/{id}/sign-out` |
| `GET\|POST /admin/roles`, `PUT\|DELETE /admin/roles/{name}` [roles.manage] · `GET /admin/permissions` items `{key,label}` |
| `GET\|POST /admin/groups`, `PATCH\|DELETE /admin/groups/{id}`, `PUT /admin/groups/{id}/members` `{userIds}`, `GET\|POST /admin/groups/{id}/links`, `DELETE /admin/group-links/{id}` [groups.manage] |
| `GET /admin/teams` [teams.manage] · `GET /admin/channels?q&cursor` [teams.manage or compliance.manage] |
| `GET /admin/audit?q&actor&action&outcome&from&to&cursor` → `AuditEntry` [audit.read] · `GET /admin/audit/export?format=csv\|jsonl` |
| `GET\|POST /admin/legal-holds`, `POST /admin/legal-holds/{id}/release` · `GET\|POST /admin/exports`, `GET /admin/exports/{id}/download` · `GET /admin/review/channels/{id}/messages` (audited each time) · `POST /admin/spillage/{messageId}/remove` [compliance.manage] |
| `GET\|POST /admin/terms` [settings.manage] · `GET /admin/retention/preview` → `{messages,files,held}` [compliance.manage] |

## Socket
`GET /api/v1/ws?since=<eventId>`. Frames are `{"id": 123, "t": "message.new", "d": {...}}`. Keep the highest `id`; reconnect with `since=` and missed events are replayed. First frame is `hello` `{lastId, resumed, connId, pod}`; when `resumed` is false, refetch `/bootstrap`. `refetch` means the same. `drain` `{delayMs}`: the server is restarting, reconnect after that delay (no user-visible warning needed).

Client → server: `ping` · `active` `true|false` · `view` `{channelId}` · `typing` `{channelId, rootId}` · `call.signal` `{callId, to: connId, data}` · `call.alive` `{callId}` · `page.awareness` `{pageId, data: base64}`

Durable events (type → data):
`message.new` `{message, mentions: ID[], user: User}` · `message.updated` `{message}` · `message.deleted` `{id, channelId, rootId}` · `reaction.changed` `{messageId, channelId, reactions}` · `message.acked` `{messageId, channelId, acks}` · `thread.updated` `{rootId, channelId, replyCount, lastReplyAt, repliers}`
`channel.created|updated|archived` `{channel: Channel}` · `channel.member_added|member_removed` `{channelId, userId}` · `membership.changed` `{channelId?, teamId?, joined}` (to me; refetch that channel or team) · `team.updated` `{team}` · `team.member_added|member_removed`
To me only: `channel.read` `{channelId, seq, unread, mentionCount, edited?}` (`edited` only after `/edits/seen`) · `thread.read` `{rootId, seq}` · `mention` `{messageId, channelId, reason}` · `catchup.changed` `{}` · `draft.changed` `{draft}` · `sections.changed` `{teamId}` · `prefs.changed` `{prefs}` · `saved.changed` `{messageId, saved}` · `reminder` `{message, channel}` · `session.revoked` `{sessionId}`
`user.updated` `{user}` · `settings.changed` `{key}` · `emoji.changed` `{}` · `bookmarks.changed` `{channelId}` · `rota.changed` `{channelId}` · `running.changed` `{teamId, environment, app}` (refetch)
`messages.moved` `{channelId, messageIds, toChannelId, rootId, oldRootIds}`: read the affected conversations again. Where they came from, `toChannelId` is null if that channel is not public; where they went, `channelId` is null
`jira.updated` `{issue}` to channels linked to the issue · `board.changed` `{boardId}` · `card.changed` `{card}` / `card.deleted` `{id, boardId}` · `upgrade.changed` `{teamId, upgradeId}` (refetch) · `run.updated` `{run: Run}` · `run.task` `{runId, task}` 
`page.changed` `{page}` · `page.deleted` `{id, channelId}` · `page.update` `{pageId, id, update?: base64, connId}` · `call.updated` `{call}`
To me only, when a DM or group call starts: `call.ringing` `{callId, channelId, userId}`

Ephemeral (no id, not replayed): `receipts` `{channelId, rootId, reads}` (`reads`: people and how far they have read) · `typing` `{channelId, rootId, userId}` · `presence` `{userId, presence}` · `call.signal` `{callId, from: connId, fromUser, data}` · `page.awareness` `{pageId, connId, userId, data}` · `pong`
