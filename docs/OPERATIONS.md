# Running Muster on Kubernetes

## What runs

One Deployment. Every pod is the same: it serves the interface, the API and the sockets, and takes its share of background work. There is no leader to elect and no sticky session to configure. PostgreSQL holds all state; files go to S3 or a shared volume. There is no Redis, no message broker and no search cluster.

Pods stay in step through an ordered event log in PostgreSQL. Each pod listens for new entries and passes them to its own clients. A client remembers the last entry it saw, so when a pod restarts it reconnects to another one and receives exactly what it missed.

## Before you install

1. A PostgreSQL 16+ database, or CloudNativePG in the cluster (`cnpg.enabled=true` creates one).
2. An S3 bucket. Ceph RGW and MinIO both work through the standard API.
3. A Keycloak client. Import `deploy/keycloak/realm-muster.json` or copy its client into your realm. See `deploy/keycloak/`.
4. A Secret, or a Vault path the Vault Secrets Operator can read:

| Key | Needed | How to make it |
|---|---|---|
| `encryption-key` | yes | `openssl rand -base64 32`. Seals stored tokens. Losing it signs everyone out and unlinks Jira accounts; messages are unaffected. |
| `oidc-client-secret` | yes | From the Keycloak client's Credentials tab |
| `s3-access-key`, `s3-secret-key` | with S3 | From Ceph: `radosgw-admin user create --uid=muster` |
| `jira-service-token` | optional | A Jira personal access token, for cards shown to people who have not linked their account and for polling |
| `jira-webhook-secret` | optional | Any long random string; goes in the Jira webhook URL |
| `vapid-private-key` | optional | `muster vapid` prints a pair; put the public half in `push.vapidPublicKey` |
| `smtp-username`, `smtp-password`, `ai-api-key`, `turn-secret` | optional | |

## Install

```bash
helm upgrade --install muster oci://registry.example.mil/platform/charts/muster \
  --namespace muster --create-namespace -f values.yaml
kubectl -n muster rollout status deploy/muster
```

With Flux, start from `deploy/flux/release.yaml`.

## Behavior worth knowing

**Upgrades.** An init container applies migrations under a lock, then the pod starts. Migrations only add, so old and new pods run side by side. On shutdown a pod stops accepting new sockets, asks its clients to reconnect at staggered times, and exits when they have gone. People do not see a disconnect. A migration file that starts with `-- live` builds its indexes without blocking writes and fills rows in small batches, so on a large database it can take minutes while people keep working on the old pods. If it is interrupted, the next run picks it up again.

**Database pooling.** `LISTEN` does not work through a transaction pooler. If `database.uriKey` points at a PgBouncer or CNPG Pooler, set `database.listenUriKey` to a direct connection. Each pod uses one extra connection for it. Size `max_connections` for `(replicas + 1) × (database.maxConns + 1)`.

**Database failover.** During a CNPG switchover pods report not ready for a few seconds and recover without a restart. Messages typed meanwhile stay in the browser and are sent once the database answers; an idempotency key stops duplicates.

**Keycloak outage.** People who are signed in stay signed in until their session ends. New sign-ins wait for Keycloak.

**Jira outage.** Cards show the last known state and say so. Chat is not slowed.

**Network policy.** With `flavor: cilium`, list every external host in `egressFQDNs`. An in-cluster Keycloak or MinIO on another port needs a rule in `extraEgress`.

**FIPS.** The image is built with `GOFIPS140=v1.0.0`, which links the validated Go Cryptographic Module and turns on FIPS 140-3 mode. `kubectl exec deploy/muster -- muster version` shows the state, as does the admin overview.

**Pod security.** Runs under the `restricted` profile: non-root, read-only root filesystem, no capabilities, no service account token.

## What was measured

On a two-core virtual machine that also ran the database and the load tool, so treat these as a floor. "Before" is the previous version on the same machine and the same data: 300,000 messages, 1,000 people, 220 channels.

Time for the server to answer, median of 200 requests:

| Request | Before | Now | Before, database 2.4 ms away | Now, database 2.4 ms away |
|---|---|---|---|---|
| Open the app | 55 ms | 9 ms | 109 ms | 46 ms |
| Catch up | 41 ms | 8 ms | 86 ms | 28 ms |
| Open a channel | 2.5 ms | 2.0 ms | 28 ms | 16 ms |
| Open a thread | 2.1 ms | 1.8 ms | 47 ms | 25 ms |
| List of threads | 18 ms | 3 ms | 54 ms | 24 ms |
| Browse channels | 8 ms | 3 ms | 29 ms | 14 ms |

Search was not changed: 20 to 75 ms at the median, depending on the words, and up to 200 ms.

Posting, with 1,000 connected clients:

| Rate asked for | Before | Now |
|---|---|---|
| 100 messages/s | 4 ms | 3.5 ms |
| 300 messages/s | 1.2 s, and only 274/s got through | 4.7 ms |
| Most it could take | 274/s | 378/s |
| 100/s, database 2.4 ms away | 4 s, and only 62/s got through | 17 ms |

Reliability, with 1,000 clients and 60 messages/s on two servers. No message was lost, doubled or delivered out of order in any of these:

| Test | Slowest delivery |
|---|---|
| One server killed without warning, then started again; its 500 clients moved to the other | 0.97 s |
| Every database connection cut, twice | 0.55 s |
| The previous version serving on the new database, then replaced | 0.98 s |
| Earlier: 400 clients, three pods in Kubernetes, a rolling update with every database connection cut | 1.3 s |

Attachments: 10,000 messages, each with a file (screenshots, photos, logs, documents, some of 12 MB; 9.8 GB in all), sent 64 at a time as fast as the server would take them, with 500 people connected. A four-processor lab machine that also ran the database, the load tool and another Muster:

| | Previews one at a time | Previews side by side |
|---|---|---|
| Time for all 10,000 | 3 min 56 s | 2 min 10 s |
| Failed, lost, doubled, out of order, damaged | 0 | 0 |
| Upload a picture, median, with 63 others on their way | 2.1 s | 1.2 s |
| Upload a log or document, median | 4 to 9 ms | 5 to 10 ms |
| Post a message, median and slowest 1% | 2.9 ms, 17 ms | 3.3 ms, 130 ms |
| Open a channel meanwhile, median | 2.7 ms | 3.3 ms |
| Most memory the server used | 257 MB | 301 MB |
| Database afterwards | 44 MB | 47 MB |

Every file was then downloaded and compared with what was sent. A preview is drawn while its picture uploads. Previews use at most half of the processors and share 200 MB of memory, so a rush of pictures makes pictures wait, not messages.

People: 46 people talked, searched, edited, deleted and shared files for 40 minutes on the same kind of machine, at a pace that rose and fell. Six of them came in over the internet.

| Messages per second | Post, median and slowest 1% | Arrive, median and slowest 1% | Open a page, median and slowest 1% |
|---|---|---|---|
| 2 | 3.2 ms, 7 ms | 3.9 ms, 8 ms | 2.7 ms, 10 ms |
| 10 | 3.3 ms, 6 ms | 3.9 ms, 8 ms | 3.0 ms, 10 ms |
| 33 | 3.3 ms, 6 ms | 3.9 ms, 8 ms | 4.2 ms, 18 ms |
| 67 | 2.8 ms, 15 ms | 3.4 ms, 16 ms | 3.3 ms, 19 ms |

In all 47,751 messages and 1,686 files (1.4 GB), none lost and none twice. The server used at most 80 MB of memory and a quarter of one processor. A file of 50 MB takes 0.3 s inside the lab; one of 64 MB came in over the internet in 2.5 s. A file over the limit is refused before it is sent.

In the browser, on a processor slowed four times: a first load takes about 1.2 s, a later one 1.0 s, opening a channel 0.2 to 0.3 s, and a key press shows in under 0.03 s.

Repeat it on your own hardware with `test/readbench` (how fast pages open) and `test/loadgen` (posting, delivery, disruptions; `-files -messages 10000` for attachments), or `test/crowd` (a few dozen people who talk, search, share files and make mistakes), against a throwaway database.

All message ordering passes through one database lock, so throughput depends on commit latency. That suits thousands of people on one server. It has not been tested at tens of thousands.

## What takes space, and for how long

| What | Goes away |
|---|---|
| Messages and their files | Never, unless you set a retention time (Admin, Retention) for the server, a team or a channel |
| Deleted messages, their files and their history | 365 days after they are deleted, so that a mistake or a legal request can be answered. Change it under Admin, Retention |
| Files uploaded but never posted | After 24 hours |
| An upload that broke off | At once; if the server itself died, after 24 hours |
| The log for windows that reconnect | After 24 hours. It is about 1.8 KB per message |
| The list of notifications sent and not sent | After 30 days |
| The list of changes per channel (edits, reactions, moves; about 300 bytes each) | After 90 days |
| History of what runs where | The newest 200 entries per app and environment stay, at most 400 days |

Without files, a message takes about 1.5 KB in the database for good. A million messages are 1.5 GB.

## Backup and restore

Back up the database (CNPG `backup` stanza) and the bucket (versioning or replication), and keep the encryption key in Vault. Restore the database first, then start the pods. A database restored to an earlier point may refer to files written after it; that does no harm.

After restoring to an earlier point, run this once, before the pods start. Scripts that follow a channel with `/changes` hold positions from after that point. This makes every old position too old, so they are told to start again instead of missing what was written since:

```sql
UPDATE message_changes_start SET position = setval('message_seq', nextval('message_seq') + 1000000000);
```

## Monitoring

`monitoring.*` creates a ServiceMonitor, alert rules and a Grafana dashboard. The figure to watch is `muster_event_delivery_seconds`: the time from commit to socket. Audit entries also go to standard output as JSON (`msg=audit`), so Alloy or a log forwarder can ship them.

## Recovering access

If Keycloak is gone and an admin must get in, set `localLogin: true`, then:

```bash
kubectl -n muster exec -i deploy/muster -- muster admin rescue rescue@example.mil < password.txt
```

Turn `localLogin` off afterwards.
