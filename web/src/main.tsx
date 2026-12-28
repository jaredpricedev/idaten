import { createRoot } from 'react-dom/client'
import './styles/base.css'
import { App } from './shell/App'
import { start } from './state/store'
createRoot(document.getElementById('root')!).render(<App />)
void start()
if ('serviceWorker' in navigator && import.meta.env.PROD) navigator.serviceWorker.register('/sw.js').catch(() => {})
