import { describe, expect, it } from 'vitest'
import type { Audience } from '@/api/types'
import { audienceAdmins, audienceNotes, audienceOpen, audienceRule, lineText } from './audience'

const team = (name: string, people: number, home = true, open = false) => ({ id: name, name, people, home, open })
const a = (over: Partial<Audience>): Audience => ({ people: 12, members: 12, teams: [], guests: [], guestCount: 0, users: [], auditors: false, ...over })

describe('who can read, in words', () => {
  it('says members only where nobody can walk in', () => {
    expect(lineText(a({}))).toBe('Only the 12 members can read this')
    expect(lineText(a({ people: 1, members: 1 }))).toBe('Only you can read this')
    expect(lineText(a({ guestCount: 1 }))).toBe('Only the 12 members can read this, 1 of them a guest')
  })
  it('names the one team of a public channel, and counts guests', () => {
    expect(lineText(a({ people: 48, teams: [team('Platform', 46)], guestCount: 2 }))).toBe('48 people in Platform can read this, 2 of them guests')
    expect(lineText(a({ people: 1, members: 1, teams: [team('Platform', 1)] }))).toBe('1 person in Platform can read this')
  })
  it('counts the teams of a shared channel', () => {
    expect(lineText(a({ people: 5140, teams: [team('A', 4000), team('B', 900, false), team('C', 300, false)] }))).toBe('5,140 people in 3 teams can read this')
  })
  it('explains overlap, membership and an access rule', () => {
    const shared = a({ people: 7, members: 3, teams: [team('ops', 5), team('net', 3, false)] })
    expect(audienceRule(shared)).toBe('Anyone in these teams can open this channel without being invited. A guest has to be added.')
    expect(audienceNotes(shared, true)).toEqual(['Each person is counted once: 7 people in all.', '3 of them are members of the channel.', 'This channel has an access rule. Only people who meet it are counted.'])
    expect(audienceNotes(a({}), false)).toEqual([])
  })
  it('warns of open teams', () => {
    expect(audienceOpen(a({ teams: [team('ops', 5, true, true), team('net', 3, false)] }), false)).toBe('ops is an open team, so anybody here can join it and read this.')
    expect(audienceOpen(a({ teams: [team('ops', 5, true, true), team('net', 3, false, true)] }), true)).toBe('ops and net are open teams, so anybody here who meets the access rule can join one of them and read this.')
    expect(audienceOpen(a({ teams: [team('ops', 5)] }), false)).toBe('')
  })
  it('says what administrators can do without being counted', () => {
    expect(audienceAdmins(a({ teams: [team('ops', 5)], auditors: true }))).toEqual(['Server administrators and compliance officers can export these messages without being counted. This is recorded.', 'Administrators who manage teams can join any team.'])
    expect(audienceAdmins(a({}))).toEqual(['A server administrator can add themselves, and is then counted.'])
  })
})
