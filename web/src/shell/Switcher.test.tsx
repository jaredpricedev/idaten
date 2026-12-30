// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Me, MyChannel } from '@/api/types'

vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }))
HTMLElement.prototype.scrollIntoView = () => {}
const { Switcher } = await import('./Switcher')
const { TipProvider } = await import('@/ui')
const { api } = await import('@/api/client')
const { set } = await import('@/state/store')
const { usePanel } = await import('@/state/panel')
const { useNav } = await import('./nav')

const channel = (id: string, mentionCount = 0) => ({ id, name: id, slug: id, teamId: 'platform', kind: 'public', mentionCount }) as MyChannel
const selected = () => document.querySelector('[role=option][aria-selected=true]')
let root: ReturnType<typeof createRoot>
let input: HTMLInputElement
const type = (value: string) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
})
const key = (key: string) => act(() => { input.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })) })

beforeEach(async () => {
  vi.useFakeTimers()
  history.replaceState(null, '', '/c/ops')
  set({ me: { id: 'me', permissions: [] as string[], prefs: {} } as Me, channels: { ops: channel('ops'), alerts: channel('alerts', 1), help: channel('help') } })
  useNav.setState({ recent: ['ops', 'alerts', 'help'] })
  root = createRoot(document.createElement('div'))
  await act(async () => root.render(<TipProvider><Switcher onClose={() => {}} /></TipProvider>))
  input = document.querySelector<HTMLInputElement>('[role=combobox]')!
})

afterEach(() => {
  act(() => root.unmount())
  vi.useRealTimers()
  vi.restoreAllMocks()
})

it('prioritizes mentions, excludes the current conversation and keeps recents distinct', () => {
  expect(document.activeElement).toBe(input)
  expect(selected()?.id).toBe('hit-calerts')
  expect(document.querySelectorAll('#hit-calerts')).toHaveLength(1)
  expect(document.querySelector('#hit-cops')).toBeNull()
  key('ArrowDown')
  expect(input.getAttribute('aria-activedescendant')).toBe('hit-chelp')
})

it('keeps actions local, handles an empty list and opens pins in the current channel', async () => {
  const request = vi.spyOn(api, 'get')
  type('>zzzz')
  key('ArrowDown')
  expect(selected()).toBeNull()
  expect(document.querySelector('[role=status]')?.textContent).toContain('No matching actions')
  type('>pins')
  await act(async () => vi.advanceTimersByTimeAsync(200))
  expect(request).not.toHaveBeenCalled()
  expect(selected()?.id).toBe('hit-xpins')
  await act(async () => { key('Enter') })
  expect(usePanel.getState().panel).toEqual({ kind: 'channel', channelId: 'ops', tab: 'pins' })
})

it('preserves the text and returns focus to the input when a filter is toggled', () => {
  type('help')
  const channels = document.querySelector<HTMLButtonElement>('.sh-switch-filters button')!
  act(() => { channels.focus(); channels.click() })
  expect(input.value).toBe('#help')
  expect(document.activeElement).toBe(input)
  expect(selected()?.id).toBe('hit-chelp')
  act(() => channels.click())
  expect(input.value).toBe('help')
})

it('keeps a keyboard selection when a page arrives above it', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => url === '/search'
    ? { pages: [{ id: 'guide', title: 'Help', channelId: 'ops' }] }
    : { items: [] })
  type('help')
  key('ArrowUp')
  expect(selected()?.id).toBe('hit-search')
  await act(async () => vi.advanceTimersByTimeAsync(200))
  expect(document.querySelector('#hit-pguide')).not.toBeNull()
  expect(selected()?.id).toBe('hit-search')
})
