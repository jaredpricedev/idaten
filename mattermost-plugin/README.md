# Upgrades and tickets, a Mattermost plugin

Tracks upgrades from ticket to production in a side panel, says whose turn it is, and lets people read and change Jira tickets without leaving the conversation.

It keeps track. It approves, pauses and deploys nothing, and no pipeline waits for it.

It needs no paid Mattermost license and no other service: everything is kept in Mattermost's own database. It works without Jira too.

## Install

1. Build it with `./build.sh`, or take the `.tar.gz` you were given.
2. In the System Console, open Plugin Management and upload the file. Uploads have to be on (`PluginSettings.EnableUploads`). Where they are off, put the file in the server's plugin directory instead.
3. Enable the plugin.
4. For Jira, open the plugin's settings, enter the address of your Jira, and choose Regenerate next to the encryption key.

If your Jira uses a private certificate authority, the Mattermost server has to trust it.

## Set up a team

A team admin does this once, in the panel under Stages and roles.

1. Name the stages in the order you upgrade them, or paste QUIRK's `config/quirk.json`.
2. Say who holds each role. A role says whose turn it is. It is not a lock.
3. Enter the Jira statuses that mean approved.
4. Choose a channel if you want one thread for each upgrade. People are mentioned there when it is their turn. Without a channel, or for people who are not in it, the Upgrades bot sends a direct message.

## Commands

The phone apps do not show plugin panels, so the commands answer in text there.

| Command | What it does |
|---|---|
| `/upgrade` | Opens the panel. On a phone, lists the open upgrades and whose turn it is |
| `/upgrade track GitLab 18.2.0 18.5.0 from 17.11.4 ticket OPS-120` | Tracks an upgrade. List required stops before the target |
| `/upgrade done GitLab no surprises` | Marks the next step done, with a note |
| `/ticket` | Your open Jira tickets |
| `/ticket OPS-120` | One ticket |

## Report versions

The plugin has no access to your clusters. A stage with environments counts as upgraded once each of them reports the version. Add a bot account to the team, and let a pipeline or a CronJob send:

```bash
curl -X PUT https://<mattermost>/plugins/com.jaredpricedev.upgrades/api/v1/teams/<team id>/running \
  -H "Authorization: Bearer $BOT_TOKEN" -H 'Content-Type: application/json' \
  -d '{"items":[{"environment":"dev1","app":"GitLab","version":"18.5.0"}]}'
```

The panel shows this with your address and team filled in. A stage without environments is marked by a person.

## Jira

- Everybody links their own account with a personal access token (Data Center), or `email:token` (Cloud). What they can see and do is what Jira allows them.
- Tokens are encrypted with the key in the settings, and forgotten when an account is deactivated.
- When you link a ticket to an upgrade, the team sees its title and status. They are read with your account every two minutes.
- Creating tickets and posting Jira events to channels is left to Mattermost's own Jira plugin. Both can run side by side; this one uses `/ticket`, not `/jira`.

## What it cannot do

- Moves that make Jira ask for more fields open in Jira.
- Guests see nothing of it.
- It keeps nothing outside Mattermost. Removing the plugin leaves its data in the `PluginKeyValueStore` table.

## Work on it

`go test -race ./server` and, in `webapp`, `npm run check && npm test`.
