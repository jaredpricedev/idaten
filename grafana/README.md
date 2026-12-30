# Idaten as a Grafana plugin (trial)

An app plugin of its own: Idaten's server is the plugin's server part, and its interface is the plugin's page. No new pod:
Grafana starts the program inside its own. QUIRK does not change and can link to `/a/idaten-idaten-app/chat`. Not part of the normal build, and not on `main`.

## How it works

1. **Server:** `main.go` starts the normal Idaten server in the plugin's process. Grafana hands it requests under
   `/api/plugins/idaten-idaten-app/resources/idaten/`.
2. **Who you are:** Grafana says who is asking. Idaten makes the account on the first visit and has no sign-in of its own
   here. Grafana's Admins are Idaten's admins.
3. **Interface:** the Chat page opens a blank frame and loads the interface into it from the plugin's folder. The frame
   keeps both apps' styles apart. Grafana's router keeps the addresses and the history.
4. **Live updates:** one Grafana Live channel for each tab, over the connection Grafana has open anyway.

## Try it

1. Build the plugin with Docker: `sh grafana/build.sh`. The result is `grafana/idaten-idaten-app`.
2. `grafana/try/lab.yaml` runs it on k3s. Its first lines say what it needs.
3. `grafana/try/` has the tests: `people.py` first, then `chat.py`, `failover.py` and `files.py`.

The plugin needs a PostgreSQL database and three settings: `jsonData.idaten.PUBLIC_URL`,
`secureJsonData.idatenDatabaseUrl` and `secureJsonData.idatenEncryptionKey`.

## Results, 30 December 2026, Grafana 13.2.4

| What | Result |
| --- | --- |
| A message from Enter to the other person's screen | 45 ms, slowest 64 ms |
| Two Grafana servers | 49 ms, slowest 89 ms |
| One of the two servers deleted while writing once a second | 25 of 25 messages arrived, longest wait 0.8 s |
| Opening chat, Grafana included | 1.1 to 1.3 s |
| Memory of Idaten's process | 44 MB |

## What to know before going further

1. **Large uploads can end Grafana.** Grafana holds a whole request in memory, more than once. A 95 MB upload killed a
   Grafana with a 1 GiB limit. The plugin takes 10 MB at most, but Grafana reads the request first, so the ingress has to
   limit the size as well.
2. **Everyone needs a Grafana account**, and chat stops when Grafana stops.
3. **Grafana Live allows 100 connections for each server** unless `[live] max_connections` is raised.
4. **It needs https.** Browsers keep functions that Idaten uses from plain http pages.
5. **Files need S3** when Grafana runs on more than one server.
6. **Grafana loads it unsigned**, or with a private signature.
7. **Not tried:** calls, notifications, Jira, webhooks from outside, access tokens, many people at once, a Grafana upgrade.
   Notifications with the browser closed cannot work from a frame. Webhooks and tokens would need Grafana's sign-in.
