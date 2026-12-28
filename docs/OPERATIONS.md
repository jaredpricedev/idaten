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

## Behaviour worth knowing

**Upgrades.** An init container applies migrations under a lock, then the pod starts. Migrations only add, so old and new pods run side by side. On shutdown a pod stops accepting new sockets, asks its clients to reconnect at staggered times, and exits when they have gone. People do not see a disconnect.

**Database pooling.** `LISTEN` does not work through a transaction pooler. If `database.uriKey` points at a PgBouncer or CNPG Pooler, set `database.listenUriKey` to a direct connection. Each pod uses one extra connection for it. Size `max_connections` for `(replicas + 1) × (database.maxConns + 1)`.

**Database failover.** During a CNPG switchover pods report not ready for a few seconds and recover without a restart. Messages typed meanwhile stay in the browser and are sent once the database answers; an idempotency key stops duplicates.

**Keycloak outage.** People who are signed in stay signed in until their session ends. New sign-ins wait for Keycloak.

**Jira outage.** Cards show the last known state and say so. Chat is not slowed.

**Network policy.** With `flavor: cilium`, list every external host in `egressFQDNs`. An in-cluster Keycloak or MinIO on another port needs a rule in `extraEgress`.

**FIPS.** The image is built with `GOFIPS140=v1.0.0`, which links the validated Go Cryptographic Module and turns on FIPS 140-3 mode. `kubectl exec deploy/muster -- muster version` shows the state, as does the admin overview.

**Pod security.** Runs under the `restricted` profile: non-root, read-only root filesystem, no capabilities, no service account token.

## What was measured

On a two-core virtual machine that also ran the database, the cluster and the load tool, so treat these as a floor:

| Test | Deliveries | Lost, doubled or out of order | Median | Slowest 1% | Worst |
|---|---|---|---|---|---|
| 1,500 clients, 100 messages/s, two servers, quiet machine | 300,000 | 0 | 7 ms | 464 ms | not recorded |
| 400 clients, 40 messages/s, three pods in Kubernetes, during a rolling update | 96,000 | 0 | 6 ms | 70 ms | 1.0 s |
| The same, plus every database connection cut while old pods were draining | 96,000 | 0 | 7 ms | 337 ms | 1.3 s |

Search over 300,000 messages took 16 to 178 ms on a busy machine. Repeat the load test on your own hardware with `test/loadgen`, against a throwaway database.

All message ordering passes through one database lock, so throughput depends on commit latency. That suits thousands of people on one server. It has not been tested at tens of thousands.

## Backup and restore

Back up the database (CNPG `backup` stanza) and the bucket (versioning or replication), and keep the encryption key in Vault. Restore the database first, then start the pods. A database restored to an earlier point may refer to files written after it; that does no harm.

## Monitoring

`monitoring.*` creates a ServiceMonitor, alert rules and a Grafana dashboard. The figure to watch is `muster_event_delivery_seconds`: the time from commit to socket. Audit entries also go to standard output as JSON (`msg=audit`), so Alloy or a log forwarder can ship them.

## Recovering access

If Keycloak is gone and an admin must get in, set `localLogin: true`, then:

```bash
kubectl -n muster exec -i deploy/muster -- muster admin rescue rescue@example.mil < password.txt
```

Turn `localLogin` off afterwards.
