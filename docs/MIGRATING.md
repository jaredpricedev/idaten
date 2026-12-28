# Moving from Mattermost 11.x to Muster

`muster import` reads a Mattermost bulk export. It does not touch the Mattermost server, so you can rehearse as often as you like.

## Before you start

1. Deploy Muster and connect Keycloak. Do not open it to users yet. Imported history that lands in a channel where people have already posted appears after their messages.
2. In Keycloak, make sure each user's email is verified (`email_verified` is true; for LDAP or AD federation, turn on **Trust Email**). The first sign-in takes over an imported account only when the verified email matches, or when the username is exactly the same and the email is verified. A username that is a different address, such as `alice@other.example`, does not take over an imported `alice`.
3. Leave retention off (the default). Imported messages keep their original dates, so a retention period deletes old history on the next run, about five minutes later.
4. Back up the Muster database and file storage.

## 1. Export from Mattermost

Run these with `mmctl`, signed in as a system admin (`mmctl auth login https://mattermost.example.mil --name old --username <admin>`), or on the server with `--local`:

```sh
mmctl export create --include-archived-channels
mmctl export job list                       # wait until the job status is "success"
mmctl export list                           # the file name contains the job ID
mmctl export download <file-name>.zip ./mattermost-export.zip
```

Attachments and custom emoji are included in a full export. Do not add `--no-attachments`.

The export holds private and direct messages. Handle it at the classification of the server, and delete it when the migration is accepted.

## 2. Check the file

```sh
muster import --dry-run mattermost-export.zip
```

This writes nothing. It prints what would be added, the usernames that would change, and everything that would be skipped, with the reason.

## 3. Import

`muster import` needs the same environment as the server (database, encryption key, storage), a migrated database, and temporary space in `TMPDIR` for the largest attachment.

```sh
muster import mattermost-export.zip
# or one team at a time (the Mattermost team name; direct messages are left out):
muster import --team platform mattermost-export.zip
```

On Kubernetes, the server pods have a 2 GiB `/tmp`. For a small export, copy it into a pod and run the import there:

```sh
POD=$(kubectl -n muster get pod -l app.kubernetes.io/name=muster -o name | head -1)
kubectl -n muster exec -i $POD -- sh -c 'cat > /tmp/export.zip' < mattermost-export.zip
kubectl -n muster exec $POD -- muster import /tmp/export.zip
```

For a large one, run a Job with the same image, environment and volumes as the Deployment (`kubectl -n muster get deploy muster -o yaml` shows them), with `args: ["import", "/import/mattermost-export.zip"]` and a volume holding the export mounted at `/import`.

If the import stops for any reason, run the same command again. It continues where it left off and never adds anything twice. Running it later with a newer export adds the new people, channels and messages only; edits, deletions and removals made in Mattermost since the first run are not applied.

## 4. Verify

1. Read the summary, especially "Skipped or changed".
2. Sign in as a test user and check their channels, a long thread, an attachment and a direct message.
3. Grant system roles in Keycloak or under Admin. Mattermost system admins are not made Muster admins.
4. Recreate webhooks, slash commands and bot tokens, and update the systems that call them.
5. Place any legal holds, then set retention. Check **Retention preview** before saving a period.

## What carries over

| Mattermost | Muster |
|---|---|
| Teams, public and private channels, headers, purposes | Same. Town Square becomes the team's `general` channel. Archived channels stay archived (with `--include-archived-channels`). |
| Users: name, email, position, guest, deactivated | Same. Accounts are claimed at first Keycloak sign-in. An existing Muster account with the same email is used instead. |
| Usernames Muster cannot use, or already taken | Changed (for example `taken` to `taken-2`); mentions in imported messages are rewritten. |
| 24-hour clock, mention keywords | Same |
| Team and channel memberships and admins; channel notification level; "mark unread for mentions only" | Same; the last becomes muted |
| Posts, threads, followed threads, reactions, pins, saved posts, priority, acknowledgements | Same, with original times. Everything arrives as read. |
| Direct and group messages | Same |
| File attachments and custom emoji | Same; image thumbnails are made again |
| Join, leave and header-change notices, webhook message formatting | Same |
| Bots | The account and its messages. No tokens. |

## What does not carry over

- Passwords and sign-in settings. People sign in through Keycloak.
- Mattermost roles, permission schemes and LDAP or SAML group links. Set up Muster roles and groups.
- Plugins and their data: Playbooks runs, Boards, Calls history, the Jira plugin's connections and subscriptions, and any other plugin.
- Webhooks, slash commands, OAuth apps and access tokens.
- Earlier versions of edited posts and the content of deleted posts. The export holds only current text.
- Sidebar categories and favorites, most preferences, profile pictures and custom statuses.
- Audit logs, compliance exports, retention policies, legal holds and terms of service. Keep the Mattermost database for as long as your records schedule requires.

## Rollback

1. Keep Mattermost running and read-only until users accept Muster (System Console, or remove the permission to create posts). Nothing in this process changes its data.
2. To undo an import, restore the Muster database and file storage from the backup you took before it. On a new install with nothing else in it, you can drop the database, create it again, run `muster migrate` and empty the storage.
3. To go back after users have started on Muster, turn Mattermost posting back on. Messages written in Muster stay there; export them with **Admin > Compliance > Exports** first if they are records.
