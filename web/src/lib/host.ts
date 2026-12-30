// Idaten can live inside another page: the host opens a blank frame, sets __idatenHost on its own window and loads the
// interface into the frame. The frame keeps Idaten's own addresses (/c/…, /work), so only what leaves it goes through here.
type Socket = Pick<WebSocket, 'readyState' | 'send' | 'close' | 'onmessage' | 'onclose'>
export interface Host {
  api: string // where /api/v1 is reached, without a slash at the end
  base: string // the address people see for the app, such as /a/quirk-quirk-app/chat
  start: string // the path to open first
  dark: () => boolean
  live: (since: number) => Socket
  moved: (path: string) => void // the address inside the frame changed
  open: (path: string) => void // load the interface again at this path
  leave: () => void // sign out of the host
}
const find = (): Host | undefined => { try { return typeof window !== 'undefined' && window.frameElement ? (window.parent as unknown as { __idatenHost?: Host }).__idatenHost : undefined } catch { return undefined } }
export const host = find()
export const API = (host?.api ?? '') + '/api/v1'
/** The full address of a path in the app, for a link that leaves it. */
export const address = (path: string) => (typeof location === 'undefined' ? 'http://localhost' : location.origin) + (host?.base ?? '') + path
export const reload = () => { if (host) host.open(location.pathname + location.search); else location.reload() }
export const visit = (path: string) => { if (host) host.open(path); else location.assign(path) }
if (host) {
  history.replaceState(null, '', host.start)
  for (const e of ['popstate', 'pushState', 'replaceState']) addEventListener(e, () => host.moved(location.pathname + location.search + location.hash))
}
