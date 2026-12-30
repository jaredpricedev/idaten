import { lazy, memo, Suspense } from 'react'
import { useStore } from '@/state/store'
import './landscape.css'

// A small, local print for each place. An id survives a rename and always
// produces the same landscape, including in the Catch up preview.
export type Scene = 'summit' | 'harbour' | 'valley'
function sceneFor(id: string): Scene {
  let seed = 0
  for (const ch of id) seed = (seed * 31 + ch.charCodeAt(0)) >>> 0
  return (['summit', 'harbour', 'valley'] as const)[seed % 3]
}

// Keep the extra artwork and local solar clock out of the default bundle.
// A failed optional download must not interrupt a conversation.
const Ultra = lazy(() => import('./UltraLandscape').catch(() => ({ default: Print })))
export const Landscape = memo(function Landscape({ place, scene, banner }: { place?: string; scene?: Scene; banner?: boolean }) {
  const enabled = useStore((s) => s.me?.prefs.landscapes !== false)
  const ultra = useStore((s) => !!s.me?.prefs.ultra && !s.me.prefs.incidentMode)
  if (!enabled || (banner && !ultra)) return null
  const view = scene ?? sceneFor(place ?? '')
  if (!ultra) return <Print view={view} />
  const art = <Suspense fallback={<Print view={view} />}><Ultra view={view} /></Suspense>
  return banner ? <div className="ultra-banner" aria-hidden>{art}</div> : art
})

function Print({ view }: { view: Scene }) {
  return <svg className="landscape" viewBox="0 0 320 88" aria-hidden="true" focusable="false">
    <g className="sky-light"><circle cx="224" cy="34" r="23" fill="var(--sun)" />
      <path d="M178 31h40m-16 5h24m22-13h25M70 27h20m-44 4h32" stroke="var(--sky)" strokeWidth="2" strokeLinecap="round" /></g>
    <g className="sky-dark" fill="var(--sun)"><path d="M221 9a21 21 0 1 0 28 27A22 22 0 0 1 221 9Z" />
      <path d="m292 22 1 4 4 1-4 1-1 4-1-4-4-1 4-1zm-160-9 1 3 3 1-3 1-1 3-1-3-3-1 3-1z" />
      <circle cx="67" cy="25" r="1.6" /><circle cx="189" cy="29" r="1.3" /><circle cx="262" cy="15" r="1.4" /></g>
    <path d="m0 48 26-9 21 5 29-9 30 10 33-7 36 13 24-4 26 9 41-15 22 2 32-11v56H0Z" fill="var(--far)" />
    {view === 'summit' ? <Summit /> : view === 'harbour' ? <Harbour /> : <Valley />}
    <path className="sky-light" transform={view === 'harbour' ? 'translate(54 0)' : undefined} d="M54 20q6 0 9 4 3-6 10-7m19 4q5-1 8 2 2-4 7-5m-25-7q3 0 5 2 2-3 6-4" fill="none" stroke="var(--near)" strokeWidth="1.8" strokeLinecap="round" />
  </svg>
}

function Summit() {
  return <>
    <path fill="var(--mid)" d="m0 66 61-12 43-17 18 8 37-29 21 11 24 20 31 12 50 3 35-7v33H0Z" />
    <path fill="var(--far)" d="m159 16 21 11 24 20 31 12-59-13-15-11-12 6Z" />
    <path fill="var(--snow)" d="m129 40 30-24 21 11 15 13-19-8 2 6-17-11-8 10 1-8-13 11 2-6Z" />
    <path fill="var(--near)" d="M0 34q42 5 85 28t95 26H0Zm320 9-58 10-92 35h150Z" />
    <path fill="var(--deep)" d="M0 66q41-4 88 12l60 10H0Zm320-6-60 15-63 13h123Z" />
    <Grove />
  </>
}

function Harbour() {
  return <>
    <path fill="var(--mid)" d="m0 41 32 5 41 12 30 2 22 8H0Zm320-4-35 5-30 11-33 6-16 6h114Z" />
    <path fill="var(--far)" d="M0 65h320v23H0Z" />
    <path stroke="var(--sky)" strokeWidth="2" strokeLinecap="round" d="M205 68h31m-18 5h44m-64 4h23m-79 5h17m-74-9h38" />
    <path fill="var(--near)" d="m0 52 62 6 34 12H0Zm320 1-38 10-22 1-26 8h86Z" />
    <g fill="var(--deep)">
      <path d="M0 71q43-12 91 6l50 11H0Zm320-5-82 22h82ZM47 72l5-38h11l5 38ZM47 30l10-8 11 8Zm2 5h17v3H49Z" />
      <path fill="var(--sun)" d="M53 31h9v4h-9Z" /><path fill="var(--snow)" d="M52 40h11l1 7H51Zm-2 15h15l1 7H49Z" />
      <path d="M166 73h22l-4 4h-14Zm10-16v14h-10Z" />
    </g>
  </>
}

function Valley() {
  return <>
    <path fill="var(--mid)" d="M0 39q57-15 134 13t186 8v28H0Z" />
    <path fill="var(--near)" d="M320 38q-48-5-102 15T98 73L0 69v19h320Z" />
    <path fill="var(--sky)" d="M173 59q57 4 2 11t8 18h-69q-18-9 46-17t13-12Z" />
    <path fill="var(--deep)" d="M0 55q57-2 134 16L48 88H0Zm320 5q-63 0-126 28h126Z" />
    <Grove />
  </>
}

function Grove() {
  return <path fill="var(--deep)" d="m14 73 8-22 7 22Zm15 0 11-34 10 34Zm17 2 7-19 7 19Zm211 5 7-20 6 20Zm13-4 10-28 9 28Zm16-1 7-23 8 23Zm12-6 10-33 10 33Z" />
}
