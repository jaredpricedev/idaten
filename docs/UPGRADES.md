# Upgrade paths

Work, then Upgrades, shows where each version is on its way to production and whose turn it is.

![An upgrade that has passed dev and waits for the pause on prod](images/upgrades.png)

**Muster only keeps track.** It does not approve an upgrade, pause an environment or deploy anything, and no pipeline waits for it. If an approval has to stand up in an audit, keep the approval itself in Jira.

The line follows QUIRK's Upgrades page: ticket filed, approved, then for each stage the sign-offs, the pause and the upgrade.

## Set it up

A team admin does this once.

1. Open Work, Upgrades, Stages and roles.
2. Choose "Copy the stages from QUIRK" and paste `config/quirk.json`, or fill in the stages by hand.
3. Add people to each role. QUIRK's file names roles, not people.
4. Set the Jira statuses that mean approved.
5. Choose a channel if you want a thread for each upgrade. Without one, people hear about their turn in Catch up only.

## Track an upgrade

1. Choose "Track an upgrade".
2. Enter the app, the version it is on, and the ticket.
3. List the versions on the way, oldest first. The last one is the target. If the vendor requires stops, as GitLab does, list each one: every stop becomes its own step on every stage.

## How a step gets done

| Step | Muster can read it | Otherwise |
|---|---|---|
| Ticket filed | A ticket is linked | |
| Approved | The Jira ticket has one of your approved statuses | A person marks it |
| Sign-off, pause | No | A person marks it |
| Upgraded | Every environment of the stage reports the version, or a later one | A person marks it |

- A role says whose turn it is. It is not a lock. When somebody else marks a step, the line says who did it and for which role.
- A step that was passed over shows "?" and "Not confirmed". Muster does not assume it happened.
- If a step was marked done and what is read now disagrees, the step shows ▲.
- An approval belongs to its ticket. Link another ticket and it has to be approved again.
- After a stage is upgraded, Muster reminds whoever set the pause to lift it.
- Nothing is overwritten. Every mark, correction and note stays in the history.

A ticket in a Jira that Muster is not connected to can be linked by its address. Muster shows the link and does not look it up.

## Report what the environments run

Muster has no access to your clusters, so something has to tell it. Without reports, people mark each upgrade.

1. Create a bot and a token. See [Bots](INTEGRATIONS.md#bots).
2. Add the bot to the team.
3. Send the versions from a pipeline, or from a CronJob in each environment:

```bash
curl -X PUT https://<muster>/api/v1/teams/<team id>/running \
  -H "Authorization: Bearer $MUSTER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"items":[{"environment":"dev1","app":"GitLab","version":"18.5.0"}]}'
```

The page shows this command with your team's address filled in. Use the environment names from Stages and roles, and the app name you track. If an app runs several versions at once, send `"versions": ["1.33.5", "1.34.1"]`; the stage counts as upgraded when all of them have arrived.

## Pauses

The pause calendar shows two weeks, with a row for each stage. Add a pause that has nothing to do with an upgrade, such as a demo or a freeze, with "New pause". Two pauses at the same time are allowed, and each one names the other.
