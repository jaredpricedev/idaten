// What goes with a message being written, kept per channel or thread so that moving around loses nothing.
import { create } from 'zustand'
import { upload } from '@/api/client'
import type { FileInfo, ID, Message } from '@/api/types'
import { bytes } from '@/lib/bytes'
import { get } from '@/state/store'

export interface Up { id: string; name: string; size: number; progress: number; error?: string; file?: FileInfo; preview?: string; raw: File; stop: AbortController }
export interface Extras { ups: Up[]; priority: Message['priority']; ack: boolean; persistent: boolean; burn: number | null; broadcast: boolean }
export const NONE: Extras = { ups: [], priority: '', ack: false, persistent: false, burn: null, broadcast: false }
export const useExtras = create<Record<string, Extras>>(() => ({}))
export const setExtras = (k: string, p: Partial<Extras>) => useExtras.setState((s) => ({ [k]: { ...(s[k] ?? NONE), ...p } }))
const patchUp = (k: string, id: string, p: Partial<Up>) => useExtras.setState((s) => (s[k] ? { [k]: { ...s[k], ups: s[k].ups.map((u) => (u.id === id ? { ...u, ...p } : u)) } } : {}))

export function addFiles(k: string, channelId: ID, files: File[]) {
  const max = get().settings?.maxUploadBytes ?? 0; const room = 20 - (useExtras.getState()[k]?.ups.length ?? 0)
  const ups = files.slice(0, Math.max(0, room)).map((raw): Up => ({ id: crypto.randomUUID(), name: raw.name || 'pasted.png', size: raw.size, progress: 0, raw, stop: new AbortController(), preview: /^image\/(png|jpeg|gif|webp|avif)$/.test(raw.type) ? URL.createObjectURL(raw) : undefined, error: max && raw.size > max ? `Larger than the ${bytes(max)} limit` : undefined }))
  setExtras(k, { ups: [...(useExtras.getState()[k]?.ups ?? []), ...ups] }); for (const u of ups) if (!u.error) void start(k, channelId, u)
  return files.length > room ? 'A message can carry at most 20 files.' : ''
}
async function start(k: string, channelId: ID, u: Up) {
  const f = new FormData(); f.append('file', u.raw, u.name)
  try { const file = await upload<FileInfo>('/files?channelId=' + channelId, f, (progress) => patchUp(k, u.id, { progress }), u.stop.signal); patchUp(k, u.id, { file, progress: 1 }) }
  catch (e) { if ((e as Error).name !== 'AbortError') patchUp(k, u.id, { error: (e as Error).message }) }
}
export function retryUp(k: string, channelId: ID, u: Up) { const n = { ...u, error: undefined, progress: 0, stop: new AbortController() }; patchUp(k, u.id, n); void start(k, channelId, n) }
export function dropUp(k: string, u: Up) { u.stop.abort(); if (u.preview) URL.revokeObjectURL(u.preview); setExtras(k, { ups: useExtras.getState()[k].ups.filter((x) => x.id !== u.id) }) }
export function clearExtras(k: string) { for (const u of useExtras.getState()[k]?.ups ?? []) if (u.preview) URL.revokeObjectURL(u.preview); setExtras(k, NONE) }
