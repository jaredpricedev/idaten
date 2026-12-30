import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { CatchUp, Message, MessagePage, RunDetail, Saved, Upgrade, UpgradeBoard } from '@/api/types'
import { on } from '@/state/socket'
import { CHANNELS, SAID, TEAM, WORK } from './ids'
import { MADE_UP, isMadeUp } from './on'
import { create } from './server'

const files = import.meta.glob(['../**/*.ts', '../**/*.tsx', '!../**/*.test.ts', '!./**', '!../admin/**', '!../calls/**'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const fresh = (live = false) => create({ me: { username: 'sam', displayName: 'Sam Hill' }, settings: null, live })
const ask = <T,>(s: ReturnType<typeof fresh>, method: string, path: string, body?: unknown, q?: Record<string, string>) => s.handle(method, path, q, body) as Promise<T>

describe('the practice team', () => {
  it('answers everything the screens read', async () => {
    const s = fresh(), left: string[] = []
    // Every GET in the code, with an id that fits put in for the variable parts.
    const calls = new Set(Object.values(files).flatMap((f) => [...f.matchAll(/api\.get(?:<[^(]*>)?\((?:`([^`]+)`|'([^']+)'( \+)?)/g)].map((m) => m[1] ?? m[2] + (m[3] ? '${x}' : ''))))
    expect(calls.size).toBeGreaterThan(50)
    const fits: [RegExp, string][] = [[/^\/channels\//, CHANNELS.help], [/^\/messages\//, SAID.runners], [/^\/teams\//, TEAM], [/^\/users\//, MADE_UP + '000000000011'], [/^\/boards\//, WORK.board], [/^\/runs\//, WORK.run], [/^\/playbooks\//, WORK.playbook], [/^\/upgrades\//, WORK.upgrade], [/^\/pages\//, WORK.page], [/^\/jira\/projects\//, 'DEMO'], [/^\/jira\/issues\//, 'DEMO-101']]
    const known = /^\/(admin|groups|bots|me\/terms)|\/versions\/|\/export/ // nothing on the practice screens leads to these
    for (const c of calls) { if (known.test(c)) continue; const p = c.replace(/\$\{[^}]*\}/g, fits.find(([r]) => r.test(c))?.[1] ?? 'x'); await ask(s, 'GET', p.split('?')[0]).catch((e: Error) => left.push(`${c}: ${e.message}`)) }
    expect(left).toEqual([])
  })
  it('refuses what it does not know, in words', async () => { await expect(ask(fresh(), 'POST', '/admin/exports')).rejects.toThrow('practice space') })
  it('has ids that no real thing can have', async () => {
    const b = await ask<{ channels: { id: string }[]; users: { id: string }[]; teams: { id: string }[] }>(fresh(), 'GET', '/bootstrap')
    for (const x of [...b.channels, ...b.users, ...b.teams]) expect(isMadeUp(x.id)).toBe(true)
    expect(isMadeUp('01a2c04d-63e7-7310-9cd1-0c3250dc002f')).toBe(false); expect(isMadeUp(null)).toBe(false)
  })
  it('gives each its own copy, so a screen cannot change what the next one reads', async () => {
    const s = fresh(); const a = await ask<Message>(s, 'GET', '/messages/' + SAID.stay); a.body = 'changed'; expect((await ask<Message>(s, 'GET', '/messages/' + SAID.stay)).body).not.toBe('changed')
  })
})

describe('what a person does there', () => {
  beforeEach(() => { vi.useFakeTimers() }); afterEach(() => { vi.useRealTimers() })
  it('clears an entry of Catch up and brings it back', async () => {
    const s = fresh(), waits = async () => (await ask<CatchUp>(s, 'GET', '/catch-up')).items.some((i) => 'message' in i && i.message.id === SAID.dm)
    expect(await waits()).toBe(true); await ask(s, 'POST', '/catch-up/done', { messageIds: [SAID.dm] }); expect(await waits()).toBe(false)
    await ask(s, 'POST', '/catch-up/done', { messageIds: [SAID.dm], undo: true }); expect(await waits()).toBe(true)
  })
  it('keeps the bookmark after a reply and reminds only about unanswered messages', async () => {
    const s = fresh(), waiting = async () => (await ask<{ items: Saved[] }>(s, 'GET', '/saved', undefined, { followUps: 'true' })).items
    const due = async () => (await ask<CatchUp>(s, 'GET', '/catch-up')).items.flatMap((i) => i.type === 'reminder' ? [i.message.id] : [])
    const remindAt = new Date(Date.now() + 60000).toISOString()
    for (const id of [SAID.dm, SAID.runners]) await ask(s, 'PUT', `/messages/${id}/saved`, { remindAt, ifNoReply: true })
    expect(await waiting()).toHaveLength(2)
    await ask(s, 'POST', '/practice/reply', { id: SAID.dm })
    expect((await waiting()).map((x) => x.message.id)).toEqual([SAID.runners])
    expect((await ask<{ items: Saved[] }>(s, 'GET', '/saved')).items.find((x) => x.message.id === SAID.dm)?.remindAt).toBeNull()
    vi.advanceTimersByTime(60000)
    expect(await waiting()).toHaveLength(0)
    expect(await due()).toEqual([SAID.runners])
    await ask(s, 'POST', '/catch-up/done', { messageIds: [SAID.runners] })
    expect(await due()).toEqual([])
    await ask(s, 'POST', '/catch-up/done', { messageIds: [SAID.runners], undo: true })
    expect(await due()).toEqual([SAID.runners])
  })
  it('settles a question, and its thread says so', async () => {
    const s = fresh(); await ask(s, 'PUT', `/messages/${SAID.answer}/mark`, { kind: 'answer' })
    expect((await ask<MessagePage>(s, 'GET', `/channels/${CHANNELS.help}/messages`)).answers?.[SAID.runners]?.id).toBe(SAID.answer)
    await ask(s, 'DELETE', `/messages/${SAID.answer}/mark`); expect((await ask<MessagePage>(s, 'GET', `/channels/${CHANNELS.help}/messages`)).answers).toEqual({})
  })
  it('moves a message with a note where it was', async () => {
    const s = fresh(), ids = async (c: string) => (await ask<MessagePage>(s, 'GET', `/channels/${c}/messages`)).messages
    await ask(s, 'POST', '/messages/move', { messageIds: [SAID.vpn], channelId: CHANNELS.network, note: true })
    expect((await ids(CHANNELS.network)).at(-1)!.id).toBe(SAID.vpn); expect((await ids(CHANNELS.help)).map((m) => m.id)).not.toContain(SAID.vpn); expect((await ids(CHANNELS.help)).at(-1)!.kind).toBe('system')
  })
  it('takes an upgrade from the playbook to the next stage', async () => {
    const s = fresh(), at = async () => (await ask<UpgradeBoard>(s, 'GET', `/teams/${TEAM}/upgrades`)).upgrades[0]; const step = (u: Upgrade) => u.steps.find((x) => x.id === u.currentId)!
    let u = await at(); expect(step(u).offer).toBe('start'); const r = await ask<RunDetail>(s, 'POST', `/upgrades/${u.id}/runs`, { step: u.currentId, name: 'Try' })
    expect(step(await at()).offer).toBe(''); for (const x of r.tasks) await ask(s, 'PATCH', '/run-tasks/' + x.id, { state: 'done' }); await ask(s, 'POST', `/runs/${r.id}/finish`)
    u = await at(); expect(step(u).offer).toBe('confirm'); expect((await ask<RunDetail>(s, 'GET', '/runs/' + r.id)).upgrade?.offer).toBe(true)
    await ask(s, 'POST', `/upgrades/${u.id}/events`, { action: 'done', step: u.currentId }); expect(step(await at()).stageId).toBe('test')
  })
  it('hears from the others only where something is meant to happen', async () => {
    const heard: string[] = [], offs = ['message.acked', 'message.new'].map((t) => on(t, () => heard.push(t)))
    for (const live of [true, false]) { heard.length = 0; const s = fresh(live); const p = ask(s, 'POST', `/channels/${CHANNELS.incidents}/messages`, { body: 'Read this', ackRequested: true }); await vi.advanceTimersByTimeAsync(6000); await p; expect(heard.filter((t) => t === 'message.acked').length).toBe(live ? 3 : 0) }
    offs.forEach((f) => f())
  })
})
