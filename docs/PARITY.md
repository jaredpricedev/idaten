# Muster and Mattermost Enterprise, feature by feature

The list on the left follows Mattermost's public plan comparison (mattermost.com/pricing and docs.mattermost.com/product-overview, read 28 December 2026). "Yes" means built and exercised in this repository's tests or against a running server. "Partly" and "No" say exactly what is missing.

## Messaging and collaboration

| Mattermost | Muster | Notes |
|---|---|---|
| Channels, direct and group messages, threads, thread inbox | Yes | |
| File sharing, previews, Markdown, code highlighting, emoji, custom emoji | Yes | |
| Unlimited message history | Yes | There is no limit to lift |
| Message priority, acknowledgement, persistent notifications | Yes | |
| Scheduled messages, reminders, drafts on every device, saved messages | Yes | |
| Channel categories, bookmarks, read-only announcement channels | Yes | |
| Custom user groups, guest accounts | Yes | |
| System banner | Yes | |
| Burn-on-read | Yes | |
| Search beyond 3 million posts | Partly | PostgreSQL full-text and partial-word search, no Elasticsearch to run. Tested at 300,000 messages, not at millions. |
| Playbooks, checklists, retrospectives | Yes | No analytics dashboard beyond run status and overdue counts |
| Upgrade paths | Not in Mattermost | Modelled on QUIRK. Tracks only: approves, pauses and deploys nothing. [How it works](UPGRADES.md) |
| Boards | Yes | Kanban only, plus boards driven by Jira. No calendar or table view. |
| Pages co-edited live | Yes | Beyond Mattermost: pages live in the channel, with history |
| Voice, screen share, camera | Partly | Direct connections between browsers, up to 8 people. No media server, no recording, no transcription. |
| 20+ interface languages | No | English only |
| Custom branding | Partly | Site name, banner and markings. No logo upload. |

## Added here

Things people asked for in chat tools, built from the request and not from another product's version.

| | |
|---|---|
| Move or split messages | Pick messages, then another channel or a conversation in this one. Replies, files and reactions come along, old links keep working, and a legal hold still covers them where they were |
| Decisions and answers | Mark the message that settled something. The channel lists its decisions, including ones that no longer stand; a question shows that it was answered, and by which reply. Search has `is:decision` and `is:answered` |
| [Ownership of alerts](images/alerts.png) | One person takes an alert from Alertmanager, Grafana or Flux, hands it over or lets it go. A rota with swaps says who hears about it first |
| Playbooks in upgrade steps | A stage names its playbook. Muster offers to start it when the upgrade gets there, and to mark the step when the run is done |
| "Mark read" on a notification | Without opening the app. Also "Acknowledge" where one was asked for |
| A channel shared by several teams | One channel in more than one team's list, run by the team that made it |
| Read receipts | Per channel, off until an admin of the channel turns them on, and announced when they do |

## Clients

| Mattermost | Muster | Notes |
|---|---|---|
| Web | Yes | |
| Desktop app (Windows, macOS, Linux) | Partly | Installs from the browser as an app. No separate desktop package. |
| iOS and Android apps | **No** | The web interface fits a phone and can be added to the home screen. There is no native app, so no MDM/AppConfig, biometrics, jailbreak detection or screenshot blocking. |
| Mobile push | Partly | Browser push, which needs a route to Google's, Mozilla's or Apple's push service. Not available in an air gap; email is. |

## Identity and access

| Mattermost | Muster | Notes |
|---|---|---|
| OpenID Connect single sign-on | Yes | Keycloak, tested end to end. Back-channel logout closes open sessions on every pod. |
| SAML, AD/LDAP | Through Keycloak | Federate FreeIPA, AD or SAML in Keycloak. Muster speaks only OIDC. |
| MFA | Through Keycloak | |
| LDAP group sync to teams and channels | Yes | From Keycloak's groups claim, including roles |
| Role-based access, delegated administration | Yes | |
| Attribute-based channel access | Yes | Rules on Keycloak claims. No CEL language, no device or network attributes. |

## Compliance and security

| Mattermost | Muster | Notes |
|---|---|---|
| Audit log with export | Yes | Also written to standard output for a SIEM |
| Retention by server, team and channel | Yes | |
| Legal hold | Yes | |
| Compliance export | Partly | JSONL, CSV and EML with checksums. No Global Relay or Actiance formats. |
| Channel export, terms of service | Yes | |
| Classification banners and channel markings | Yes | DoD and TLP presets |
| Data spillage removal | Yes | Cannot reach copies already emailed, pushed, sent to Jira or backed up |
| FIPS 140-3 | Yes | Built with the validated Go Cryptographic Module v1.0.0 |
| STIG-hardened image | Partly | The Dockerfile targets UBI 9 micro, non-root, read-only. No STIG assessment has been done. |
| Program masking, smart markings, externally managed encryption | No | |

## Integrations

| Mattermost | Muster | Notes |
|---|---|---|
| Incoming webhooks | Yes | Same payload; change only the URL. Also takes raw Alertmanager, Grafana and Flux events and updates the original alert when it resolves. |
| Outgoing webhooks, slash commands, bots, tokens | Yes | |
| Jira | Yes, and more | Live cards, full issue panel, create from a thread, transitions with required fields, bulk changes, boards. Each person acts with their own Jira permissions. |
| REST API | Yes | Its own API. Mattermost API clients and `mmctl` will not work against it. |
| Plugins and marketplace | **No** | |
| AI: summaries, rewrite, ask | Yes | Any OpenAI-compatible endpoint, off by default. No agent builder, no MCP. |
| Shared channels between servers, Teams and Matrix bridges | No | |
| Automatic channel translation | No | |

## Operations

| Mattermost | Muster | Notes |
|---|---|---|
| High availability, horizontal scaling | Yes | Every pod is equal; no license, no gossip ports. Measured to 1,500 connected clients, not the 50,000 Mattermost lists. |
| Kubernetes | Yes | One Deployment and a Helm chart. No operator to run. |
| Metrics, health checks, dashboard | Yes | |
| Import from Mattermost | Yes | From the bulk export. See `MIGRATING.md`. Its fields were checked against an export from a real Mattermost 11.11. |
| Vendor support | **No** | You would own this code |

## What people complain about in Mattermost, and what was done

Drawn from G2, Capterra, TrustRadius and the Mattermost forum, December 2026.

| Complaint | Answer here |
|---|---|
| Missed or unreliable notifications | Notifications go through a queue with retries that survives a pod restart. **Settings, Notifications** shows why each one was or was not sent. |
| Search is slow and cluttered; hard to find old messages | Partial words, pod names, IPs and error strings match. Results are grouped, with filters suggested as you type. |
| Dated interface | A new design with one signal color that means "this needs you", light and dark themes, and full keyboard use |
| Things get lost across channels and threads | **Catch up** is one list of everything waiting for you, cleared with the keyboard |
| Disconnects and lost messages | Clients resume from the last event they saw. Messages are sent with a key, so retries never double them. |
| SSO, user limits and history limits behind a license | None of these exist here |
| Weak calling | Calls are built in, for small groups |
| Integrations need trial and error | Copy-paste snippets for Alertmanager, GitLab, Grafana, Flux and Gatus; alerts update in place |
| Lagging, buggy mobile app | **Not solved.** The phone layout is good, but there is no native app. |
