import { host } from '@/lib/host'
import { createRoot } from 'react-dom/client'
import './styles/base.css'
import { App } from './shell/App'
import { start } from './state/store'
// The screen in the address starts loading beside the first request, not after it; the other everyday one when there is time.
const chat = () => import('@/chat'), catchUp = () => import('@/catchup'), here = /^\/(c|m)\//.test(location.pathname) ? chat : catchUp
here().catch(() => {})
const idle = window.requestIdleCallback ?? ((f: () => void) => setTimeout(f, 1500)); idle(() => { void Promise.all([chat(), catchUp()]).catch(() => {}) }, { timeout: 5000 })
createRoot(document.getElementById('root')!).render(<App />)
void start()
if (!host && 'serviceWorker' in navigator && import.meta.env.PROD) navigator.serviceWorker.register('/sw.js').catch(() => {})
