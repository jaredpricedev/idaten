import { useEffect, useId, useState, type CSSProperties } from 'react'
import { useStore } from '@/state/store'
import { daylight } from './daylight'
import type { Scene } from './Landscape'

// Draw once. Each layer travels as a unit, even in the large harbour print.
const stars = Array.from({ length: 43 }, (_, i) => {
  const x = 11 + 137 * i % 791, y = 7 + 29 * i % 93
  return i % 7 ? 'M' + x + ' ' + y + 'h.5' : ''
}).join('')
const glints = Array.from({ length: 11 }, (_, i) => 'M' + (535 + 17 * i % 32) + ' ' + (132 + 4 * i) + 'h' + (8 + 13 * i % 22)).join('')
const trees = Array.from({ length: 80 }, (_, i) => {
  const x = 29 * i % 179, h = 16 + i * 73 % 33
  return 'M' + x + ' ' + (138 + x / 4 - h) + 'l' + (-h / 5) + ' ' + h + 'h' + (h / 2.5) + 'Z'
}).join('')

export default function UltraLandscape({ view }: { view: Scene }) {
  const id = useId(), zone = useStore((s) => s.me?.timezone) || Intl.DateTimeFormat().resolvedOptions().timeZone
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const refresh = () => { if (!document.hidden) setNow(new Date()) }
    const timer = window.setInterval(refresh, 300_000)
    document.addEventListener('visibilitychange', refresh)
    return () => { clearInterval(timer); document.removeEventListener('visibilitychange', refresh) }
  }, [])
  const { daylight: day, twilight, rising } = daylight(now, zone)
  const colour = { '--day': day * 100 + '%', '--warm': twilight * 100 + '%', '--horizon': rising ? '#ffb992' : '#ee9388' } as CSSProperties
  const fill = (name: string) => 'url(#' + id + name + ')'
  return <svg aria-hidden="true" focusable="false" className="landscape panorama" style={colour} viewBox="0 0 800 190" preserveAspectRatio="xMidYMid slice">
    <defs>
      <linearGradient id={id + 'sky'} x2="0" y2="1">
        <stop stopColor="var(--zenith)" /><stop offset=".61" stopColor="var(--haze)" /><stop offset="1" stopColor="var(--mist)" />
      </linearGradient>
      <linearGradient id={id + 'water'} x2="0" y2="1">
        <stop stopColor="var(--water)" /><stop offset="1" stopColor="var(--mid)" />
      </linearGradient>
      <linearGradient id={id + 'beam'}>
        <stop stopColor="#ffdeaa" stopOpacity=".7" /><stop offset="1" stopColor="#ffdeaa" stopOpacity="0" />
      </linearGradient>
      <linearGradient id={id + 'curtain'} x1=".48" y1="1" x2=".6" y2="0">
        <stop stopColor="#65d7ba" stopOpacity=".55" /><stop offset="1" stopColor="#57accc" stopOpacity="0" />
      </linearGradient>
      <radialGradient id={id + 'shine'}>
        <stop stopColor="#ffdeaa" stopOpacity=".85" /><stop offset="1" stopColor="#ffdeaa" stopOpacity="0" />
      </radialGradient>
    </defs>
    <rect width="800" height="190" fill={fill('sky')} />
    <g opacity={1 - day}>
      <path d={stars} stroke="#f0faff" strokeWidth="1.7" strokeLinecap="round" />
      <path className="pan-stars" d="m78 46 1-4 1 4 4 1-4 1-1 4-1-4-4-1Zm167-31 2 4 4 1-4 1-2 4-1-4-4-1 4-1Zm180 15 1-4 1 4 4 1-4 1-1 4-1-4-4-1Zm244 24 1-4 1 4 4 1-4 1-1 4-1-4-4-1Zm68-35 1-4 1 4 4 1-4 1-1 4-1-4-4-1Z" fill="#e0ffff" />
      <path className="pan-lights" d="M-35 -90H870V75Q740 25 653 38T450 74T295 62T-35 110Z" fill={fill('curtain')} />
    </g>
    <g transform={'translate(560 ' + (48 + 36 * twilight) + ')'}>
      <circle r="53" opacity=".28" fill={fill('shine')} />
      <circle r="28" fill="#f29267" opacity={day} />
      <path d="M-5-27A28 28 0 1 0 27 7A26 26 0 0 1-5-27Z" fill="#d7fcff" opacity={1 - day} />
    </g>
    <g opacity={day}>
      <path className="pan-birds" d="M222 35q8 0 12 5 2-7 10-8m20 16q6 0 8 4 3-6 8-6m-45 11q6 0 8 4 2-5 8-6" fill="none" stroke="var(--near)" strokeWidth="2.3" strokeLinecap="round" />
    </g>
    <path className="pan-clouds" d="M633 41H683M603 47H644M478 52H508M311 34H347M751 32H807M135 54H219M153 61H184" stroke="var(--mist)" strokeWidth="3" strokeLinecap="round" />
    <path d="M0 94L68 87 112 97 183 77 232 86 272 78 313 99 342 91 377 110 415 99 458 88 480 96 509 87 570 113 633 79 651 85 677 81 706 101 780 65 800 75V190H0Z" fill="var(--far)" />
    {view === 'summit' && <>
      <path d="M50 164L207 95 264 117 342 69 360 78 425 32 473 66 492 64 574 120 646 82 789 154V211H0Z" fill="var(--mid)" />
      <path d="M424 32L473 66 492 64 574 120 486 99 433 69 406 91Z" fill="var(--far)" />
      <path d="M359 79L425 32 473 66 492 64 517 84 486 76 471 80 469 74 457 77 428 55 411 76 412 59 387 79 390 68Z" fill="var(--snow)" />
    </>}
    {view === 'valley' && <>
      <path d="M800 94Q700 81 583 107T338 144L0 111V190H800Z" fill="var(--mid)" />
      <path d="M473 105Q573 122 460 139T486 200H318Q248 168 403 140T473 105Z" fill="var(--water)" />
    </>}
    <path d="M0 115Q90 111 177 147L249 158 379 190H0ZM800 158L735 143 667 126 611 130 495 174 420 190H800Z" fill="var(--near)" />
    {view === 'harbour' && <>
      <path d="M0 95L95 82 187 98 221 96 350 125 404 118 478 133 621 127 720 85 800 99V146H0Z" fill="var(--mid)" />
      <path d="M0 134Q210 130 375 132T800 125V196H0Z" fill={fill('water')} />
      <path className="pan-ripples" d="M218 151h54m-20 5h22m7 10h82m-10 8h35m-18 6h64m41-42h13m-17 5h42m-55 14h14m128 8h16m-24 7h43m-7-26h26m-17 11h35m21-14h23" stroke="var(--mist)" strokeWidth="1.5" strokeLinecap="round" />
      <path className="pan-glints" d={glints} stroke="var(--mist)" strokeWidth="2.5" strokeLinecap="round" />
      <path d="M800 76L747 88 687 117 664 121 638 136H800ZM0 114Q198 92 301 124T422 146L295 162 0 171Z" fill="var(--near)" />
      <g transform="translate(382 47)">
        <path d="M-18 96L-10 32H10L18 96Z" fill="var(--snow)" />
        <path d="M-12 47H12L14 61H-14ZM-15 73H15L17 85H-17ZM-17 30H17V35H-17ZM-12 16H12V30H-12ZM-17 16L0 4 17 16ZM-1 8V0H1V8ZM-2 36H2V42H-2ZM-2 63H2V70H-2Z" fill="var(--deep)" />
        <path d="M-8 18H8V28H-8Z" fill="#fff0cb" />
        <path className="pan-beam" d="M0 23L353-25V82Z" fill={fill('beam')} />
        <circle className="pan-lamp" cy="23" r="29" fill={fill('shine')} />
      </g>
      <path d="M198 145L274 132 298 137 357 129 390 136 420 137 461 153 353 154 331 151 280 154Z" fill="var(--deep)" />
      <g transform="translate(615 142)">
        <g className="pan-boat">
          <path d="M-17 0H16L9 7H-10ZM-1-24V-3H-15Z" fill="var(--deep)" />
          <path d="M2-19L12-4H2Z" fill="var(--snow)" />
        </g>
      </g>
    </>}
    <g fill="var(--deep)">
      <path d={trees} /><path transform="translate(800 0) scale(-1 1)" d={trees} />
      <path d="M0 119Q66 133 138 161T336 190H0ZM800 128Q756 125 708 151T539 190H800Z" />
    </g>
  </svg>
}
