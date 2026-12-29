// @vitest-environment jsdom
import { beforeAll, describe, expect, it } from 'vitest'
import type { MyChannel, User } from '@/api/types'
import { useStore } from '@/state/store'
import { emojiChar, renderEmoji, searchEmoji } from './emoji'
import { appPath, mentionsIn, plainText, renderMarkdown, sanitize, toMarkdown } from './markdown'

const user = (id: string, username: string, displayName: string) => ({ id, username, displayName }) as User
beforeAll(() => {
  const me = user('u1', 'casey', 'Casey Lin')
  useStore.setState({ me: me as never, users: { u1: me, u2: user('u2', 'maya.chen', 'Maya <b>Chen') }, channels: { c1: { id: 'c1', slug: 'platform', name: 'Platform', teamId: 't1', kind: 'public' } as MyChannel }, emoji: { ship: 'f1' }, groups: { g1: { id: 'g1', name: 'sre', displayName: 'SRE', source: 'custom', externalId: null, mentionable: true, memberCount: 3 } } })
})
const dom = (html: string) => { const d = document.createElement('div'); d.innerHTML = html; return d }
const render = (t: string) => dom(renderMarkdown(t))

const vectors = [
  '<script>alert(1)</script>', '<img src=x onerror=alert(1)>', '<svg/onload=alert(1)>', '<iframe srcdoc="<script>alert(1)</script>">', '[x](javascript:alert(1))', '[x](JaVaScRiPt:alert(1))', '[x](java&#x0A;script:alert(1))', '[x](data:text/html;base64,PHNjcmlwdD4=)', '[x](vbscript:msgbox(1))',
  '![x](javascript:alert(1))', '![a" onerror="alert(1)](/api/v1/files/1)', '[a](/x" onmouseover="alert(1))', '<a href="javascript:alert(1)">x</a>', '```"><img src=x onerror=alert(1)>\ncode\n```', '```js" onclick="alert(1)\ncode\n```', '`<img src=x onerror=alert(1)>`',
  '@maya.chen', ':ship"onerror="alert(1):', '<math><mi//xlink:href="data:x,<script>alert(1)</script>">', '<style>@import "//evil"</style>', '<form action="//evil"><input name=password>', '| <img src=x onerror=alert(1)> |\n|---|\n| [y](javascript:alert(1)) |', '<https://x.test/"onclick="alert(1)>',
]
const danger = (d: Element) => [...d.querySelectorAll('*')].flatMap((e) => [
  ...(['SCRIPT', 'IFRAME', 'SVG', 'STYLE', 'FORM', 'INPUT', 'MATH', 'OBJECT', 'EMBED', 'LINK', 'BASE', 'META'].includes(e.tagName.toUpperCase()) ? [e.tagName] : []),
  ...[...e.attributes].filter((a) => /^on/i.test(a.name) || a.name === 'srcdoc' || (['href', 'src', 'xlink:href'].includes(a.name) && /^\s*(javascript|vbscript|data):/i.test(a.value))).map((a) => `${e.tagName} ${a.name}=${a.value}`)])

describe('untrusted text', () => {
  it.each(vectors)('renders %s without anything that runs', (v) => expect(danger(render(v))).toEqual([]))
  it.each(vectors)('sanitises server HTML %s', (v) => expect(danger(dom(sanitize(v)))).toEqual([]))
  it('server HTML cannot carry our own control attributes, classes or styles', () => expect(sanitize('<mark class="md-at" style="position:fixed" data-act="copy" id="root">hit</mark><button>x</button>')).toBe('<mark>hit</mark>x'))
  it('shows raw HTML as the text that was typed', () => expect(render('<b>hi</b>').textContent!.trim()).toBe('<b>hi</b>'))
  it('a display name with markup in it stays text', () => { const d = render('ask @maya.chen'); expect(d.querySelector('b')).toBeNull(); expect(d.querySelector('.md-at')!.textContent).toBe('@Maya <b>Chen') })
  it('never loads a picture from another host', () => { const d = render('![graph](https://evil.test/p.png)'); expect(d.querySelector('img')).toBeNull(); expect(d.querySelector('a')!.getAttribute('rel')).toContain('noopener'); expect(render('![g](/api/v1/files/1)').querySelector('img')).not.toBeNull() })
  it('opens other sites in a new tab and this one in place', () => { expect(render('https://gitlab.mil/x').querySelector('a')!.target).toBe('_blank'); expect(render(`${location.origin}/c/c1`).querySelector('a')!.target).toBe('') })
})

describe('names', () => {
  const at = (t: string) => [...render(t).querySelectorAll('[data-at]')].map((e) => e.getAttribute('data-at'))
  it('finds people, groups and channel-wide names, and leaves unknown names alone', () => expect(at('@casey @sre @here @types/node @nobody')).toEqual(['casey', 'sre', 'here']))
  it('ends a name before sentence punctuation but keeps dots inside it', () => expect(at('Thanks @maya.chen. (@casey)')).toEqual(['maya.chen', 'casey']))
  it('ignores addresses, code and link text', () => expect(at('casey@casey.example x@casey `@casey` [@casey](https://x.test)\n```\n@casey\n```')).toEqual([]))
  it('flags only what is addressed to me', () => expect([...render('@casey @maya.chen @channel @sre').querySelectorAll('.me')].map((e) => e.getAttribute('data-at'))).toEqual(['casey', 'channel']))
  it('links known channels', () => { const d = render('see ~platform and ~nowhere, ~5 min'); expect([...d.querySelectorAll('a')].map((a) => a.getAttribute('href'))).toEqual(['/c/c1']) })
  it('lists names for the composer warning, outside code', () => expect(mentionsIn('@Channel `@here` mail me@all.mil\n```\n@all\n```\n@casey.')).toEqual(['channel', 'casey']))
})

describe('emoji', () => {
  it('knows Slack, GitHub and Mattermost names', () => { expect(emojiChar('+1')).toBe(emojiChar('thumbsup')); expect(emojiChar('white_check_mark')).toContain('✅'); expect(emojiChar('wave_dark_skin_tone')).toBe('👋🏿'); expect(renderEmoji('nope')).toBe(':nope:') })
  it('renders built-in and site emoji, and leaves times and unknown names alone', () => { const d = render(':tada: :ship: 10:30:45 :nope:'); expect(d.querySelectorAll('.emoji').length).toBe(1); expect(d.querySelector('img')!.getAttribute('src')).toContain('/api/v1/emoji/ship'); expect(d.textContent).toContain('10:30:45 :nope:') })
  it('searches starts-with first and never lists one picture twice', () => { const r = searchEmoji('thumbs'); expect(r[0].name.startsWith('thumbs')).toBe(true); expect(new Set(r.map((x) => x.char)).size).toBe(r.length) })
})

describe('text', () => {
  it('does not turn file names into links', () => expect(render('run deploy.sh then main.rs, values.md').querySelector('a')).toBeNull())
  it('plainText drops marks and keeps words', () => expect(plainText('**Vault** is [sealed](https://x.test) `vault status` :tada:\n- one\n- two')).toBe('Vault is sealed vault status 🎉️\none\ntwo'.replace('🎉️', emojiChar('tada')!)))
  it.each(['**bold** and *it* ~~no~~ `x`', '- a\n- b\n  - c', '1. a\n2. b', '> quoted\n> twice', '```yaml\na: 1\n```', '[docs](https://x.test/a)', 'https://x.test/a', 'ask @maya.chen in ~platform :tada:', '| a | b |\n| --- | --- |\n| 1 | 2 |'])('copies back as the same Markdown: %s', (t) => expect(toMarkdown(render(t)).trim()).toBe(t))
  it('keeps file and API links out of client-side navigation', () => { expect(appPath('/m/1')).toBe('/m/1'); expect(appPath('/api/v1/files/1')).toBeNull(); expect(appPath('https://x.test/m/1')).toBeNull() })
})
