// The words for who can read a channel. Plain functions, so the wording can be tested.
import type { Audience } from '@/api/types'

const people = (n: number) => (n === 1 ? '1 person' : `${n.toLocaleString('en')} people`)

/** The line above the message box, in three parts so that only a long team name is ever cut short. */
export function audienceLine(a: Audience): { lead: string; name: string; tail: string } {
  const guests = a.guestCount === 0 || a.people < 2 ? '' : a.guestCount === 1 ? ', 1 of them a guest' : `, ${a.guestCount.toLocaleString('en')} of them guests`
  // Only a public channel has teams whose people can walk in; without them, membership is the only way.
  if (!a.teams.length) return { lead: a.people === 1 ? 'Only you can read this' : `Only the ${a.people.toLocaleString('en')} members can read this`, name: '', tail: guests }
  if (a.teams.length > 1) return { lead: `${people(a.people)} in ${a.teams.length} teams can read this`, name: '', tail: guests }
  return { lead: `${people(a.people)} in `, name: a.teams[0].name, tail: ' can read this' + guests }
}

export const lineText = (a: Audience) => { const l = audienceLine(a); return l.lead + l.name + l.tail }

/** Who gets in, and how. */
export function audienceRule(a: Audience): string {
  if (!a.teams.length) return a.people === 1 ? 'Only members can open this channel, and you are the only one.' : `Only members can open this channel. There are ${a.people.toLocaleString('en')}.`
  const from = a.teams.length === 1 ? `Anyone in ${a.teams[0].name}` : 'Anyone in these teams'
  return `${from} can open this channel without being invited. A guest has to be added.`
}

const list = (names: string[]) => (names.length < 2 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`)

/** An open team lets people in without anybody inviting them, so its count can grow by itself. */
export function audienceOpen(a: Audience, rule: boolean): string {
  const open = a.teams.filter((t) => t.open).map((t) => t.name), who = rule ? 'anybody here who meets the access rule' : 'anybody here'
  if (!open.length) return ''
  return open.length === 1 ? `${open[0]} is an open team, so ${who} can join it and read this.` : `${list(open)} are open teams, so ${who} can join one of them and read this.`
}

/** What administrators can do that the count does not show. */
export function audienceAdmins(a: Audience): string[] {
  const out: string[] = []
  if (a.auditors) out.push('Server administrators and compliance officers can export these messages without being counted. This is recorded.')
  // They can get in either way: into any team, or into a private channel through a group.
  out.push(a.teams.length ? 'Administrators who manage teams can join any team.' : 'A server administrator can add themselves, and is then counted.')
  return out
}

/** What the team rows do not say by themselves: overlap between teams, and how many have joined. */
export function audienceNotes(a: Audience, rule: boolean): string[] {
  const out: string[] = []
  if (a.teams.length > 1) out.push(`Each person is counted once: ${people(a.people)} in all.`)
  if (a.teams.length) out.push(a.members === a.people ? (a.people === 1 ? 'That one person is a member of the channel.' : 'All of them are members of the channel.') : `${a.members.toLocaleString('en')} of them ${a.members === 1 ? 'is a member' : 'are members'} of the channel.`)
  if (rule) out.push('This channel has an access rule. Only people who meet it are counted.')
  return out
}
