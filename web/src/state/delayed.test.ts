import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { delaySend, hasDelayed, useDelayed } from './delayed'

const pending = () => useDelayed.getState().queue
beforeEach(() => { vi.useFakeTimers() })
afterEach(() => {
  for (const x of pending()) x.cancel()
  vi.useRealTimers()
})

it.each([undefined, 0, -5, 1])('sends without a countdown for %s', (seconds) => {
  const send = vi.fn()
  delaySend('draft', 'me', 'Help', seconds, send)
  expect(send).toHaveBeenCalledOnce()
  expect(hasDelayed()).toBe(false)
})

it('can undo until the deadline without sending a request, even if a stale callback runs', () => {
  const send = vi.fn()
  delaySend('draft', 'me', 'Help', 5, send)
  const [first] = pending()
  vi.advanceTimersByTime(4999)
  expect(send).not.toHaveBeenCalled()
  first.cancel()
  expect(hasDelayed()).toBe(false)
  delaySend('draft', 'me', 'Help', 5, send)
  first.send()
  vi.advanceTimersByTime(4999)
  expect(send).not.toHaveBeenCalled()
  vi.advanceTimersByTime(1)
  expect(send).toHaveBeenCalledOnce()
  expect(hasDelayed()).toBe(false)
})

it('can send now exactly once and keeps a separate timer for each conversation', () => {
  const first = vi.fn(), duplicate = vi.fn(), second = vi.fn()
  delaySend('a', 'me', 'Help', 5, first)
  delaySend('a', 'me', 'Help', 0, duplicate)
  delaySend('b', 'me', 'General', 30, second)
  expect(pending()).toHaveLength(2)
  const [x] = pending()
  x.send(); x.send(); x.cancel()
  expect(first).toHaveBeenCalledOnce()
  expect(pending()[0].key).toBe('b')
  vi.advanceTimersByTime(30000)
  expect(first).toHaveBeenCalledOnce()
  expect(duplicate).not.toHaveBeenCalled()
  expect(second).toHaveBeenCalledOnce()
  expect(hasDelayed()).toBe(false)
})
