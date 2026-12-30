// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import type { Me } from '@/api/types'

vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }))
const { PinSearch } = await import('./PinnedSearch')
const { emit } = await import('@/state/socket')
const { set } = await import('@/state/store')

it('refreshes only open, matching pins, coalesces bursts and protects a reader’s scroll position', async () => {
  vi.useFakeTimers()
  const shown = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  const host = document.createElement('div'), root = createRoot(host)
  const box = { current: document.createElement('div') }, reload = vi.fn()
  const render = (teamId: string) => act(async () => root.render(<PinSearch q="deploy" teamId={teamId} reload={reload} paged={false} box={box} />))
  const update = () => act(() => {
    for (let i = 0; i < 4; i++) emit('saved.changed', { messageId: 'm', saved: true })
    vi.advanceTimersByTime(2000)
  })
  try {
    set({ me: { id: 'me', prefs: { pinnedQueries: [{ q: 'deploy', teamId: 'ops' }] } } as Me })
    await render('engineering')
    update()
    expect(reload).not.toHaveBeenCalled()
    await render('ops')
    update()
    expect(reload).toHaveBeenCalledTimes(1)
    box.current.scrollTop = 200
    update()
    expect(reload).toHaveBeenCalledTimes(1)
    expect(host.textContent).toContain('Refresh results')
    act(() => host.querySelectorAll('button')[1].click())
    expect(box.current.scrollTop).toBe(0)
    expect(reload).toHaveBeenCalledTimes(2)
    shown.mockReturnValue(true)
    update()
    expect(reload).toHaveBeenCalledTimes(2)
    shown.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    act(() => vi.advanceTimersByTime(2000))
    expect(reload).toHaveBeenCalledTimes(3)
  } finally {
    act(() => root.unmount())
    shown.mockRestore()
    vi.useRealTimers()
  }
  emit('saved.changed', { messageId: 'm', saved: false })
  expect(reload).toHaveBeenCalledTimes(3)
})
