# Integrations and notifications

## Incoming webhooks

Create one under the team's integrations. You need to be a channel admin, a team admin or hold `integrations.manage`. The address is `https://<idaten>/hooks/<id>`. The id is the only credential, so keep it in a Secret. Idaten does not write it to logs or the audit trail. Make sure your ingress does not log it either.

A sender that already posts to Mattermost or Slack needs only a new address.

| Tool | Setting |
|---|---|
| Alertmanager | `webhook_configs: [{url_file: /etc/alertmanager/secrets/idaten, send_resolved: true}]`, or keep `slack_configs` with `api_url` set to the hook |
| Grafana | Contact point of type Webhook (or Slack), URL set to the hook |
| GitLab | Settings → Integrations → Mattermost notifications, webhook set to the hook |
| Gatus | `alerting.mattermost.webhook-url` |
| Flux | `Provider` with `type: generic` and the hook in the `address` key of its Secret; select events with an `Alert` |
| Argo CD | `service.webhook.idaten` in `argocd-notifications-cm`, with a template that posts `{"text": "..."}` or `{"attachments": [...]}` |

Accepted: JSON, or a form with `payload=`. Fields: `text`, `channel`, `username`, `icon_url`, `attachments` (color, fields, links, image), simple Slack `blocks`, `priority`. The reply is the plain text `ok`.

- Text over 16,000 characters becomes several messages, split between lines. Code blocks stay closed.
- `channel` is ignored while the webhook is locked (the default). Unlocked, it may name a public channel of the team, or a private channel the creator is in. Direct messages are not supported.
- A webhook keeps posting to its own channel after its creator leaves the channel, the team or the server, so that alerts do not stop. When somebody leaves, review the webhooks they made and delete those whose address they may still hold.
- One request may post at most ten messages, and the attachments of one message at most 128 KB.
- The limit is 600 requests a minute per sender address, per pod. The body limit is 4 MB.

### Alerts and Flux events

Raw Alertmanager v4, Grafana and Flux JSON is recognised by its shape.

- Alerts are grouped by `groupKey`. Repeats and the resolved notice edit the first message. After it is resolved, the next firing posts a new message.
- Flux events are grouped by object. Repeated errors edit one message and count the failures. The next non-error event (except `Progressing`) marks it recovered.
- An edit does not notify anyone. A deleted message is posted afresh.
- Only raw payloads are recognised. Alertmanager `slack_configs`, Grafana's Slack contact point and a Flux `Provider` of `type: slack` post ordinary messages: they cannot be taken and nobody on call is told. Use `webhook_configs`, the Webhook contact point and `type: generic`.
- A Flux `Alert` needs `eventSeverity: info` for recoveries to arrive.

### Taking an alert

A firing alert message can be taken ("I've got this"), handed to another member of the channel, taken over or let go by anyone who may post there. Guests may not. A message that groups several alerts is one alert.

- The owner stays through repeats and changes of severity or count. When the alert resolves, the message says who had it and how long it took to take and to resolve. Firing again is a new message with no owner.
- Taking somebody else's alert asks first. If two people press at once, one gets it and the other is told who did.
- Being handed an alert puts it on your Catch up and notifies you. Nothing is posted to the channel; the message keeps a history.
- A Flux object that is only `Progressing` is not an alert until it fails.
- Alerts that were firing when the server was upgraded can be taken at once.

### On call

A channel admin sets a rota in the channel panel, under Integrations: people in order, turns of 1 to 28 days, the first day, and the time and time zone at which turns change. The change stays at that wall-clock time across daylight saving. A swap puts one person on call for a period.

- The person on call gets a Catch up entry and a notification for each new firing alert. If they are already notified of it (they are mentioned, or follow all messages there), they are not notified twice. Taking the alert clears the entry.
- Muting the channel does not stop it. Do not disturb, quiet hours and turning push or email off still apply, so **this is not a pager**: keep your paging tool for anything that must wake somebody.
- Somebody in the rota who has left the channel is passed over and the next in order covers.

## Outgoing webhooks

A webhook sends new messages from people to a URL. Choose one channel, or all public channels of the team with trigger words.

- A trigger word must be the first word. A word that starts with `@`, such as `@deploybot`, matches anywhere. This is how bots hear mentions.
- Only public channels are sent, unless the webhook names a private channel and its creator is a member and admin of it. The rule is checked when the message is queued and again when it is sent.
- Disappearing, system, bot and webhook messages are never sent.
- A failed delivery is retried after 10 s, 30 s, 2 min, 10 min and 1 h. A 4xx answer other than 408 or 429 is not retried.
- A reply of `{"text": "...", "attachments": [...]}` is posted back. `"response_type": "comment"` puts it in the thread. If the trigger was `@name` and the webhook's creator owns that bot, the reply is from the bot.

Body (JSON): `team_id, team_domain, channel_id, channel_name, timestamp, user_id, user_name, post_id, text, trigger_word, file_ids`. There is no `token` field. Verify the signature.

### Verifying a signature

Headers: `X-Idaten-Timestamp` (Unix seconds) and `X-Idaten-Signature`.

```
expected = "v0=" + hex(HMAC_SHA256(secret, "v0:" + timestamp + ":" + raw_body))
```

Compare in constant time, and refuse timestamps more than five minutes old.

### Internal addresses

Idaten refuses URLs that resolve to private, loopback or link-local addresses. To reach a Service in the cluster, list its host or suffix in `IDATEN_ALLOWED_INTERNAL_HOSTS`, for example `.ci.svc.cluster.local`. If your site uses public address ranges internally, list them in `IDATEN_BLOCKED_NETWORKS`, for example `198.51.100.0/24,203.0.113.0/24`.

## What runs where

Work, then What runs where, keeps a record per environment and app: the version, the image digest, the state, since when it is healthy, who looks after it and the decision behind it. **Idaten only keeps the record.** It deploys, approves and pauses nothing, and it has no access to your clusters. Something there has to tell it.

A bot in the team (or a team admin) sends the report:

```
PUT /api/v1/teams/<team id>/running
{"items":[{"environment":"dev1","app":"GitLab","version":"18.5.0",
           "digest":"sha256:<64 hex digits>","state":"healthy"}]}
```

1. `environment`, `app` and `version` (or `versions`, up to 10) are required. 1 to 500 items.
2. `digest` (or `digests`, up to 10) and `state` may be left out. `state` is `healthy`, `progressing`, `failing` or `unknown`.
3. Without `state` the state stays as it was. A new version or digest makes it `unknown` until a report says otherwise.
4. A new version without a digest drops the old digest.
5. "Healthy since" starts when the version and digest first become healthy. Sending the same again does not move it.
6. A report that changes nothing updates the time of the last report, at most once a minute. After 24 hours without one, the entry is shown as old.

The owner and the decision are set by people, on the screen or with `PATCH /api/v1/teams/<team id>/running`. `GET` on the same path takes `owner` (a person's id, `me` or `none`), `state` and `q`. History keeps at most 200 changes for each environment and app, for 400 days. Versions have their own share of that, so a state that flaps does not push them out.

An app that has been retired stays on the list, shown as old. A team admin removes it from its panel, or a team admin or bot sends `DELETE /api/v1/teams/<team id>/running?environment=dev1&app=GitLab`. Its history goes with it. If something reports it again, it comes back as new.

### Report from a cluster

This script reads Deployments, StatefulSets, DaemonSets and their pods, and sends one item for each app. It needs `sh`, `kubectl`, `jq` and `curl`. It changes nothing in the cluster.

1. Label each workload you want in the record: `idaten-app: GitLab`. Put the label in Git, where the workload is defined. Workloads with the same label are one entry.
2. Create a [bot](#bots) and a token, and add the bot to the team.
3. Give whatever runs the script `get` and `list` on deployments, statefulsets, daemonsets and pods.
4. Set `IDATEN_URL`, `IDATEN_TEAM` (the team id), `IDATEN_TOKEN` and `ENVIRONMENT`, and run it every few minutes, for example from a CronJob.

```sh
#!/bin/sh
# Report what one cluster runs to Idaten. Reads the cluster only.
set -eu
: "${IDATEN_URL:?}" "${IDATEN_TEAM:?}" "${IDATEN_TOKEN:?}" "${ENVIRONMENT:?}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

kubectl get deployments,statefulsets,daemonsets --all-namespaces -l idaten-app -o json >"$tmp/workloads.json"
kubectl get pods --all-namespaces -o json >"$tmp/pods.json"

cat >"$tmp/report.jq" <<'JQ'
# The input is the list of workloads and the list of pods.
.[0].items as $workloads | .[1].items as $pods

# The tag of an image, or null when the image is named by digest alone.
| def tag: split("@")[0] | split("/") | last | if contains(":") then split(":") | last else null end;

  # The pods a workload selects, without the ones on their way out.
  def pods_of($w): $pods[]
    | select(.metadata.namespace == $w.metadata.namespace and .metadata.deletionTimestamp == null)
    | select(.status.phase != "Succeeded" and .status.phase != "Failed")
    | select((.metadata.labels // {}) as $has | ($w.spec.selector.matchLabels // {})
        | length > 0 and (to_entries | all($has[.key] == .value)));

  def state($w):
    ($w.status // {}) as $s
    | (if $w.kind == "DaemonSet" then $s.desiredNumberScheduled // 0 else $w.spec.replicas // 1 end) as $want
    | (if $w.kind == "DaemonSet" then $s.updatedNumberScheduled // 0
       elif $w.kind == "StatefulSet" and $s.currentRevision == $s.updateRevision then $want
       else $s.updatedReplicas // 0 end) as $updated
    | (if $w.kind == "DaemonSet" then $s.numberAvailable // 0 else $s.availableReplicas // 0 end) as $ready
    | ([pods_of($w) | .status.containerStatuses[]? | .state.waiting.reason // empty
        | select(IN("CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "CreateContainerConfigError"))]
        | length > 0) as $stuck
    | ([$s.conditions[]? | select(.type == "Progressing" and .status == "False")] | length > 0) as $gave_up
    | if $want == 0 then "unknown"
      elif $stuck or $gave_up then "failing"
      elif ($s.observedGeneration // 0) >= ($w.metadata.generation // 0) and $updated >= $want and $ready >= $want
        and ($w.kind != "Deployment" or ($s.replicas // 0) == $want) then "healthy"
      else "progressing" end;

  [ $workloads[] as $w
    | $w.spec.template.spec.containers[0] as $main   # the first container is the app; the rest are helpers
    | ($w.metadata.labels["app.kubernetes.io/version"]) as $label
    | [pods_of($w)] as $running
    | { app: $w.metadata.labels["idaten-app"],
        versions: ([$running[] | .spec.containers[] | select(.name == $main.name) | .image | tag // $label // empty] | unique
                   | if length == 0 then [$main.image | tag // $label // empty] else . end),
        # The digest the node pulled, which says exactly what runs.
        digests: ([$running[] | .status.containerStatuses[]? | select(.name == $main.name) | .imageID // ""
                   | select(test("@sha256:[0-9a-f]{64}$")) | split("@") | last] | unique),
        state: state($w) } ]
  | group_by(.app)
  | { items: [ .[]
      | (map(.state) - ["unknown"]) as $states
      | { environment: $env, app: .[0].app,
          versions: (map(.versions[]) | unique | .[:10]),
          digests: (map(.digests[]) | unique | .[:10]),
          state: (if ($states | length) == 0 then "unknown"
                  elif ($states | index("failing")) then "failing"
                  elif ($states | index("progressing")) then "progressing"
                  else "healthy" end) }
      | select(.versions | length > 0) ] }
JQ
jq -cs --arg env "$ENVIRONMENT" -f "$tmp/report.jq" "$tmp/workloads.json" "$tmp/pods.json" >"$tmp/report.json"

if [ "$(jq '.items | length' "$tmp/report.json")" -eq 0 ]; then
  echo "No workload has the idaten-app label." >&2
  exit 0
fi
curl -fsS -X PUT "$IDATEN_URL/api/v1/teams/$IDATEN_TEAM/running" \
  -H "Authorization: Bearer $IDATEN_TOKEN" -H 'Content-Type: application/json' \
  --data-binary @"$tmp/report.json"
```

The version is the image tag. For an image named only by digest it is the `app.kubernetes.io/version` label; without either, the workload is left out. An image that was loaded onto a node without a registry has no registry digest, so none is sent. One report holds up to 500 apps.

## Slash commands

`/help` lists them. Built in: `away online offline dnd status me shrug topic invite leave mute remind msg call page jira run poll`.

- `/remind` understands `in 20 minutes`, `at 5pm`, `tomorrow at 9am`, `friday 14:00`, in your time zone. The reminder arrives as a direct message from Idaten.
- `/page @name text` sends an urgent message that repeats until acknowledged.
- `/poll "question" "a" "b"` posts the poll with one reaction per option. The Idaten account's reaction is the starting button, so each count is one higher than the votes.

Custom commands receive a signed form POST (`command, text, channel_id, channel_name, team_id, team_domain, user_id, user_name, root_id`) and have 5 seconds to answer. `response_type: in_channel` posts to the channel under the webhook account. Anything else is shown only to the caller.

### `open` values for the interface

`POST /channels/{id}/commands` may return `open`: `jira:new:SUMMARY` (the summary may be empty; the dialog offers to post the new issue in the channel, with a message), `jira:view:KEY`, `jira:assign:KEY`, `jira:transition:KEY`, `run:new`, `call`, `channel:<id>`.

## Bots

A bot can also report which versions your environments run. See [Upgrade paths](UPGRADES.md).

An integration manager creates bots. The owner or an integration manager creates tokens (`Authorization: Bearer mst_…`), renames or switches them off. Only an integration manager can switch one on again. Add the bot to a team and channel as you would a person. Bots post through the normal API. A token cannot manage bots.

## AI (optional)

Off unless `IDATEN_AI_BASE_URL` is set to an OpenAI-compatible server (vLLM, Ollama). Also set `IDATEN_AI_MODEL`, and if needed `IDATEN_AI_API_KEY` and `IDATEN_AI_CA_FILE`.

- Only messages the caller can read are sent. Messages that disappear after reading never are.
- Channels with a classification marking are refused unless the setting `ai` has `{"allowClassified": true}`.
- Message text is marked as untrusted data and the model has no tools. Citations that do not match a supplied message are removed. A summary can still be wrong: follow the citations.
- Each request is counted in `ai_usage`.

## Notifications

### Mark read

Push and desktop notifications carry a "Mark read" button where the browser supports buttons (`Notification.maxActions`); clicking the notification itself still opens the message. The service worker makes the request with your session, without opening Idaten. If it fails (offline, signed out) the notification comes back and says so.

A message that asks you for an acknowledgement has "Acknowledge" instead, never "Mark read", and only when the notification shows its words: not for a burn-on-read message, nor if this device could not fetch the text. It can repeat, or wait in Catch up; it is not cleared by reading.

While Idaten is open on a device, reading a channel or thread anywhere closes its notifications there.

Emails have no such link, on purpose: mail scanners and previewers open links, so a link that changes something would fire by itself.

Every decision is written to `GET /notifications/log`, so a person can see why they were or were not told. At send time, in order:

1. Deleted message, deactivated account or lost access: nothing is sent.
2. Already read, muted channel, or notifications off for the channel: nothing is sent. An alert handed to you or raised while you are on call ignores mute and the channel's setting, and a hand-over is sent even if you had read the message.
3. Do not disturb: held until it ends (dropped after a day).
4. Quiet hours, in your time zone: held until they end.
5. Using Idaten in the last 75 seconds: rechecked every minute, up to 5 times.

Persistent urgent messages skip 2, 4 and 5 and repeat every 5 minutes, 12 times at most, until acknowledged. Do not disturb still holds them.

`GET /notifications/log` shows queued messages only. Someone whose settings ruled a message out when it was posted has no entry for it.

### Browser push

Run `idaten vapid` once and set `IDATEN_VAPID_PRIVATE_KEY`, `IDATEN_VAPID_PUBLIC_KEY` and `IDATEN_VAPID_SUBJECT` (a `mailto:` or `https:` address).

**Air-gapped networks:** browser push goes through the browser vendor's push service. Without a route to it, push does not work. Use email, or keep Idaten open.

With `IDATEN_PUSH_ID_ONLY=true` (the default), and always for marked channels, a push holds ids and "New message".

Service worker payload: `{title, body, url, tag, messageId, channelId, rootId, seq, threadOnly}`, with `ask` when an acknowledgement is owed and `keep` for a reminder (ids, numbers and flags only). A test push has only `title, body, url, tag`. `url` is `<public url>/m/<messageId>`.

### Email

Set `IDATEN_SMTP_HOST`, `_PORT`, `_FROM`, `_TLS` (`starttls`, `tls` or `none`), and if needed `_USERNAME`, `_PASSWORD`, `_CA_FILE`. `starttls` never falls back to clear text.

Email is off until a person chooses immediate or hourly. Hourly sends at most one digest an hour of what is still unread, after a 15 minute wait. Message text is left out when push is ID-only or the message disappears after reading. Marked channels also lose the sender and channel name.

The interface must serve `/m/<messageId>` and `/settings/notifications`, which emails link to.

## FIPS note

Web Push (RFC 8291) requires AES-GCM with a derived nonce. It works with `GODEBUG=fips140=on`. With `fips140=only` the server logs why and leaves push off.
