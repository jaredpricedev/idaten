// Page changes that have not reached the server yet, kept in IndexedDB so they survive a reload.
// Every call is allowed to fail (private window, full disk): editing then carries on from memory only.
const DB = 'idaten-pages', STORE = 'updates'
export interface Unsent { key?: number; owner: string; data: Uint8Array }

let db: Promise<IDBDatabase> | null = null
function open() {
  db ??= new Promise<IDBDatabase>((ok, no) => {
    const r = indexedDB.open(DB, 1)
    r.onupgradeneeded = () => r.result.createObjectStore(STORE, { keyPath: 'key', autoIncrement: true }).createIndex('owner', 'owner')
    r.onsuccess = () => ok(r.result)
    r.onerror = () => no(r.error)
  })
  return db
}
const done = <T,>(r: IDBRequest<T>) => new Promise<T>((ok, no) => { r.onsuccess = () => ok(r.result); r.onerror = () => no(r.error) })
const store = async (mode: IDBTransactionMode) => (await open()).transaction(STORE, mode).objectStore(STORE)

/** owner is "userId:pageId", so people sharing a browser never send each other's edits. */
export async function keep(owner: string, data: Uint8Array): Promise<number | undefined> {
  try { return (await done((await store('readwrite')).add({ owner, data }))) as number } catch { return undefined }
}
export async function unsent(owner: string): Promise<Unsent[]> {
  try { return await done((await store('readonly')).index('owner').getAll(owner)) as Unsent[] } catch { return [] }
}
export async function drop(keys: number[]) {
  try { const s = await store('readwrite'); for (const k of keys) s.delete(k) } catch { /* sent again next time, which is harmless */ }
}
