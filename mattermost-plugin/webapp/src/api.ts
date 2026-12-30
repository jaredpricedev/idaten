// Talking to the server, the little state the panel shares, and people's names.
import React, { useCallback, useEffect, useRef, useState } from 'react'
import { useSelector } from 'react-redux'

export const PLUGIN_ID = 'com.jaredpricedev.upgrades'

export class ApiError extends Error {
  constructor(message: string, readonly code = '', readonly fields: Record<string, string> = {}) { super(message) }
}

async function request<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
  const csrf = /(?:^|;\s*)MMCSRF=([^;]*)/.exec(document.cookie)?.[1] ?? ''
  let res: Response
  try {
    res = await fetch((window.basename || '') + path, { method, credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest', 'X-CSRF-Token': csrf, ...(body === undefined ? {} : { 'Content-Type': 'application/json' }) }, body: body === undefined ? undefined : JSON.stringify(body) })
  } catch { throw new ApiError('The server cannot be reached. Check your connection and try again.') }
  const j = await res.json().catch(() => null)
  if (!res.ok || j === null) {
    const e = j?.error ?? j // the plugin wraps its errors, Mattermost does not
    throw new ApiError(e?.message || `The server answered with status ${res.status}.`, e?.code, e?.fields)
  }
  return j as T
}
const BASE = `/plugins/${PLUGIN_ID}/api/v1`
export const api = <T>(path: string, method?: string, body?: unknown) => request<T>(BASE + path, method, body)
export const mattermost = <T>(path: string, body?: unknown) => request<T>('/api/v4' + path, body === undefined ? 'GET' : 'POST', body)
export const asError = (e: unknown) => (e instanceof ApiError ? e : new ApiError(e instanceof Error ? e.message : String(e)))

// ───── small shared stores
function channel<T>() {
  const all = new Set<(v: T) => void>()
  return { emit: (v: T) => all.forEach((f) => f(v)), on: (f: (v: T) => void) => { all.add(f); return () => { all.delete(f) } } }
}
const useRender = () => { const [, set] = useState(0); return useCallback(() => set((n) => n + 1), []) }

export interface Nav { tab: 'upgrades' | 'tickets'; upgrade: string; ticket: string; ended: boolean; back?: Nav }
const start: Nav = { tab: 'upgrades', upgrade: '', ticket: '', ended: false }
let nav = start
const moved = channel<void>()
export const go = (p: Partial<Nav>) => { nav = { ...nav, ...p }; moved.emit() }
/** Opened from outside the panel: there is nothing to go back to. */
export const show = (p: Partial<Nav>) => go({ ...start, ...p, back: undefined })
export const openTicket = (ticket: string) => go({ tab: 'tickets', ticket, back: nav })
export function useNav(): Nav { const render = useRender(); useEffect(() => moved.on(render), [render]); return nav }

/** The server said something changed, or the connection came back. An empty value means everything. */
export const changes = channel<{ teamId?: string; upgradeId?: string }>()

/** Loads, and loads again on a change. What is shown stays until the new answer is in, so nothing typed is lost. */
export function useLoad<T>(key: string, load: () => Promise<T>, concerns: (c: { teamId?: string; upgradeId?: string }, data?: T) => boolean = () => true) {
  const [state, setState] = useState<{ key: string; data?: T; error?: ApiError }>({ key })
  const latest = useRef({ key, load, concerns, data: state.data }); latest.current = { key, load, concerns, data: state.key === key ? state.data : undefined }
  const seq = useRef(0)
  const reload = useCallback(async () => {
    const mine = ++seq.current, k = latest.current.key
    try { const data = await latest.current.load(); if (mine === seq.current) setState({ key: k, data }) }
    catch (e) { if (mine === seq.current) setState((o) => ({ key: k, data: o.key === k ? o.data : undefined, error: asError(e) })) }
  }, [])
  useEffect(() => { void reload() }, [key, reload])
  useEffect(() => changes.on((c) => { if (latest.current.concerns(c, latest.current.data)) void reload() }), [reload])
  const set = useCallback((f: (d: T) => T) => { seq.current++; setState((o) => (o.data === undefined ? o : { key: o.key, data: f(o.data) })) }, [])
  return { data: state.key === key ? state.data : undefined, error: state.key === key ? state.error : undefined, reload, set }
}

/** What somebody typed, kept while the panel is closed or shows something else. */
const drafts = new Map<string, unknown>()
export function useDraft<T>(key: string, initial: T): [T, (v: T) => void, (k?: string) => void] {
  const render = useRender()
  return [drafts.has(key) ? (drafts.get(key) as T) : initial, (v) => { drafts.set(key, v); render() }, (k = key) => { drafts.delete(k); render() }]
}

export function useNow(): number {
  const [now, set] = useState(Date.now)
  useEffect(() => { const t = setInterval(() => set(Date.now()), 30000); return () => clearInterval(t) }, [])
  return now
}

export function useDebounced(value: string): string {
  const [v, set] = useState(value)
  useEffect(() => { const t = setTimeout(() => set(value), 250); return () => clearTimeout(t) }, [value])
  return v
}

// ───── people
export interface User { id: string; username: string; first_name?: string; last_name?: string; nickname?: string; roles?: string }
const cache = new Map<string, User>()
const asked = new Set<string>()
const named = channel<void>()
export const fullName = (u: User) => u.nickname || [u.first_name, u.last_name].filter(Boolean).join(' ') || u.username
export const remember = (l: User[]) => { l.forEach((u) => cache.set(u.id, u)); named.emit() }

/** Names for these ids: from Mattermost's own store, and the ones it does not have yet from the server. */
export function useNames(ids: (string | undefined)[]): (id: string) => string {
  const profiles = useSelector((s) => s.entities.users.profiles) as Record<string, User>
  const render = useRender(); useEffect(() => named.on(render), [render])
  const missing = [...new Set(ids)].filter((id): id is string => !!id && !profiles[id] && !cache.has(id) && !asked.has(id))
  React.useEffect(() => {
    if (!missing.length) return
    missing.forEach((id) => asked.add(id))
    mattermost<User[]>('/users/ids', missing).then(remember, () => missing.forEach((id) => asked.delete(id)))
  }, [missing.join()]) // eslint-disable-line react-hooks/exhaustive-deps
  return (id) => { const u = profiles[id] ?? cache.get(id); return u ? fullName(u) : 'Somebody' }
}
