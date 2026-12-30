# Ultra and everyday shortcuts

Open **Settings → Appearance → Ultra mode** to try it. You can also use the account menu, or press Ctrl+K (⌘K on Mac) and type `>ultra`. Ultra starts off. All the messaging, focus and incident tools below work with it off.

## What changes with Ultra

- The sky follows the time of day. The app estimates sunrise and sunset from a representative city in your profile time zone, without asking for your location. A fixed offset or an unknown zone uses an approximation. Landscape illustrations have their own switch. Compact density keeps the larger Catch up illustration out of the way.
- Look for moving clouds, glints on the water, stars and a lighthouse. These brief animations settle on their own. A reaction ripples and a successful save flies towards Saved when the destination is visible.
- Open **Thread constellation** in a thread with replies. Choose a person’s numbered reply, read the excerpt and jump to its message. The map shows replies loaded in the thread, seven at a time.
- Clearing Catch up reveals a harbour scene. **Reviewed this session** lets you revisit up to twelve recent messages, even with Ultra off. The list keeps references in memory and resets when you reload.
- **Pause animations** keeps the artwork still. The device’s reduced motion preference also stops Ultra motion. **Confirmation sounds** is a separate switch, off by default. It plays a brief tone after clearing an item and stays quiet during Deep Work, Incident mode, Do not disturb and quiet hours. There is no background music.

## Triage and messaging

| To do this | Use |
|---|---|
| Check a thread against its channel | In Catch up, hold Space on a selected row with thread context. Release to return. Use the header button to keep the other view open. Press S to save or unsave. |
| Return to an unanswered message | Choose **If no reply** in Catch up or **Remind me if no reply** from the message menu. Pick a future time. Review pending reminders under **Saved → Follow-ups**. |
| Pick up where you stopped | Choose **Park conversation** in a channel or direct message. Open **Parked** in the sidebar to resume one of up to twelve conversations. The app stores message IDs and reading positions, including the open thread when available. Notifications continue. |
| Track a recurring search | Run a search and choose **Pin search**. Reopen it from Search or Find anything. Up to ten queries are saved with their team scope. Results update while open. When you are reading older results, use **Refresh results** to return to the top. |
| Catch a typo before sending | In **Settings → Appearance → Undo send**, choose 5, 10, 15 or 30 seconds. Use **Undo** to keep the draft or **Send now** to skip the wait. The timer runs in the current tab, so keep it open. Urgent and scheduled messages and slash commands skip the delay. |
| Deliver a direct message at the start of the recipient’s day | In **Send options**, choose the recipient’s next weekday at 9 AM. This uses their profile time zone, including daylight saving changes. It skips weekends and does not check holidays. Use **Drafts → Scheduled** to review it. |

A conditional reminder replaces any previous reminder on the same message. Another person’s reply in the thread before the deadline cancels it and leaves the bookmark in Saved. For a top-level message in a one-to-one conversation, a new inline message from the other person also counts. Ordinary channel chatter does not cancel a follow-up.

## Focus and incident response

Choose **Available**, **Deep Work** or **On Call** in the account menu or **Settings → Notifications**. Available uses your usual desktop settings. Deep Work filters routine messages, keeping urgent messages, firing alerts, acknowledgement requests and reminders. On Call adds urgent messages and firing alerts from unmuted channels, including ones where you were not mentioned. These profiles affect desktop notifications while Idaten is open. They leave your presence, email, mobile push settings and team rota alone.

Use the account menu or `>incident` to start **Incident mode**. The strip links to Catch up, Replay and Handover. In your team’s channels it shows firing alerts and links to ownership controls. Decorative landscapes, Ultra motion and confirmation tones pause until you end the mode. The focus profile remains your choice.

- **Work → Incident replay** shows one channel’s alert, ownership, decision and resolution events in order. Scrub, use the arrow keys or choose **Play events**. Filtering to an alert includes channel decisions made during the same interval. Their timing alone does not establish a connection.
- **Work → Shift handover** combines open alerts, recent decisions, active run tasks and local board cards. Choose a decision window, uncheck irrelevant entries and select **Review handover**. Check the audience and links, edit and copy the draft before navigating away. The app does not post it.

Both views use a snapshot. Choose **Refresh** for new events. Large histories show a limit notice, also included in a copied handover. The [API reference](API.md) lists the limits. Only content you have permission to see is returned.

## Combine actions

Under **Settings → Command macros**, name a macro, choose the actions and select **Save macro**. For example, the starter choice switches to On Call, starts Incident mode and opens replay. Open Find anything and type `>` followed by its name to run it. Try a second macro combining Available, End Incident mode and Open Catch up for the end of a shift.

You can save up to ten macros. Each uses two to seven actions, one per category. Macros change your own preferences or sidebar filter and can open a screen. They cannot post messages or change shared work.
