# Security

This page describes what Idaten protects, how, and where the protection ends. It is written for the people who review and run it. It makes no claim of compliance or accreditation.

## Trust boundaries

| Boundary | What crosses it | What Idaten assumes |
|---|---|---|
| Browser or API client → ingress → pod | Everything people do | Nothing in a request is trusted. TLS ends at the ingress or mesh: the pod itself speaks plain HTTP. |
| Pod → PostgreSQL | All state | The database is trusted. Whoever can read it can read every message. |
| Pod → object storage or shared volume | Attachments, exports | The store is trusted with their content. |
| Pod → Keycloak | Sign-in, session checks | The configured issuer is trusted for identity, groups, roles and attributes. Tokens are verified against its published keys. |
| Pod → Jira, AI service, SMTP, S3 | Requests an operator configured | The endpoint is trusted. Its answers are parsed as untrusted data and limited in size. |
| Pod → webhook and command URLs, push services | Requests to addresses that people typed | Untrusted. See "Outbound requests". |
| Webhook sender → `/hooks/…` | Alerts, notifications | The secret in the address is the only credential. |
| Operations port (`IDATEN_OPS_LISTEN`) | Health and metrics | It has no authentication. Never route it outside the cluster. |

All pods are equal and share one database. A person who controls one pod controls the server.

## How access is decided

Every rule is in `internal/core/access.go`, and every route that names a channel, or something inside one, calls it.

1. **Private channels, direct and group messages:** members only. A system admin who is not a member gets "not found", like everyone else.
2. **Public channels:** any member of the team who is not a guest may read. Posting requires joining.
3. **Access rules:** a channel may require attributes that come from Keycloak claims, such as a clearance. The rule applies on top of 1 and 2, and is evaluated on every request. When a rule or a person's attributes change, people who no longer match are removed and their sockets stop receiving the channel.
4. **Guests** see only the channels they were added to and only the people in them. This holds for user search, live updates, slash commands and team lists.
5. **Boards, runs, pages, calls, bookmarks and files** follow their channel. A board without a channel belongs to the whole team, except guests.
6. **Jira:** an issue is shown to a person only after their own Jira token has fetched it. People without a linked account see cards through the service token, if the operator set one. Give that token only what everyone may see. When someone who can see an issue links it in a channel, updates to that issue go to the whole channel.
7. **System permissions** (`roles`) open the admin routes. Compliance staff read other people's messages only through review and export, which need `messages.read_any` and are audited.

8. **A shared channel** is open to the teams it is shared with, by the same rules: a public one can be read by their members who are not guests, a private one only by the people added to it. Sharing takes an admin of the channel who is also in the other team. Admins of the other team get no power over the channel, except to end the sharing. When sharing ends, people who had the channel only through that team are removed.
9. **Moving messages** takes the right to change them where they are and to post where they go. A channel admin can move anyone's; everyone else, what they wrote and conversations they started, the latter only between public channels of one team. Nothing leaves a marked or restricted channel for one with a different marking or rule. A move is audited, a legal hold and an export of the old channel still cover the message, and a line left behind names the new channel only if it is public.

A refusal does not say whether the thing exists. Socket events are filtered on the server by current membership, both live and when a client resumes.

Adding people to a private channel, or a guest to any channel, takes a channel or team admin. Group links to roles take a system admin, and links to private channels take an admin of that channel.

## Authentication

- **Keycloak (OpenID Connect):** authorization code with PKCE, state bound to the browser, and a nonce. Accounts are keyed on issuer and subject, never on email. The session is checked again with the refresh token every `IDATEN_OIDC_REVALIDATE_EVERY`; when Keycloak refuses it, the session and its sockets end. Back-channel logout is supported.
- **When Keycloak is unreachable,** existing sessions continue until `IDATEN_SESSION_TTL`.
- **Sessions:** a random cookie, `HttpOnly`, `SameSite=Lax`, and `Secure` with the `__Host-` prefix when the public URL is https. Only its SHA-256 is stored.
- **Personal access tokens** act with all the rights of their owner. Only the hash is stored, and a token cannot create another. A Keycloak user's tokens stop working when Keycloak has not vouched for the person, by a sign-in or a session check, within `IDATEN_TOKEN_REQUIRES_LOGIN_WITHIN`. The answer is a 401 with code `sign_in_required`; signing in makes them work again. Local accounts are exempt.
- **Bots** are exempt from that rule, but stop when their owner is deactivated.
- **Local accounts** exist for emergencies and are off by default. Passwords are PBKDF2-SHA256 with 600,000 rounds and at least 15 characters. Repeated wrong passwords lock the name for up to 15 minutes, which also means that anyone who can reach the sign-in page can keep a known local name locked.
- **MFA, password policy and smart cards** are Keycloak's job.

Deactivating an account ends its sessions, sockets and personal tokens, and switches off its bots. Disabling a person in Keycloak ends their session at the next check. Their tokens keep working until the limit above, so deactivate them in Idaten too when it matters.

## Data in transit and at rest

- The pod serves HTTP. Use TLS at the ingress, and a mesh or encrypted pod network if traffic inside the cluster must be encrypted.
- Outbound TLS is 1.2 or later with the system roots plus the CA files you configure. SMTP uses STARTTLS by default and does not fall back to clear text. For PostgreSQL, set `sslmode=verify-full` in the URL.
- AES-256-GCM with `IDATEN_ENCRYPTION_KEY` seals Keycloak refresh tokens, Jira tokens and webhook secrets in the database.
- Messages, pages, the audit log, attachments, exports and the ID token of a session are **not** encrypted by Idaten. Encrypt the database volume and the bucket.
- Incoming webhook addresses are stored readable, because the address is shown again to admins. Treat the table as secret.
- Built with `GOFIPS140=v1.0.0` the server uses the Go Cryptographic Module in FIPS 140-3 mode. Two exceptions depend on others: TURN credentials for coturn use HMAC-SHA1 unless `IDATEN_CALLS_TURN_DIGEST=sha256`, and browser push uses a key agreement that `GODEBUG=fips140=only` refuses.

## Outbound requests

Webhooks, slash commands and push go out through a client that checks the address at the moment it connects. Private, loopback, link-local and similar addresses are refused, in IPv4 and IPv6, after redirects and whatever DNS answered. Environment proxies are not used. Hosts in `IDATEN_ALLOWED_INTERNAL_HOSTS` skip the check, and **any team admin** can then call them and read the answer, so list as few as possible. Only admins create teams by default. If you open team creation to members, whoever creates a team becomes its admin and gains this ability.

Sites that use public ranges internally must list them in `IDATEN_BLOCKED_NETWORKS`; Idaten cannot know them. A Kubernetes network policy is the second line of defence.

## What is logged

Audit entries go to the `audit_log` table and to standard output as JSON (`msg=audit`). They cover sign-ins and failures, sessions, tokens, account, role and group changes, teams and membership, channel settings and access rules, webhooks, commands and bots (with the target host, not the address), Jira links and changes, runs and playbooks, message deletion by others, forwards out of private channels, exports, reviews, legal holds, retention, spillage removal, settings, terms, and refused permissions.

Not audited: reading a channel one may read, downloading attachments, editing or deleting one's own message (the earlier text is kept in the revision history), page edits (kept as versions), pins, and each use of an access token.

Message text and secrets are not written to the audit log or the server log.

**Tampering.** The database refuses to change or truncate audit entries, and lets only the retention job delete them, never within the last 89 days. The server's own database role owns the table, so someone with that role could remove the guard or add false entries. Two measures close this:

1. Ship standard output to your SIEM as it is written. This is the copy to rely on.
2. Run migrations with an owner role (`database.migrationUriKey` in the chart), and give the server a role with only `SELECT, INSERT, DELETE` on `audit_log`.

If writing an audit entry fails, the action still completes. The failure is logged and counted in `idaten_audit_failures_total`; alert on it.

## Hardening settings

| Setting | Default | Advice |
|---|---|---|
| `IDATEN_TOKEN_REQUIRES_LOGIN_WITHIN` | `720h` | Shorten it for sensitive systems. `0` turns the rule off. |
| `IDATEN_SESSION_TTL`, `IDATEN_SESSION_IDLE` | `12h`, off | Set the idle limit your policy asks for. |
| `IDATEN_OIDC_REVALIDATE_EVERY` | `5m` | The longest a disabled Keycloak user keeps a session. |
| `IDATEN_OIDC_REQUIRED_GROUPS` | none | Limit who may sign in at all. |
| `IDATEN_LOCAL_LOGIN` | `false` | Turn on only while you need it. |
| `IDATEN_TRUSTED_PROXIES` | none | List only your ingress. Its `X-Forwarded-For` decides the address in the audit log and in rate limits. |
| `IDATEN_ALLOWED_INTERNAL_HOSTS` | none | See "Outbound requests". |
| `IDATEN_BLOCKED_NETWORKS` | none | Public ranges you use internally. |
| `IDATEN_REQUESTS_PER_MINUTE` | `3000` | Per person and pod, over all routes. `0` turns it off. |
| `IDATEN_PUSH_ID_ONLY` | `true` | Keeps names and text out of push messages and emails. |
| `IDATEN_LINK_PREVIEWS`, `IDATEN_AI_BASE_URL` | off | AI sends message text to that service. Marked channels are excluded unless an admin allows them. |
| Site settings: team creation, channel creation | admins, members | A team's creator can set up webhooks and commands for it. |

The chart has a value for the common ones, including `tokenRequiresLoginWithin`, `sessionIdle` and `blockedNetworks`. Set the rest through `extraEnv`.

## How it is checked

- **Every route, every kind of outsider.** `cmd/idaten/intruder_test.go` calls each registered route with the ids of somebody else's private things, as a guest, a teammate, another team's admin, the system admin and nobody at all. Nothing private may come back and nothing may change. A second test names those things inside requests about one's own channel. A new route is covered as soon as it exists.
- **In the pipeline:** race detector and tests on real PostgreSQL, then Trivy on the image; a fixable high or critical finding stops the release.
- **By hand, on 29 December 2026,** against the running server: requests and sockets from other sites, sign-in guessing, hostile file types, names and pictures, script in every text field shown in a real browser, malformed and oversized requests, held-open connections, and webhooks, commands, previews and push aimed at internal addresses. Also govulncheck, staticcheck, gosec, gitleaks and npm audit. The same hands wrote the code and the attacks, so this does not replace an independent penetration test.

## Known limitations

- **No end-to-end encryption.** The server, the database and their administrators can read everything, including direct messages.
- **Disappearing after reading is a courtesy, not a guarantee.** Readers can take screenshots. Unread text stays in the database for up to seven days. Compliance review and exports can read it until it burns, and a legal hold keeps it.
- **Spillage removal covers this server's live data:** the message, its history, files, events, queued notifications and exact quotes. It reports other messages that repeat the text but does not remove them. It does not reach pages, runs, finished exports, Jira issues, emails and push messages already sent, outgoing webhooks already delivered, browsers, database backups and write-ahead logs, or storage versions. Follow your spillage procedure for those.
- **Classification markings are labels.** A channel cannot be marked CONFIDENTIAL or higher than the system's own marking; markings you add yourself are not compared. They block forwarding to a differently marked channel, and AI unless an admin allows it. They do not stop copy and paste, uploads, or a member copying a thread to Jira (the marking goes with it). A channel admin can change the marking; the change is audited.
- **Access rules are set by channel admins,** who can also loosen or remove them. The change is audited.
- **Attachments are stored as uploaded.** They keep EXIF data such as location, and are not scanned for malware. Thumbnails and avatars are re-encoded and do not keep it. Files are served so that a browser does not run them, but a downloaded file is as dangerous as its content.
- **Terms of service** are shown and enforced by the web interface. The API does not refuse people who have not accepted.
- **A webhook outlives its creator** in its own channel. Review webhooks when someone leaves.
- **The Jira webhook secret** may be sent in the address, which proxies tend to log. Prefer the `X-Hub-Signature` header where your Jira version supports it.
- **Read receipts** are off until a channel admin turns them on, and an admin can forbid them for the server. Turning them on is announced in the channel, and earlier messages are not covered. They show who has read a message, never when, and there is no per-person opt out: people who do not want them should be asked before they are turned on.
- **Calls** connect browsers directly, so participants see each other's network addresses. Media is encrypted between browsers.
- **Rate limits are per pod,** and there is no storage quota per person. Watch storage growth.
- **One slow webhook receiver** delays other outgoing deliveries by up to ten seconds each.
- **Someone disabled only in Keycloak** can still be sent email and push notifications until they are deactivated in Idaten.

## Control families

Features that support controls in NIST SP 800-53. Whether a control is met depends on your configuration, procedures and assessor.

| Family | Supports |
|---|---|
| AC, access control | Roles, membership, attribute rules, guests, group sync, session limits, lockout for local accounts, banner and terms |
| AU, audit and accountability | Audit log, search and export, standard-output copy for a SIEM, append-only guard, retention floor, legal hold |
| CM, configuration management | Settings in the environment or audited admin settings, migrations in the image, no runtime plugins |
| CP, contingency planning | Stateless pods, database and bucket backup, resume after failover |
| IA, identification and authentication | Keycloak sign-in, session revalidation, back-channel logout, token expiry and sign-in rule |
| IR, incident response | Spillage removal, sign-out everywhere, review and export of messages |
| MP, media protection | Classification markings, retention and purge of content and files |
| SC, system and communications protection | FIPS module, sealed secrets, outbound address checks, content security policy, request limits |
| SI, system and information integrity | Input validation, signed webhooks, content-type checks on files, health and failure metrics |
