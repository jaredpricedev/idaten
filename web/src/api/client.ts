import { API } from '@/lib/host'
import { answer } from '@/practice/on'
import type { ApiError } from './types'
export class Failure extends Error { constructor(public status: number, public code: string, message: string, public fields: Record<string, string> = {}) { super(message) } }
type Q = Record<string, string | number | boolean | null | undefined>
const url = (path: string, q?: Q) => { const s = new URLSearchParams(); for (const [k, v] of Object.entries(q ?? {})) if (v !== undefined && v !== null && v !== '') s.set(k, String(v)); const t = s.toString(); return API + path + (t ? '?' + t : '') }
let onSignedOut = () => {}
export const setSignedOut = (f: () => void) => { onSignedOut = f }

async function call<T>(method: string, path: string, body?: unknown, q?: Q, signal?: AbortSignal): Promise<T> {
  const made = answer(method, path, q, body); if (made) return made as Promise<T>
  let r: Response
  try { r = await fetch(url(path, q), { method, signal, headers: body !== undefined && !(body instanceof FormData) ? { 'Content-Type': 'application/json' } : {}, body: body === undefined ? undefined : body instanceof FormData ? body : JSON.stringify(body) }) }
  catch (e) { if ((e as Error).name === 'AbortError') throw e; throw new Failure(0, 'offline', 'Cannot reach the server. Check your connection.') }
  if (r.status === 204) return undefined as T
  const data = await r.json().catch(() => null)
  if (!r.ok) { const e = (data as { error?: ApiError })?.error; if (r.status === 401 && path !== '/auth/local') onSignedOut(); throw new Failure(r.status, e?.code ?? 'error', e?.message ?? `The server answered ${r.status}.`, e?.fields) }
  return data as T
}
export const api = {
  get: <T,>(p: string, q?: Q, signal?: AbortSignal) => call<T>('GET', p, undefined, q, signal),
  post: <T = void,>(p: string, body: unknown = {}) => call<T>('POST', p, body), put: <T = void,>(p: string, body: unknown = {}) => call<T>('PUT', p, body),
  patch: <T = void,>(p: string, body: unknown = {}) => call<T>('PATCH', p, body), del: <T = void,>(p: string, body?: unknown) => call<T>('DELETE', p, body), url,
}
export interface List<T> { items: T[]; nextCursor: string }
/** Upload with progress. */
export function upload<T>(path: string, form: FormData, onProgress?: (f: number) => void, signal?: AbortSignal): Promise<T> {
  const made = answer('POST', path, undefined, form); if (made) return made as Promise<T>
  return new Promise((ok, no) => { const x = new XMLHttpRequest(); x.open('POST', API + path); x.responseType = 'json'; x.upload.onprogress = (e) => e.lengthComputable && onProgress?.(e.loaded / e.total)
    x.onload = () => x.status < 300 ? ok(x.response) : no(new Failure(x.status, x.response?.error?.code ?? 'error', x.response?.error?.message ?? 'The upload failed.')); x.onerror = () => no(new Failure(0, 'offline', 'The upload was interrupted. Check your connection and try again.')); signal?.addEventListener('abort', () => { x.abort(); no(new DOMException('', 'AbortError')) }); x.send(form) })
}
