// Idaten can live inside another page: the host opens a blank frame, sets __idatenHost on its own window and loads the
// interface into the frame. The frame keeps Idaten's own addresses (/c/…, /work), so only what leaves it goes through here.
type Socket = Pick<WebSocket, 'readyState' | 'send' | 'close' | 'onmessage' | 'onclose'>
export interface Host {
  api: string // where /api/v1 is reached, without a slash at the end
  base: string // the address people see for the app, such as /a/idaten-idaten-app/chat
  start: string // the path to open first
  state?: unknown
  dark: () => boolean
  live: (since: number) => Socket
  push: (path: string, state: unknown) => void // the host keeps the history: browsers reload a frame that began blank when it goes back
  replace: (path: string, state: unknown) => void
  back: () => void
  onBack?: (path: string, state: unknown) => void // set here; the host calls it when its own history moves inside the app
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
  const at = host, own = history.replaceState.bind(history), here = () => location.pathname + location.search + location.hash
  own(at.state ?? null, '', at.start)
  history.pushState = (state, _, url) => { own(state, '', url); at.push(here(), state) }
  history.replaceState = (state, _, url) => { own(state, '', url); at.replace(here(), state) }
  history.back = () => at.back()
  at.onBack = (path, state) => { own(state, '', path); dispatchEvent(new PopStateEvent('popstate', { state })) }
}
