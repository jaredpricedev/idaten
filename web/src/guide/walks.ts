// The walkthroughs. Each runs in the practice space, with the real screens and made-up people, one control at a time.
// A step is over when what it asks for has happened, however the person did it.
import type { ID } from '@/api/types'
import { currentRows } from '@/catchup/queue'
import { CHANNELS, SAID, WORK } from '@/practice/ids'
import { usePanel } from '@/state/panel'
import { get } from '@/state/store'
import { visible } from './dom'

export interface Target { css: string; text?: string | (() => string) /* how its words start */; last?: true /* of several, the last one */ }
export interface Step {
  name: string; say: string
  /** What to press. While it is not there, `or` is pointed at: the way back to it. */
  at: Target; or?: Target
  /** Put in for the person who asks for that. Ends with Enter where `enter` is set. */
  type?: string; enter?: true; all?: true /* press every one of them */
  /** Without this the step only shows something, and has a button to go on. */
  done?: () => boolean
}
export interface Walk { id: string; name: string; say: string; start: string; end: string; next?: string; steps: readonly Step[]; wide?: true /* needs the sidebar beside the page */ }

/** `far`: also where it is scrolled out of sight. */
export const seek = (t: Target, far = false): HTMLElement | null => { const text = typeof t.text === 'function' ? t.text() : t.text; return [...document.querySelectorAll<HTMLElement>(t.css)].filter((e) => e.offsetWidth > 0 && !e.closest('.gd') && (!text || (e.textContent ?? '').trim().startsWith(text)) && (far || visible(e))).at(t.last ? -1 : 0) ?? null }
const has = (css: string, text?: string) => () => !!seek({ css, text })
const gone = (css: string, text?: string) => () => ![...document.querySelectorAll<HTMLElement>(css)].some((e) => e.offsetWidth > 0 && (!text || (e.textContent ?? '').includes(text)))
const at = (path: string) => () => location.pathname === path
const filled = (css: string) => () => !!document.querySelector<HTMLTextAreaElement | HTMLInputElement>(css)?.value.trim()

const ITEM = '.menu [role="menuitem"]', BOX = '.main .cmp-box textarea', SEND = '.main .cmp-send', OPTIONS = '.main [aria-label="Send options"]'
const row = (id: ID, inThread = false): Target => ({ css: `${inThread ? '.panel ' : '.main '}[data-mid="${id}"] .msg` })
const waits = (id: ID) => currentRows().some((r) => r.kind === 'item' && 'message' in r.item && r.item.message.id === id)
const msg = (id: ID) => get().messages[id]
const mine = (ch: ID) => Object.values(get().messages).filter((m) => m.channelId === ch && m.userId === get().me!.id && !m.pending).sort((a, b) => a.seq - b.seq).at(-1)
const OPEN = 'Right-click it, or point at it and press the three dots. On a phone, hold a finger on it.'
const menu = (id: ID, what: string, say: string, shows: string, inThread = false): Step => ({ name: 'Open the menu of the message', say: `${what} ${OPEN}${say ? ' ' + say : ''}`, at: row(id, inThread), done: has(ITEM, shows) })
const newest = () => Object.values(get().sections).flat().at(-1)?.name ?? ''
const run = () => { const p = usePanel.getState().panel; return p?.kind === 'run' ? p.runId : null }

export const WALKS: readonly Walk[] = [
  { id: 'catch-up', name: 'Clear what waits for you', say: 'Confirm, answer and move on, from one list.', start: '/catch-up', next: 'answer',
    end: 'What is left is a step of an upgrade and a task. They leave the list when they are done.', steps: [
      { name: 'Confirm that you have read something', say: 'Maya asks everyone to confirm her plan. The two ticks send yours and take the entry off the list.', at: { css: '.cu-act [aria-label="Acknowledge"]' }, done: gone('.cu-act [aria-label="Acknowledge"]') },
      { name: 'Answer the next one', say: 'The next entry is already open. Write Theo an answer without going anywhere.', at: { css: '.ctx-reply .ctx-box' }, or: { css: '.cu-row.owed .cu-main', text: '' }, type: 'Go ahead, I am done with them.', done: filled('.ctx-reply textarea') },
      { name: 'Send it', say: 'Sending the answer also clears the entry.', at: { css: '.ctx-reply [aria-label="Send"]' }, done: () => !waits(SAID.dm) },
      { name: 'Take it back', say: 'Cleared the wrong one? Undo returns the last entry to the list. Your answer stays sent.', at: { css: '.cu-left .view-head .btn', text: 'Undo' }, or: { css: '.cu-right [aria-label="Back to the list"]' }, done: () => waits(SAID.dm) },
      { name: 'Clear the rest', say: 'Unread channels are below the line, because nothing in them is meant for you in particular. One press marks them all read.', at: { css: '.cu-sub .btn' }, or: { css: '.cu-right [aria-label="Back to the list"]' }, done: gone('.cu-sub') },
    ] },
  { id: 'answer', name: 'Settle a question in a thread', say: 'Mark the reply that answers it, so nobody asks again.', start: '/c/' + CHANNELS.help, next: 'decision',
    end: 'You can also search for is:answered to find questions that were settled.', steps: [
      { name: 'Open the thread', say: 'Kofi asked which node pool the runners use. Two people replied, and they do not agree.', at: { css: `[data-mid="${SAID.runners}"] .replies` }, done: () => { const p = usePanel.getState().panel; return p?.kind === 'thread' && p.rootId === SAID.runners && !!seek(row(SAID.answer, true)) } },
      menu(SAID.answer, 'Maya knows, so hers is the answer.', '', 'Mark as the answer', true),
      { name: 'Mark it as the answer', say: 'A question has one answer. Marking another reply moves the mark.', at: { css: ITEM, text: 'Mark as the answer' }, or: row(SAID.answer, true), done: () => !!msg(SAID.answer)?.props.mark },
      { name: 'See what everyone sees', say: 'The question now carries its answer. Whoever finds it later does not have to read the thread.', at: { css: `.main [data-mid="${SAID.runners}"] .answered` }, or: { css: `[data-mid="${SAID.runners}"] .answered` } },
    ] },
  { id: 'decision', name: 'Write down a decision', say: 'Mark it where it was made, and find it again months later.', start: '/c/' + CHANNELS.upgrades, next: 'move',
    end: 'Search finds them too: is:decision, with any words you remember.', steps: [
      menu(SAID.stay, 'Ines says what prod stays on, and why.', '', 'Mark as a decision'),
      { name: 'Mark it as a decision', say: 'It stays where it is and joins the channel’s list. With the keyboard it is the letter D.', at: { css: ITEM, text: 'Mark as a decision' }, or: row(SAID.stay), done: () => !!msg(SAID.stay)?.props.mark },
      { name: 'Open the channel menu', say: 'Everything about the channel is behind these dots.', at: { css: '[aria-label="Channel menu"]' }, done: has(ITEM, 'Decisions') },
      { name: 'Open the decisions', say: 'The list has the newest on top.', at: { css: ITEM, text: 'Decisions' }, or: { css: '[aria-label="Channel menu"]' }, done: () => { const p = usePanel.getState().panel; return p?.kind === 'channel' && p.tab === 'decisions' } },
      { name: 'Read what was decided', say: 'Press one to go to where it was made. When it no longer holds, the menu of the message says so, and it stays in the list as an earlier decision.', at: { css: '.panel .panel-body' } },
    ] },
  { id: 'move', name: 'Move a message to where it belongs', say: 'For a question asked in the wrong channel.', start: '/c/' + CHANNELS.help, next: 'confirm',
    end: 'Links to the message keep working, and its replies move with it.', steps: [
      menu(SAID.vpn, 'Kofi’s VPN question belongs to the network people.', '', 'Send or move'),
      { name: 'Choose Send or move', say: 'Forwarding makes a copy. Moving takes the message itself, with its replies.', at: { css: ITEM, text: 'Send or move' }, or: row(SAID.vpn), done: has(ITEM, 'Move or split') },
      { name: 'Choose Move or split', say: 'You can move what you wrote yourself, and anything in a channel you look after.', at: { css: ITEM, text: 'Move or split' }, or: { css: ITEM, text: 'Send or move' }, done: has('.mv-where') },
      { name: 'Pick the channel', say: 'Before you move it, the dialog says who will be able to read it there.', at: { css: '.mv-sub [role="radio"]', text: 'network' }, done: has('.mv-sub [role="radio"][aria-checked="true"]') },
      { name: 'Move it', say: 'A note stays behind, so Kofi finds his question again.', at: { css: '.dialog-foot .btn.primary' }, or: row(SAID.vpn), done: () => !msg(SAID.vpn) || msg(SAID.vpn).channelId === CHANNELS.network },
      { name: 'See the note', say: 'It says where the message went, and links there.', at: { css: '.main .msg.sys' } },
    ] },
  { id: 'confirm', name: 'Ask people to confirm', say: 'For something everybody has to have read.', start: '/c/' + CHANNELS.incidents, next: 'later',
    end: 'If it cannot wait, choose Repeat until acknowledged. It keeps notifying people until they confirm.', steps: [
      { name: 'Write the message', say: 'Say what you want people to do.', at: { css: '.main .cmp-box .ed-grow' }, type: 'Dev is patched. Please confirm before you restart anything there.', done: filled(BOX) },
      { name: 'Open the send options', say: 'The arrow beside Send decides what the message asks of people.', at: { css: OPTIONS }, done: has(ITEM, 'Ask for acknowledgement') },
      { name: 'Ask for acknowledgement', say: 'Everyone who reads it gets a button to confirm, and it waits in their Catch up until they do.', at: { css: ITEM, text: 'Ask for acknowledgement' }, or: { css: OPTIONS }, done: has('.main .cmp-tag') },
      { name: 'Send it', say: 'The label above your text shows what is asked. Its cross takes it off again.', at: { css: SEND }, done: () => !!mine(CHANNELS.incidents)?.ackRequested },
      { name: 'Watch who confirms', say: 'The count goes up as people confirm. Press it for the names, and for those who have not.', at: { css: '.main .ack .link-btn', last: true } },
    ] },
  { id: 'later', name: 'Send a message later', say: 'Write it now, and let it go out in the morning.', start: '/c/' + CHANNELS.upgrades, next: 'jira',
    end: 'It goes out on time even if you are signed out.', steps: [
      { name: 'Write the message', say: 'As you would send it now.', at: { css: '.main .cmp-box .ed-grow' }, type: 'Test goes to GitLab 18.5.1 this morning. Expect five slow minutes.', done: filled(BOX) },
      { name: 'Open the send options', say: 'The same arrow beside Send.', at: { css: OPTIONS }, done: has(ITEM, 'Tomorrow at 9:00') },
      { name: 'Choose when', say: 'The usual times are at the top, or choose your own.', at: { css: ITEM, text: 'Tomorrow at 9:00' }, or: { css: OPTIONS }, done: () => !document.querySelector<HTMLTextAreaElement>(BOX)?.value && gone(ITEM)() },
      { name: 'Go to your drafts', say: 'What is waiting to go out is kept beside your drafts.', at: { css: '.side-views .side-row', text: 'Drafts' }, or: { css: '.sh-bar-btn', text: 'Channels' }, done: at('/drafts') },
      { name: 'Open Scheduled', say: 'Drafts are what you have not finished. This is what will be sent.', at: { css: '.sh-list-tabs [role="tab"]', text: 'Scheduled' }, done: has('.sh-list-tabs [role="tab"][aria-selected="true"]', 'Scheduled') },
      { name: 'Change your mind', say: 'Change the words or the time, send it at once, or delete it.', at: { css: '.main .sh-list-row [aria-label="Edit or reschedule"]' } },
    ] },
  { id: 'jira', name: 'Turn a message into a Jira issue', say: 'And move it along without leaving the channel.', start: '/c/' + CHANNELS.help, next: 'alert',
    end: 'In a real channel the issue is made in Jira under your own name.', steps: [
      menu(SAID.cert, 'Somebody should do this, so give it an issue.', '', 'Send or move'),
      { name: 'Choose Send or move', say: 'Everything that takes a message somewhere else is in here.', at: { css: ITEM, text: 'Send or move' }, or: row(SAID.cert), done: has(ITEM, 'Create Jira issue') },
      { name: 'Choose Create Jira issue', say: 'The first line of the message becomes the summary.', at: { css: ITEM, text: 'Create Jira issue' }, or: { css: ITEM, text: 'Send or move' }, done: has('.dialog .wk-form') },
      { name: 'Create it', say: 'The message and a link back go into the issue. Replies and Jira comments stay connected.', at: { css: '.dialog-foot .btn.primary' }, or: row(SAID.cert), done: () => !!msg(SAID.cert)?.props.jiraKeys?.length && gone('.dialog')() },
      { name: 'Open its status', say: 'The issue is now a card under the message, for everyone in the channel. Press its status.', at: { css: `.main [data-mid="${SAID.cert}"] .wk-status` }, done: has('[role="dialog"] [role="option"]') },
      { name: 'Move it on', say: 'Only the steps Jira allows from here are offered.', at: { css: '[role="dialog"] [role="option"]', text: 'Start work' }, or: { css: `.main [data-mid="${SAID.cert}"] .wk-status` }, done: has(`.main [data-mid="${SAID.cert}"] .wk-status`, 'In Progress') },
    ] },
  { id: 'alert', name: 'Take an alert', say: 'So that two people do not work on the same one.', start: '/c/' + CHANNELS.alerts, next: 'upgrade',
    end: 'The history under an alert keeps who had it, and since when.', steps: [
      { name: 'Say that you have it', say: 'Nobody has taken this alert. One press tells the others that you are on it.', at: { css: `[data-mid="${SAID.alert}"] .alert-bar .btn.primary` }, done: () => msg(SAID.alert)?.props.alert?.owner === get().me!.id },
      { name: 'Hand it over', say: 'Something else came up? Pass it on, so it does not lie around.', at: { css: `[data-mid="${SAID.alert}"] .alert-bar .btn`, text: 'Hand over' }, done: has('.alert-people button', 'Theo') },
      { name: 'Choose Theo', say: 'It then waits in his Catch up.', at: { css: '.alert-people button', text: 'Theo' }, or: { css: `[data-mid="${SAID.alert}"] .alert-bar .btn`, text: 'Hand over' }, done: () => { const o = msg(SAID.alert)?.props.alert?.owner; return !!o && o !== get().me!.id } },
      { name: 'See that he has it', say: 'The line under the alert names him, and he answers in its thread.', at: { css: `.main [data-mid="${SAID.alert}"] .msg` } },
    ] },
  { id: 'upgrade', name: 'Take an upgrade one step further', say: 'Follow the playbook, then mark the step.', start: '/work/upgrades/' + WORK.upgrade, next: 'find',
    end: 'Idaten keeps the record. It deploys nothing, and no pipeline waits for it.', steps: [
      { name: 'Start the playbook', say: 'GitLab is at 18.4.3 on dev, and the last stop is your turn. The stage names a playbook to follow.', at: { css: '.up-offer .btn' }, done: has('.dialog') },
      { name: 'Start the run', say: 'A run is one time through the playbook. You own it.', at: { css: '.dialog-foot .btn.primary' }, or: { css: '.up-offer .btn' }, done: () => !!run() },
      { name: 'Tick the tasks', say: 'Work through them in order. Each tick is written down with your name and the time.', at: { css: '.panel .wk-task:not(.done) input[type="checkbox"]' }, all: true, done: () => !!seek({ css: '.panel .wk-task.done' }) && gone('.panel .wk-task:not(.done)')() },
      { name: 'Finish the run', say: 'The run is over. The upgrade still waits for your word.', at: { css: '.panel .btn', text: 'Finish run' }, done: has('.dialog-foot .btn', 'Finish run') },
      { name: 'Confirm it', say: 'A finished run keeps its timeline and can be opened again.', at: { css: '.dialog-foot .btn', text: 'Finish run' }, or: { css: '.panel .btn', text: 'Finish run' }, done: has('.panel .up-offer .btn') },
      { name: 'Mark the step', say: 'Nothing is marked by itself. This says that dev is really on the new version.', at: { css: '.panel .up-offer .btn' }, done: gone('.panel .up-offer') },
      { name: 'Go back to the upgrade', say: 'The run links to the upgrade it belongs to.', at: { css: `.panel a[href*="${WORK.upgrade}"]` }, done: at('/work/upgrades/' + WORK.upgrade) },
      { name: 'See whose turn it is', say: 'The line has moved on to test. Everyone in the team sees the same.', at: { css: '.up-line' } },
    ] },
  { id: 'find', name: 'Find something again', say: 'With a few words and a filter.', start: '/search', next: 'sidebar',
    end: 'Ctrl+Shift+F opens the search from anywhere.', steps: [
      { name: 'Search for it', say: 'You remember that Maya wrote about a certificate. Type from:maya certificate and press Enter.', at: { css: '.find-box' }, type: 'from:maya certificate', enter: true, done: () => /certif/i.test(new URLSearchParams(location.search).get('q') ?? '') },
      { name: 'Open the message', say: 'It opens in its channel, with what was said around it.', at: { css: '.main .sh-list-main' }, or: { css: '.find-box' }, done: at('/c/' + CHANNELS.help) },
      { name: 'You are there', say: 'The message is marked for a moment, so that you see which one it was.', at: row(SAID.cert) },
    ] },
  { id: 'sidebar', name: 'Arrange your sidebar', say: 'Put the channels you read every day together.', start: '/c/' + CHANNELS.general, next: 'catch-up', wide: true,
    end: 'You can also drag channels between sections. Only you see the arrangement.', steps: [
      { name: 'Open the menu of a section', say: 'The dots beside a heading appear when you point at it.', at: { css: '[aria-label="Options for Channels"]' }, done: has(ITEM, 'New section') },
      { name: 'Choose New section', say: 'The same menu sorts the section and mutes several channels at once.', at: { css: ITEM, text: 'New section' }, or: { css: '[aria-label="Options for Channels"]' }, done: has('.dialog') },
      { name: 'Give it a name', say: 'Anything that makes sense to you.', at: { css: '.dialog .input' }, type: 'Every morning', done: filled('.dialog .input') },
      { name: 'Create it', say: 'It appears in the sidebar at once.', at: { css: '.dialog-foot .btn.primary' }, done: () => gone('.dialog')() && Object.values(get().sections).flat().length > 1 },
      { name: 'Open the menu of a channel', say: 'Right-click upgrades, or press the dots beside it.', at: { css: `.side-item:has([data-row="${CHANNELS.upgrades}"])` }, done: has(ITEM, 'Move to section') },
      { name: 'Choose Move to section', say: 'Your sections are listed.', at: { css: ITEM, text: 'Move to section' }, or: { css: `.side-item:has([data-row="${CHANNELS.upgrades}"])` }, done: () => !!seek({ css: ITEM, text: newest }) },
      { name: 'Pick your section', say: 'The channel moves there.', at: { css: ITEM, text: newest }, or: { css: ITEM, text: 'Move to section' }, done: () => Object.values(get().sections).flat().some((s) => s.name === newest() && s.channelIds.includes(CHANNELS.upgrades)) },
    ] },
]
