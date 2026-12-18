import '@testing-library/jest-dom/vitest'
import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reconnectDelay, RECONNECT_DELAYS, useEventStream } from './sse'

/** Minimal EventSource double that records instances so tests can drive open/message/error. */
class FakeEventSource {
  static instances: FakeEventSource[] = []
  url: string
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  closed = false
  private listeners = new Map<string, Set<(ev: MessageEvent) => void>>()
  addEventListener(type: string, fn: (ev: MessageEvent) => void) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set())
    this.listeners.get(type)!.add(fn)
  }
  /** Dispatch a named SSE frame (`event: <type>`), as the server sends for ticket/comment events. */
  named(type: string, data: unknown) {
    const ev = new MessageEvent(type, { data: JSON.stringify(data) })
    this.listeners.get(type)?.forEach((fn) => fn(ev))
  }
  constructor(url: string) {
    this.url = url
    FakeEventSource.instances.push(this)
  }
  close() {
    this.closed = true
  }
  open() {
    this.onopen?.(new Event('open'))
  }
  message(data: unknown) {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(data) }))
  }
  fail() {
    this.onerror?.(new Event('error'))
  }
}

const factory = (url: string) => new FakeEventSource(url) as unknown as EventSource

beforeEach(() => {
  vi.useFakeTimers()
  FakeEventSource.instances = []
})

afterEach(() => {
  vi.useRealTimers()
})

describe('reconnectDelay', () => {
  it('backs off and then holds at the last delay', () => {
    expect(reconnectDelay(0)).toBe(RECONNECT_DELAYS[0])
    expect(reconnectDelay(1)).toBe(RECONNECT_DELAYS[1])
    expect(reconnectDelay(999)).toBe(RECONNECT_DELAYS[RECONNECT_DELAYS.length - 1])
    expect(reconnectDelay(-3)).toBe(RECONNECT_DELAYS[0])
  })
})

describe('useEventStream', () => {
  it('goes LIVE on open and passes parsed messages to onEvent', () => {
    const onEvent = vi.fn()
    const { result } = renderHook(() => useEventStream({ onEvent, eventSourceFactory: factory }))
    expect(FakeEventSource.instances[0].url).toBe('/v1/events')
    act(() => FakeEventSource.instances[0].open())
    expect(result.current).toBe('LIVE')
    act(() => FakeEventSource.instances[0].message({ type: 'ticket.created' }))
    expect(onEvent).toHaveBeenCalledWith({ type: 'ticket.created' })
  })

  it('delivers named server events (ticket.updated, resync_required) to onEvent', () => {
    const onEvent = vi.fn()
    renderHook(() => useEventStream({ onEvent, eventSourceFactory: factory }))
    act(() => FakeEventSource.instances[0].named('ticket.updated', { id: 'TILLR-1' }))
    expect(onEvent).toHaveBeenLastCalledWith({ id: 'TILLR-1' })
    act(() => FakeEventSource.instances[0].named('resync_required', { epoch: 'e', head_seq: 3 }))
    expect(onEvent).toHaveBeenLastCalledWith({ epoch: 'e', head_seq: 3 })
    expect(onEvent).toHaveBeenCalledTimes(2)
  })

  it('flips to RECONNECTING on error, reopens after backoff, and refreshes on reconnect', () => {
    const onReconnect = vi.fn()
    const { result } = renderHook(() =>
      useEventStream({ onEvent: vi.fn(), onReconnect, eventSourceFactory: factory }),
    )
    act(() => FakeEventSource.instances[0].open())
    act(() => FakeEventSource.instances[0].fail())
    expect(result.current).toBe('RECONNECTING')
    expect(FakeEventSource.instances[0].closed).toBe(true)
    expect(FakeEventSource.instances).toHaveLength(1)

    act(() => {
      vi.advanceTimersByTime(RECONNECT_DELAYS[0])
    })
    expect(FakeEventSource.instances).toHaveLength(2)
    expect(onReconnect).toHaveBeenCalledTimes(1) // from the first open only

    act(() => FakeEventSource.instances[1].open())
    expect(result.current).toBe('LIVE')
    // One call for the first open, one for the reconnect.
    expect(onReconnect).toHaveBeenCalledTimes(2)
  })

  it('reconciles on the first successful open, so a change before subscribing is not lost', () => {
    const onReconnect = vi.fn()
    renderHook(() => useEventStream({ onEvent: vi.fn(), onReconnect, eventSourceFactory: factory }))
    expect(onReconnect).not.toHaveBeenCalled()
    act(() => FakeEventSource.instances[0].open())
    expect(onReconnect).toHaveBeenCalledTimes(1)
  })

  it('closes the source on unmount and cancels pending reconnects', () => {
    const { unmount } = renderHook(() =>
      useEventStream({ onEvent: vi.fn(), eventSourceFactory: factory }),
    )
    act(() => FakeEventSource.instances[0].fail())
    unmount()
    act(() => {
      vi.advanceTimersByTime(RECONNECT_DELAYS[RECONNECT_DELAYS.length - 1] * 2)
    })
    expect(FakeEventSource.instances).toHaveLength(1)
  })
})

describe('useEventStream without EventSource', () => {
  it('stays CONNECTING and does not throw when the browser has no EventSource', () => {
    vi.stubGlobal('EventSource', undefined)
    try {
      const { result } = renderHook(() => useEventStream({ onEvent: vi.fn() }))
      expect(result.current).toBe('CONNECTING')
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
