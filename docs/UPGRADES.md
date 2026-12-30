# Upgrade paths

Work, then Upgrades, shows where each version is on its way to production and whose turn it is.

![An upgrade that has passed dev and waits for the pause on prod](images/upgrades.png)

**Idaten only keeps track.** It does not approve an upgrade, pause an environment or deploy anything, and no pipeline waits for it. If an approval has to stand up in an audit, keep the approval itself in Jira.

The line follows QUIRK's Upgrades page: ticket filed, approved, then for each stage the sign-offs, the pause and the upgrade.

## Set it up

A team admin does this once.

1. Open Work, Upgrades, Stages and roles.
2. Choose "Copy the stages from QUIRK" and paste `config/quirk.json`, or fill in the stages by hand.
3. Add people to each role. QUIRK's file names roles, not people.
4. Set the Jira statuses that mean approved.
5. Choose a channel if you want a thread for each upgrade. Without one, people hear about their turn in Catch up only.
6. Optional: for each stage, choose the playbook that is followed to upgrade it.

## Track an upgrade

1. Choose "Track an upgrade".
2. Enter the app, the version it is on, and the ticket.
3. List the versions on the way, oldest first. The last one is the target. If the vendor requires stops, as GitLab does, list each one: every stop becomes its own step on every stage.

## How a step gets done

| Step | Idaten can read it | Otherwise |
|---|---|---|
| Ticket filed | A ticket is linked | |
| Approved | The Jira ticket has one of your approved statuses | A person marks it |
| Sign-off, pause | No | A person marks it |
| Upgraded | Every environment of the stage reports the version, or a later one | A person marks it |

- A role says whose turn it is. It is not a lock. When somebody else marks a step, the line says who did it and for which role.
- A step that was passed over shows "?" and "Not confirmed". Idaten does not assume it happened.
- If a step was marked done and what is read now disagrees, the step shows ▲.
- An approval belongs to its ticket. Link another ticket and it has to be approved again.
- After a stage is upgraded, Idaten reminds whoever set the pause to lift it.
- Nothing is overwritten. Every mark, correction and note stays in the history.

A ticket in a Jira that Idaten is not connected to can be linked by its address. Idaten shows the link and does not look it up.

## Follow a playbook at a step

A stage can name one of the team's playbooks. When the line reaches a step that upgrades that stage, such as "dev on 18.2.0", Idaten offers to start it. The offer is beside the step on the upgrade, in the upgrade's thread, and in Catch up for whoever's turn it is. Nothing starts by itself.

1. Choose "Start the playbook".
2. Change the name if you want to. It starts as "GitLab 18.2.0 on dev".
3. Choose "Start run". You own the run.
4. Work through the tasks, then finish the run.
5. Choose "Mark it done" to mark the step. The offer is in the run, on the upgrade and in Catch up.

- The run is in the upgrade's channel. A playbook that makes a channel for each run still does. A playbook that names a channel of its own uses it only when the upgrade has no channel.
- A step has one run under way. Whoever starts second is taken to the first run. If it is in a channel they are not in, they are told who owns it.
- People who cannot open the run's channel see that there is a run and who owns it, not its name or progress.
- Finishing a run marks nothing. Marking the step after a run is the same action as marking it by hand. The offer is there only while the line is at the step, nothing holds it, and its pause has begun. If tasks were left open, the offer says how many.
- Take a step back and the earlier run stays in the history. It no longer offers to mark the step, and you can start a new run.
- If the playbook is removed, the stage says so and works as it did without one.
- Sign-offs and pauses do not offer a playbook.
- Catch up shows these offers to the people who hold the step's role. A step with no role has nobody's turn, so its offers are on the upgrade and in the thread only.

## Stop or finish

An upgrade cannot be stopped or finished while its own pause is on, because nobody could lift the pause afterwards. Lift the pause first. When you choose "Stop tracking", Idaten offers to lift it.

## Report what the environments run

The reports also fill Work, What runs where, with image digests, state and who looks after each app. See [What runs where](INTEGRATIONS.md#what-runs-where).

Idaten has no access to your clusters, so something has to tell it. Without reports, people mark each upgrade.

1. Create a bot and a token. See [Bots](INTEGRATIONS.md#bots).
2. Add the bot to the team.
3. Send the versions from a pipeline, or from a CronJob in each environment:

```bash
curl -X PUT https://<idaten>/api/v1/teams/<team id>/running \
  -H "Authorization: Bearer $IDATEN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"items":[{"environment":"dev1","app":"GitLab","version":"18.5.0"}]}'
```

The page shows this command with your team's address filled in. Use the environment names from Stages and roles, and the app name you track. If an app runs several versions at once, send `"versions": ["1.33.5", "1.34.1"]`; the stage counts as upgraded when all of them have arrived.

## Pauses

The pause calendar shows two weeks, with a row for each stage. Add a pause that has nothing to do with an upgrade, such as a demo or a freeze, with "New pause". Two pauses at the same time are allowed, and each one names the other.
