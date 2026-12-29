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

/** What the team rows do not say by themselves: overlap between teams, and how many have joined. */
export function audienceNotes(a: Audience, rule: boolean): string[] {
  const out: string[] = []
  if (a.teams.length > 1) out.push(`Each person is counted once, so the total is ${a.people.toLocaleString('en')}.`)
  if (a.teams.length) out.push(a.members === a.people ? (a.people === 1 ? 'That one person is a member of the channel.' : 'All of them are members of the channel.') : `${a.members.toLocaleString('en')} of them ${a.members === 1 ? 'is a member' : 'are members'} of the channel.`)
  if (rule) out.push('This channel has an access rule. Only people who meet it are counted.')
  return out
}
