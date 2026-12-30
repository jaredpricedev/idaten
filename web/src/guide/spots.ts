// What each screen can do, in words, and where on the screen it is. A spot is listed when its control is there, so a
// person never reads about something they may not use. guide.test.ts fails when a selector names a class or a label that
// the interface no longer has.
import { mod } from '@/shell/nav'

/** A line under a spot. `keys` is the shortcut, `need` hides it where the feature is off, and `only` marks what is about
 * the keyboard and nothing else, which a phone leaves out. */
export interface More { name: string; say: string; keys?: string; need?: Need; only?: true }
export type Need = 'jira' | 'burn' | 'member'
export interface Spot {
  /** The control, as a selector. The first one in sight is taken, or the last one with `last`. */
  at: string; last?: true
  name: string; say: string; more?: readonly More[]
  /** Said instead where there is no mouse. */
  touch?: string
  /** What "Try it" presses when that is not the spot itself. Without a harmless thing to press there is no button. */
  act?: string; look?: true
  /** Draw around what is inside it, not the row it lies in; or around itself, with room, where its words touch its edge. */
  hug?: true | 'self'
  /** Listed without a place while the control is not there, with this said about when it is. */
  when?: string
}
export interface Place { id: string; name: string; say: string; path?: string; on: (path: string) => boolean; spots: readonly Spot[]; need?: Need }

const is = (p: string) => (x: string) => x === p
const under = (p: string) => (x: string) => x.startsWith(p + '/')
const x = (name: string, say: string, keys?: string, need?: Need): More => ({ name, say, keys, need })
const k = (name: string, keys: string, say = ''): More => ({ name, say, keys, only: true })

export const SIDEBAR: readonly Spot[] = [
  { at: '.side-team', name: 'Switch team', say: 'Move between the teams you are in. Each has channels of its own.', more: [x('Join or create a team', '', undefined, 'member')] },
  { at: '.side-top [aria-label="New"]', name: 'Start something new', say: 'One menu for whatever you want to begin.', more: [x('Message', 'To one person or several'), x('Section', 'To group channels in this list'), x('Channel', 'For a service, a project or a duty', undefined, 'member'), x('Run', 'Follow a playbook, for an incident or an upgrade', undefined, 'member')] },
  { at: '.side-search', name: 'Find anything', say: `Press ${mod}K from anywhere. Type part of a name, or start with # for channels, @ for people or > for actions.` },
  { at: '.side-views', name: 'Go to your own lists', say: 'These collect what is yours from every channel.', look: true, more: [
    x('Catch up', 'What waits for you'), x('Threads', 'Replies in threads you follow'), x('Saved', 'Messages you kept, with reminders'), x('Drafts and scheduled', 'What you have not sent yet'), x('Work', 'Jira, boards, upgrades and playbooks')] },
  { at: '.side-toggle', name: 'Show only unread channels', say: 'Hides the channels you have read. Press it again to see them all.' },
  { at: '.side-head', act: '.side-head [aria-label^="Options for"]', name: 'Arrange your channels', say: 'Each heading has a menu. Drag a channel to move it into a section of your own.', touch: 'Each heading has a menu. To put a channel in a section of your own, use the dots beside it.', more: [
    x('Order', 'By name, by most recent, or as you arrange them'), x('Mark all read', 'The whole section at once'), x('Choose channels to mute', 'Several channels in one go'), x('New section', 'Group channels your own way')] },
  { at: '.side-head [aria-label="Find or add a channel"]', name: 'Find or add a channel', say: 'Browse the channels you can join, or create a new one.' },
  { at: '.side-item', name: 'Open a channel', say: 'Bold means there is something you have not read. Right-click a channel for its options.', touch: 'Bold means there is something you have not read. The dots beside a channel hold its options.', look: true, more: [
    x('Notify me about', 'Every message, mentions only, or nothing'), x('Mute', 'It stays in the list and goes quiet'), x('Move to section', 'Without dragging'), k('Next channel', 'Alt+↓'), k('Next unread channel', 'Alt+Shift+↓')] },
  { at: '.side-flag', name: 'See what waits for you in a channel', say: 'The yellow number counts the messages that need you. Press it to see them in Catch up.' },
  { at: '.side-me', name: 'Set your status', say: 'Say what you are doing, show yourself as away, or stop notifications with Do not disturb. Signing out is here too.' },
  { at: '.side-foot [aria-label="Settings"]', name: 'Change your settings', say: 'Theme, notifications, quiet hours, signed-in devices and your Jira account.' },
]
export const BAR: readonly Spot[] = [
  { at: '.sh-bar', name: 'Move around', say: 'Channels opens the list of channels. A yellow number on Catch up counts what waits for you.', look: true },
]

const WRITE: readonly Spot[] = [
  { at: '.aud-line', hug: 'self', name: 'Check who can read this', say: 'It is always above the message box, so you know before you send. Press it for the teams and the guests.' },
  { at: '.cmp-box .ed-grow', act: '.cmp-box textarea', name: 'Write a message', say: 'Paste or drop files straight in. A draft is kept on all your devices until you send it.', more: [
    x('Mention a person or a group', '', '@'), x('Insert an emoji', '', ':'), k('Edit your last message', '↑', 'When the box is empty'),
    x('Use a command', 'Type / to see them all', '/'), x('Get a reminder', '', '/remind'), x('Ask the channel', 'People vote with reactions', '/poll'), x('Page somebody', 'Repeats until they acknowledge it', '/page'), x('Work with Jira', '', '/jira', 'jira')] },
  { at: '.cmp-bar [aria-label="Attach files"]', name: 'Attach files', say: 'Several at once if you like. Each one shows its progress and can be taken off again before you send.', look: true },
  { at: '.cmp-inline', name: 'Format what you write', say: `Bold, lists, code and the rest. You can also type Markdown.`, look: true },
  { at: '.cmp-bar [aria-label="Send options"]', name: 'Send it another way', say: 'This menu decides when a message goes out and what it asks of people.', more: [
    x('Send later', 'At a time you choose'), x('Important or urgent', 'Marks it so people see it first'), x('Ask for acknowledgement', 'You see who has confirmed'), x('Repeat until acknowledged', 'Keeps notifying until they do'), x('Burn after reading', 'Gone for each reader after a set time', undefined, 'burn')] },
]

const MESSAGE: Spot = { at: '.msg:not(.sys, .pending)', last: true, name: 'Do something with a message', say: 'Point at a message for its buttons, or right-click it for everything. The letters work on the message you reached with the keyboard.', touch: 'Hold a finger on a message and this menu opens.', more: [
  x('React', '', 'E'), x('Reply in a thread', '', 'R'), x('Save for later', 'With a reminder if you want one', 'S'), x('Mark unread from here', '', 'M'), x('Pin to the channel', '', 'P'),
  x('Mark as a decision', 'It joins the channel’s list of decisions', 'D'), x('Mark as the answer', 'For a reply. The question then shows it.'), x('Who has read this', 'Where the channel has it turned on'),
  x('Forward a copy', ''), x('Move or split', 'Take messages to another channel or thread', 'V'), x('Create Jira issue', 'From what the message says', undefined, 'jira'), x('Add to a run timeline', ''), x('Edit or delete', 'Your own messages. Changes are kept in the history.')] }

const TABS: readonly Spot[] = [
  { at: 'nav[aria-label="Work"]', hug: true, name: 'Move between kinds of work', say: 'My work and Jira are yours. The rest belongs to a team.', look: true, more: [
    x('My work', 'All that has your name on it'), x('This week', 'One page to share with others'), x('Jira', 'Search and change issues', undefined, 'jira'), x('Boards', 'Cards in columns'), x('Upgrades', 'Where each version is on its way to production', undefined, 'member'), x('What runs where', 'Versions and images in each environment', undefined, 'member'), x('Playbooks', 'What to do, written down once', undefined, 'member'), x('Runs', 'Each time a playbook is followed')] },
  { at: '.wk-headend .btn', name: 'Create a Jira issue', say: 'You can post the new issue to a channel with a comment, so people see it as a card.' },
]

export const PANELS: readonly { name: string; root: string; spots: readonly Spot[] }[] = [
  { name: 'Thread', root: '.panel .thread', spots: [
    { at: '.panel .thread .view-head [aria-pressed]', name: 'Follow the thread, or stop', say: 'New replies in a thread you follow are listed under Threads.' , look: true },
    { at: '.panel .thread-wide', name: 'Read it at full width', say: 'Useful for a long thread. Press it again to put the thread back beside the channel.' },
    { at: '.panel .cmp-also', hug: 'self', name: 'Tell the channel as well', say: 'Your reply stays in the thread and also appears in the channel.', look: true },
  ] },
  { name: 'Details', root: '.panel .panel-tabs', spots: [
    { at: '.panel .panel-tabs', hug: true, name: 'Look through the channel', say: 'Each tab shows one side of it.', look: true, more: [
      x('Members', 'Who is here, and who looks after it'), x('Decisions', 'What was decided, with the messages'), x('Files', 'Everything shared here'), x('Notifications', 'For this channel only'), x('Jira', 'Which issue changes are posted here', undefined, 'jira')] },
  ] },
  { name: 'Profile', root: '.panel .sh-who', spots: [
    { at: '.panel .panel-acts', hug: true, name: 'Write to them or call', say: 'Below it is their local time, so you know whether they are likely to be at work.', look: true },
  ] },
  { name: 'Issue', root: '.panel .wk-panel .wk-facts', spots: [
    { at: '.panel .wk-panel .wk-facts', hug: 'self', name: 'Change the issue', say: 'Status, assignee, priority, due date and labels. Jira is changed at once, under your own name.', look: true },
    { at: '.panel .wk-panel [aria-label="Comment"]', name: 'Comment in Jira', say: 'The comment is posted to the issue as you.' },
    { at: '.panel .wk-panel .wk-discussed', name: 'See where it was discussed', say: 'Messages that mention the issue, in channels you can read.', look: true },
  ] },
]

export const PLACES: readonly Place[] = [
  { id: 'catch-up', name: 'Catch up', path: '/catch-up', on: is('/catch-up'), say: 'Everything that waits for you, from every team, in one list. When it is empty, nobody is waiting on you.', spots: [
    { at: '.cu-row.owed .cu-main', name: 'See what waits for you', say: 'Mentions, direct messages, acknowledgements, reminders, tasks and upgrade steps. Pick one and it opens beside the list.', when: 'It fills when somebody needs something from you.', more: [k('Next or previous', 'J K'), k('Open in its channel', 'Enter'), k('Undo', 'U')] },
    { at: '.cu-row.owed .cu-act', name: 'Take one off the list', say: 'Done clears it and goes to the next. Where somebody asked for an acknowledgement, the button sends that.', look: true, more: [k('Done', 'E'), k('Acknowledge', 'A')] },
    { at: '.cu-left .view-head .btn[title^="Shift+E"]', name: 'Clear the whole list', say: 'Undo brings it back.', look: true },
    { at: '.cu-sub', name: 'Read the quieter channels', say: 'These have unread messages, and none of them is meant for you in particular. Mark all read clears them together.', look: true },
    { at: '.ctx-list', name: 'Read what was said around it', say: 'You can react, reply in a thread and save from here, just as in the channel.', look: true },
    { at: '.ctx-reply .ctx-box', act: '.ctx-reply textarea', name: 'Answer from here', say: 'Replying clears the entry unless the sender asked for an acknowledgement.', more: [k('Go to the reply box', 'R')] },
    { at: '.cu-right .view-head .btn', name: 'Go to the channel', say: 'Opens the message where it was written.' },
  ] },
  { id: 'channel', name: 'A channel', on: (p) => /^\/c\/[^/]+$/.test(p), say: 'Where a group talks. The buttons at the top are about the channel, the ones at the bottom about what you write.', spots: [
    { at: '.ch-name', name: 'See the details', say: 'For a channel: its members, decisions, files and notifications. For a direct message: who the other person is.' },
    { at: '.ch-shared', hug: 'self', name: 'See which teams have this channel', say: 'More than one team shares it. Press it for the list.' },
    { at: '.ch-head [aria-label="Start a call"]', name: 'Start a call', say: 'Voice, camera and screen sharing. Everyone in the channel sees that it began and can join.', look: true },
    { at: '.ch-more [aria-label="Pages"]', name: 'Open the pages', say: 'Notes and runbooks that belong to the channel. Several people can write in one at the same time.' },
    { at: '.ch-more [aria-label="Pinned messages"]', name: 'See what is pinned', say: 'Messages somebody wanted everyone here to find again.' },
    { at: '.ch-more [aria-label="Search in this channel"]', name: 'Search in this channel', say: 'Opens the search with this channel already filled in.' },
    { at: '.ch-members', name: 'See the members', say: 'Who is here, and who looks after the channel.' },
    { at: '.ch-head [aria-label="Channel menu"]', name: 'Open the channel menu', say: 'The rest of what you can do with the channel.', more: [
      x('Decisions', 'Everything marked as decided here'), x('Mute', ''), x('Notifications', 'For this channel only'), x('Add people', ''), x('Add a bookmark', 'A link at the top for everyone'), x('Start a run', 'Follow a playbook'), x('Jira updates', 'Post changes to issues here', undefined, 'jira')] },
    { at: '.marks', hug: true, name: 'Use the bookmarks', say: 'Links and files the channel keeps at hand. Add one from the channel menu.', look: true },
    { at: '.tl-top.changed', name: 'See what changed since you read it', say: 'Messages that were edited after you read them.', look: true },
    { at: '.replies', last: true, name: 'Open a thread', say: 'It opens beside the channel, at the first reply you have not read.' },
    { at: '.alert-bar', hug: true, last: true, name: 'Take an alert', say: 'Say that you have it, so nobody else starts on it too. You can hand it to somebody or let it go again.', look: true },
    MESSAGE, ...WRITE,
  ] },
  { id: 'threads', name: 'Threads', path: '/threads', on: is('/threads'), say: 'The threads you follow. You follow one when you reply in it, are mentioned in it, or choose to from a message’s menu.', spots: [
    { at: '.sh-list-tabs .tabs', hug: true, name: 'Show unread threads or all', say: 'Unread keeps only the ones with replies you have not read.', look: true },
    { at: '.main .sh-list-main', hug: 'self', name: 'Open a thread', say: 'It opens beside the list, at the first reply you have not read.', when: 'They are listed when a thread you follow has new replies.' },
    { at: '.sh-list-row [aria-label="Mark read"]', name: 'Mark one as read', say: 'It stays in place until you come back, so the list does not move while you read it.', look: true, more: [k('Mark read', 'E')] },
    { at: '.main .view-head .btn', name: 'Mark all of them as read', say: 'Clears every thread in the list.', look: true },
  ] },
  { id: 'saved', name: 'Saved', path: '/saved', on: is('/saved'), say: 'Messages you kept for later. Only you can see this list.', spots: [
    { at: '.main .sh-list-main', hug: 'self', name: 'Go back to a message', say: 'Opens it in its channel, with what was said around it.', when: 'Choose Save for later on any message and it is kept here.' },
    { at: '.main .sh-list-row [aria-label="Set a reminder"]', name: 'Be reminded of it', say: 'At the time you choose, the message waits for you in Catch up.', when: 'Each saved message has a button for it.' },
    { at: '.main .sh-list-row [aria-label="Remove from saved"]', name: 'Take one off the list', say: 'The message itself stays where it is.', look: true },
  ] },
  { id: 'drafts', name: 'Drafts and scheduled', path: '/drafts', on: is('/drafts'), say: 'What you started and have not sent, and what will be sent later.', spots: [
    { at: '.sh-list-tabs .tabs', hug: true, name: 'Show drafts or scheduled messages', say: 'Drafts are kept on all your devices. Scheduled messages go out even when you are signed out.', look: true },
    { at: '.main .sh-list-main', hug: 'self', name: 'Carry on with one', say: 'A draft opens in its channel, a scheduled message opens to be changed.', when: 'A message you start and do not send is kept here.' },
    { at: '.main [aria-label="Send now"]', name: 'Send it now after all', say: 'Next to it you can change the time or delete it.', look: true },
  ] },
  { id: 'search', name: 'Search', path: '/search', on: is('/search'), say: 'Finds messages, files, pages and people, in every channel you can read.', spots: [
    { at: '.find-box', act: '.find-box input', name: 'Search for words, and narrow it down', say: 'Add any of these to your words. The box suggests them as you type.', more: [
      x('Who wrote it', '', 'from:'), x('Which channel or conversation', '', 'in:'), x('Earlier or later than a date', '', 'before: after:'), x('A file, link, pin or reaction', '', 'has:'), x('In a thread, saved or unread', '', 'is:')] },
    { at: '.find-tabs .tabs', hug: true, name: 'Show one kind of result', say: 'Messages, files, pages or people.', look: true },
    { at: '.find-tabs .switch', name: 'Stay in this team', say: 'Leaves out what belongs to your other teams.', look: true },
    { at: '.main .sh-list-main', hug: 'self', name: 'Open a result', say: 'A message opens in its place in the channel.' },
  ] },
  { id: 'work', name: 'My work', path: '/work', on: is('/work'), say: 'Everything with your name on it, from every team: upgrade steps, tasks, cards and Jira issues.', spots: [
    ...TABS,
    { at: '.wk-list .wk-rowmain', hug: true, name: 'Open one', say: 'An issue opens beside the list, the rest on a page of their own.', when: 'It fills when something is assigned to you.', more: [k('Next or previous', 'J K'), k('Open', 'Enter')] },
    { at: '.wk-list .wk-row input[type="checkbox"]', hug: 'self', name: 'Tick off a task', say: 'It is done in the run as well.', look: true },
    { at: '.wk-list .wk-filters', hug: true, name: 'Choose which issues', say: 'Assigned to you, created by you, or a Jira search you saved.', look: true },
    { at: '.wk-list .wk-status', name: 'Move an issue on', say: 'Offers the steps Jira allows from here. Jira is changed at once, under your own name.' },
    { at: '.wk-list .wk-who', name: 'Give an issue to somebody', say: 'Changes the assignee in Jira.' },
  ] },
  { id: 'week', name: 'This week', path: '/work/week', on: is('/work/week'), say: 'What the team finished, is working on and has planned, on one page you can send to somebody.', spots: [
    { at: '.wk-weekhead .wk-filters', hug: true, name: 'Look at last week', say: 'Useful for a report on Monday.', look: true },
    { at: '.wk-weekhead .btn', name: 'Copy or print it', say: 'Copy as Markdown keeps the headings and lists when you paste it elsewhere.', look: true },
    { at: '.wk-scope', hug: 'self', act: '#wk-scope', name: 'Choose which Jira issues count', say: 'Narrow it with a Jira search, such as project = PLAT.' },
    ...TABS,
  ] },
  { id: 'jira', name: 'Jira', path: '/work/jira', on: is('/work/jira'), need: 'jira', say: 'Search Jira and change issues without leaving Idaten. You see and change what your own Jira account may.', spots: [
    { at: '.wk-searchbar', act: '.wk-searchbar input', name: 'Search with words or JQL', say: 'Save a search you use often and it is listed under My work.' },
    { at: '.wk-wide .wk-filters', hug: true, name: 'Use a saved search', say: 'The first two are always there: assigned to you, and created by you.', look: true },
    { at: '.wk-table tbody .c-check', name: 'Change several at once', say: 'Tick the issues, then move or assign them together.', look: true },
    { at: '.wk-table tbody .wk-key', hug: 'self', name: 'Open an issue', say: 'It opens beside the list with its comments, and with the messages that mention it.' },
    { at: '.wk-table tbody .wk-status', name: 'Move an issue on', say: 'Offers the steps Jira allows from here.', more: [k('Status', 'S'), k('Assignee', 'A'), k('Priority', 'P'), k('Summary', 'E')] },
    ...TABS,
  ] },
  { id: 'boards', name: 'Boards', path: '/work/boards', on: is('/work/boards'), say: 'Work in columns: your own cards, or Jira issues from a search.', spots: [
    { at: '.wk-list .btn.primary', name: 'Make a board', say: 'Choose the columns, and set a limit where too much piles up.' },
    { at: '.wk-list .wk-rowmain', hug: true, name: 'Open a board', say: 'Drag cards between the columns. On a Jira board that moves the issue in Jira.', when: 'Boards are listed here once the team has one.' },
    ...TABS,
  ] },
  { id: 'board', name: 'A board', on: under('/work/boards'), say: 'Drag a card to another column. On a Jira board that moves the issue in Jira.', spots: [
    { at: '.wk-boardfilters', hug: true, name: 'Find cards', say: 'By text, by person or by label.', look: true },
    { at: '.wk-bcard', name: 'Move or open a card', say: 'Drag it, or use its menu.', look: true, more: [k('Pick it up and move it', 'Space', 'Then the arrows'), k('Open it', 'Enter')] },
    { at: '.wk-boardbar [aria-label="Board settings"]', name: 'Change the board', say: 'Its columns, their limits and the Jira search behind it.' },
    ...TABS,
  ] },
  { id: 'upgrades', name: 'Upgrades', path: '/work/upgrades', on: is('/work/upgrades'), need: 'member', say: 'Where each version is on its way to production, and whose turn it is. Idaten keeps track and deploys nothing.', spots: [
    { at: '.up-bar .wk-filters', hug: true, name: 'Show past upgrades', say: 'Finished ones are kept with their history.', look: true },
    { at: '.up-bar .btn[aria-pressed]', name: 'See the pauses on a calendar', say: 'Two weeks of who asked for quiet, and where.' },
    { at: '.up-bar .btn:not([aria-pressed]):not(.primary)', name: 'Set the stages and roles', say: 'So each step lands with the person who does it. QUIRK’s configuration can be pasted in.' },
    { at: '.up-bar .btn.primary', name: 'Track an upgrade', say: 'Give the app, the version it is on, the ticket and the versions on the way.' },
    { at: '.up-line', name: 'Follow the steps', say: 'Press a step to see who did it, when, and what they wrote.', look: true, when: 'It appears with the first upgrade you track.' },
    { at: '.up-next', name: 'Do the next step', say: 'Mark it done, leave a note, or say what it waits for. If the stage has a playbook, start it here.', look: true, when: 'Each upgrade shows its next step.' },
    { at: '.up-end [aria-label="Copy as text"]', name: 'Copy where it stands', say: 'A few lines to paste into a mail or a ticket.', look: true },
    ...TABS,
  ] },
  { id: 'upgrade', name: 'An upgrade', on: under('/work/upgrades'), say: 'One version, step by step, with everything that was marked on the way.', spots: [
    { at: '.up-line', name: 'Follow the steps', say: 'Press a step to see who did it, when, and what they wrote.', look: true },
    { at: '.up-next', name: 'Do the next step', say: 'Mark it done, leave a note, or say what it waits for. If the stage has a playbook, start it here.', look: true },
    { at: '.up-end [aria-label="Copy as text"]', name: 'Copy where it stands', say: 'A few lines to paste into a mail or a ticket.', look: true },
    { at: '.up-end [aria-label="More"]', name: 'Change the path or stop', say: 'Add a version on the way, open its thread, or stop tracking it.' },
    { at: '.up .wk-more summary', hug: 'self', name: 'Read the history', say: 'Every mark, correction and note. Nothing is overwritten.' },
    ...TABS,
  ] },
  { id: 'running', name: 'What runs where', path: '/work/running', on: is('/work/running'), need: 'member', say: 'The version and image of each app in each environment. Your clusters report it and Idaten only keeps the record.', spots: [
    { at: '.rn-search', act: '.rn-search input', name: 'Find an app or an image', say: 'By app, environment, version, digest or owner.' },
    { at: '.rn-bar .wk-check', hug: 'self', name: 'Show only what differs', say: 'Apps whose version or image is not the same everywhere.', look: true },
    { at: '.rn-cell, .rn-item', name: 'Open one', say: 'The full digest, how long it has been healthy, who looks after it and the decision behind it.', when: 'It fills once a bot reports what your clusters run.' },
    ...TABS,
  ] },
  { id: 'playbooks', name: 'Playbooks', path: '/work/playbooks', on: is('/work/playbooks'), need: 'member', say: 'Write down once what to do: the tasks, who does them, and when people hear about it.', spots: [
    { at: '.wk-list .btn.primary', name: 'Write a playbook', say: 'For an incident, an upgrade, or anything you do more than once.' },
    { at: '.wk-list .wk-rowmain', hug: true, name: 'Read or change one', say: 'A change counts for the next run, not for one that is under way.', when: 'Playbooks are listed here once the team has one.' },
    { at: '.wk-list .wk-rowend .btn', name: 'Start a run', say: 'Follows the playbook once, with its own tasks and timeline.', look: true },
    ...TABS,
  ] },
  { id: 'playbook', name: 'A playbook', on: under('/work/playbooks'), need: 'member', say: 'What a run starts with. A change counts for the next run, not for one that is under way.', spots: [
    { at: '.wk-checklist-edit', hug: 'self', name: 'Write the tasks', say: 'Each can carry a person, a due time, instructions and a command to copy.', look: true },
    { at: '.wk-editor .wk-two', name: 'Choose where runs happen', say: 'In a new channel each time, or always in the same one.', look: true },
    { at: '.wk-savebar', name: 'Save it', say: 'The bar stays in sight while you write.', look: true },
    ...TABS,
  ] },
  { id: 'replay', name: 'Incident replay', path: '/work/replay', on: is('/work/replay'), say: 'Follow a channel through the incident, from the first alert to the resolution.', spots: [
    { at: '.shift-head select', name: 'Choose a channel', say: 'Replay shows a snapshot of that channel. Refresh to see later events.', look: true },
    { at: '.shift-filter select', name: 'Follow one alert', say: 'See who took it and which decisions people marked or ended while it was active.', look: true },
    { at: '.shift-controls', name: 'Step through events', say: 'Press Play to advance every three seconds. Drag the slider or choose an event to pause there.', look: true, when: 'A timeline appears once the channel has an alert or decision.' },
    { at: '.shift-player a', name: 'See the conversation', say: 'Go to the original message for context.' },
    ...TABS,
  ] },
  { id: 'handover', name: 'Shift handover', path: '/work/handover', on: is('/work/handover'), say: 'Prepare a note for the next shift in a channel.', spots: [
    { at: '.shift-head select', name: 'Choose a channel', say: 'Refresh the snapshot to get the latest changes.', look: true },
    { at: '.shift-filter select', name: 'Set the time range', say: 'The range applies to decisions. Alerts and tasks that are still open carry over.', look: true },
    { at: '.shift-section label', name: 'Choose what to include', say: 'Clear the tick to leave an item out of the note.', look: true },
    { at: '.shift-review textarea', name: 'Edit the note', say: 'Check the details, then copy the note before leaving this screen. Nothing is sent automatically.', look: true, when: 'Choose Review handover to see the note.' },
    ...TABS,
  ] },
  { id: 'runs', name: 'Runs', path: '/work/runs', on: is('/work/runs'), say: 'Each time a playbook is followed: what is done, what is late and who owns it.', spots: [
    { at: '.wk-list .wk-filters', hug: true, name: 'Show finished runs', say: 'They keep their timeline.', look: true },
    { at: '.wk-list .wk-rowmain', hug: true, name: 'Open a run', say: 'Its tasks, updates and timeline.', when: 'A run is listed here when somebody starts a playbook.' },
    ...TABS,
  ] },
  { id: 'run', name: 'A run', on: under('/work/runs'), say: 'One time through a playbook.', spots: [
    { at: '.wk-run .wk-task', name: 'Work through the tasks', say: 'Tick one when it is done. Each has a person and a due time, and its own menu.', look: true },
    { at: '.wk-run .wk-facts', hug: 'self', name: 'Set the owner and the rest', say: 'The owner is asked for updates when they are due.', look: true },
    { at: '.wk-run .wk-runhead .btn.primary', name: 'Finish the run', say: 'It keeps its timeline and can be opened again.', look: true },
    ...TABS,
  ] },
  { id: 'pages', name: 'Pages', on: (p) => /^\/c\/[^/]+\/pages\/?$/.test(p), say: 'Notes and runbooks that belong to a channel. Everyone in the channel edits the same copy, live.', spots: [
    { at: '.pg-side-head .btn', name: 'Write a page', say: 'Start empty or from a template.' },
    { at: '.pg-tree [role="treeitem"]', name: 'Open a page', say: 'Drag one onto another to put it underneath.', look: true, when: 'The channel’s pages are listed on the left.' },
  ] },
  { id: 'page', name: 'A page', on: (p) => /^\/c\/[^/]+\/pages\/[^/]+/.test(p), say: 'Everyone in the channel edits the same copy, live. It is saved as you type.', spots: [
    { at: '.pg-modes', name: 'Write, read, or both', say: 'You write in Markdown. Both puts the finished page beside it.', look: true },
    { at: '.pg-bar [aria-label="Outline"]', name: 'Jump to a heading', say: 'A list of the headings on the page.' },
    { at: '.pg-bar [aria-label="Version history"]', name: 'Go back to an earlier version', say: 'See who changed what, and restore one.' },
    { at: '.pg-bar [aria-label="Share to channel"]', name: 'Share it in a channel', say: 'Posts a card that opens the page.' },
    { at: '.pg-tree [role="treeitem"]', name: 'Open another page', say: 'Drag one onto another to put it underneath.', look: true },
  ] },
  { id: 'settings', name: 'Settings', path: '/settings', on: (p) => p === '/settings' || p.startsWith('/settings/'), say: 'How Idaten looks and when it may interrupt you. It is the same on all your devices.', spots: [
    { at: '.set-nav', name: 'Choose what to change', say: 'Each entry is one page.', look: true, more: [
      x('Appearance', 'Theme and how close together the messages are'), x('Notifications', 'What reaches you, quiet hours and sounds'), x('Signed-in devices', 'Sign out one you no longer use'), x('Access tokens', 'For a script that acts as you', undefined, 'member'), x('Jira account', 'Link yours, so changes carry your name', undefined, 'jira'), x('Keyboard', 'Every shortcut')] },
  ] },
  { id: 'admin', name: 'Administration', path: '/admin', on: (p) => p === '/admin' || p.startsWith('/admin/'), say: 'For the people who look after the server. You see the pages your role allows.', spots: [
    { at: '.adm-nav', name: 'Look after the server', say: 'Each entry is one page.', look: true, more: [
      x('People and groups', 'Who may sign in, and what their groups give them'), x('Roles', 'Who may do what'), x('Teams and channels', ''), x('Integrations and bots', 'Webhooks, commands and tokens'), x('Settings', 'Sign-in, files, markings and limits'), x('Audit log', 'What was done, by whom'), x('Compliance', 'Retention, holds and exports')] },
  ] },
]

export const placeFor = (path: string) => PLACES.find((p) => p.on(path)) ?? null
/** The next stop: the first one not seen yet after this one, and round again to those before it. */
export function nextStop<T extends { id: string }>(stops: readonly T[], here: string | undefined, seen: ReadonlySet<string>): T | null {
  const i = stops.findIndex((p) => p.id === here); const round = [...stops.slice(i + 1), ...stops.slice(0, Math.max(i, 0))]
  return round.find((p) => !seen.has(p.id)) ?? null
}
