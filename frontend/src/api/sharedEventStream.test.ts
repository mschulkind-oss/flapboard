import '@testing-library/jest-dom/vitest'
import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  HEARTBEAT_MS,
  LEASE_TTL_MS,
  SHARED_CHANNEL_NAME,
  SHARED_LEASE_KEY,
  SharedEventStream,
  subscribeSharedStream,
  type BroadcastChannelLike,
  type SharedStreamOptions,
  type StorageLike,
} from './sharedEventStream'
import { RECONNECT_DELAYS, useEventStream } from './sse'

/** EventSource double: records instances so tests can open, fail and dispatch named frames. */
class FakeEventSource {
  static instances: FakeEventSource[] = []
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  closed = false
  private listeners = new Map<string, Set<(ev: MessageEvent) => void>>()
  constructor(public url: string) {
    FakeEventSource.instances.push(this)
  }
  addEventListener(type: string, fn: (ev: MessageEvent) => void) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set())
    this.listeners.get(type)!.add(fn)
  }
  close() {
    this.closed = true
  }
  open() {
    this.onopen?.(new Event('open'))
  }
  fail() {
    this.onerror?.(new Event('error'))
  }
  named(type: string, data: unknown) {
    const ev = new MessageEvent(type, { data: JSON.stringify(data) })
    this.listeners.get(type)?.forEach((fn) => fn(ev))
  }
}

/** In-memory BroadcastChannel bus: a message reaches every other open channel with the same name. */
class FakeChannel implements BroadcastChannelLike {
  static bus = new Map<string, Set<FakeChannel>>()
  onmessage: ((ev: MessageEvent) => void) | null = null
  closed = false
  constructor(public name: string) {
    if (!FakeChannel.bus.has(name)) FakeChannel.bus.set(name, new Set())
    FakeChannel.bus.get(name)!.add(this)
  }
  postMessage(data: unknown) {
    for (const other of Array.from(FakeChannel.bus.get(this.name) ?? [])) {
      if (other !== this && !other.closed) other.onmessage?.(new MessageEvent('message', { data }))
    }
  }
  close() {
    this.closed = true
    FakeChannel.bus.get(this.name)?.delete(this)
  }
}

/** localStorage double shared by every tab in a test, like one browser profile. */
class MemoryStorage implements StorageLike {
  private m = new Map<string, string>()
  getItem(k: string) {
    return this.m.has(k) ? this.m.get(k)! : null
  }
  setItem(k: string, v: string) {
    this.m.set(k, String(v))
  }
  removeItem(k: string) {
    this.m.delete(k)
  }
}

const factory = (url: string) => new FakeEventSource(url) as unknown as EventSource
const liveInstances = () => FakeEventSource.instances.filter((es) => !es.closed)

let clock = 0
let storage: MemoryStorage
let tabs: SharedEventStream[] = []
let releases: Array<() => void> = []

/** Advances the injected clock and fake timers together, in half-second steps. */
function advance(ms: number) {
  for (let i = 0; i < ms; i += 500) {
    clock += 500
    vi.advanceTimersByTime(500)
  }
}

function tab(extra: Partial<SharedStreamOptions> = {}): SharedEventStream {
  const t = new SharedEventStream({
    eventSourceFactory: factory,
    broadcastChannelFactory: (name) => new FakeChannel(name),
    storage,
    now: () => clock,
    ...extra,
  })
  tabs.push(t)
  return t
}

function subscriber() {
  const sub = {
    onEvent: vi.fn(),
    onReconnect: vi.fn(),
    onStatus: vi.fn(),
  }
  return sub
}

beforeEach(() => {
  vi.useFakeTimers()
  clock = 0
  storage = new MemoryStorage()
  FakeEventSource.instances = []
  FakeChannel.bus = new Map()
  tabs = []
  releases = []
})

afterEach(() => {
  releases.forEach((release) => release())
  tabs.forEach((t) => t.dispose())
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('shared /v1/events stream across tabs', () => {
  it('delivers live /ui/events frames named `change` to subscribers', () => {
    const a = tab()
    const sub = subscriber()
    a.subscribe(sub)
    const es = liveInstances()[0]
    es.open()
    es.named('change', { type: 'ticket.updated', ticket_id: 't1', display_id: 'FLAP-1' })
    expect(sub.onEvent).toHaveBeenCalledWith({
      type: 'ticket.updated',
      ticket_id: 't1',
      display_id: 'FLAP-1',
    })
  })

  it('reports CONNECTING to followers when a tab takes over the lease', () => {
    const a = tab()
    const b = tab()
    a.subscribe(subscriber())
    const subB = subscriber()
    b.subscribe(subB)
    liveInstances()[0].open()
    expect(subB.onStatus).toHaveBeenLastCalledWith('LIVE')
    a.dispose()
    advance(LEASE_TTL_MS + HEARTBEAT_MS * 2)
    expect(subB.onStatus).toHaveBeenLastCalledWith('CONNECTING')
  })

  it('reconnects a page restored from bfcache on pageshow', () => {
    const a = tab()
    const sub = subscriber()
    a.subscribe(sub)
    liveInstances()[0].open()
    window.dispatchEvent(Object.assign(new Event('pagehide'), { persisted: true }))
    expect(liveInstances()).toHaveLength(0)
    expect(sub.onStatus).toHaveBeenLastCalledWith('CONNECTING')
    window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted: true }))
    expect(liveInstances()).toHaveLength(1)
  })

  it('opens exactly one EventSource for two tabs', () => {
    const a = tab()
    const b = tab()
    a.subscribe(subscriber())
    b.subscribe(subscriber())
    expect(FakeEventSource.instances).toHaveLength(1)
    expect(FakeEventSource.instances[0].url).toBe('/ui/events')
  })

  it('relays events from the leader to a follower onEvent', () => {
    const a = tab()
    const b = tab()
    const followerSub = subscriber()
    a.subscribe(subscriber())
    b.subscribe(followerSub)
    act(() => FakeEventSource.instances[0].open())
    act(() => FakeEventSource.instances[0].named('ticket.updated', { ticket_id: 'FLAP-1' }))
    expect(followerSub.onEvent).toHaveBeenCalledWith({ ticket_id: 'FLAP-1' })
  })

  it('mirrors the leader status in a follower: CONNECTING, LIVE, RECONNECTING', () => {
    const a = tab()
    const b = tab()
    const followerSub = subscriber()
    a.subscribe(subscriber())
    b.subscribe(followerSub)
    expect(followerSub.onStatus).toHaveBeenLastCalledWith('CONNECTING')
    act(() => FakeEventSource.instances[0].open())
    expect(followerSub.onStatus).toHaveBeenLastCalledWith('LIVE')
    act(() => FakeEventSource.instances[0].fail())
    expect(followerSub.onStatus).toHaveBeenLastCalledWith('RECONNECTING')
    advance(RECONNECT_DELAYS[0])
    act(() => FakeEventSource.instances[1].open())
    expect(followerSub.onStatus).toHaveBeenLastCalledWith('LIVE')
  })

  it('makes a follower reconcile when the leader reports LIVE after a drop', () => {
    const a = tab()
    const b = tab()
    const followerSub = subscriber()
    a.subscribe(subscriber())
    b.subscribe(followerSub)
    expect(followerSub.onReconnect).not.toHaveBeenCalled()
    act(() => FakeEventSource.instances[0].open())
    expect(followerSub.onReconnect).toHaveBeenCalledTimes(1)
    act(() => FakeEventSource.instances[0].fail())
    advance(RECONNECT_DELAYS[0])
    act(() => FakeEventSource.instances[1].open())
    expect(followerSub.onReconnect).toHaveBeenCalledTimes(2)
    // Heartbeats re-announce LIVE; that alone must not reconcile the follower again.
    advance(HEARTBEAT_MS * 2)
    expect(followerSub.onReconnect).toHaveBeenCalledTimes(2)
  })

  it('hands off on resign: the follower takes over, opens one stream and reconciles', () => {
    const a = tab()
    const b = tab()
    const followerSub = subscriber()
    a.subscribe(subscriber())
    b.subscribe(followerSub)
    act(() => FakeEventSource.instances[0].open())
    const aLease = JSON.parse(storage.getItem(SHARED_LEASE_KEY)!).id
    a.dispose()
    expect(FakeEventSource.instances[0].closed).toBe(true)
    // The follower writes its own lease during the handoff, so the lease must now belong to someone else.
    expect(JSON.parse(storage.getItem(SHARED_LEASE_KEY)!).id).not.toBe(aLease)
    expect(liveInstances()).toHaveLength(1)
    const next = FakeEventSource.instances[1]
    expect(next).toBeDefined()
    act(() => next.open())
    expect(followerSub.onStatus).toHaveBeenLastCalledWith('LIVE')
    expect(followerSub.onReconnect).toHaveBeenCalledTimes(2)
    expect(liveInstances()).toHaveLength(1)
  })

  it('takes over when the leader stops heartbeating without resigning', () => {
    // A crashed tab's lease: live until clock 6000, never renewed.
    storage.setItem(SHARED_LEASE_KEY, JSON.stringify({ id: 'crashed', exp: LEASE_TTL_MS }))
    const b = tab()
    const followerSub = subscriber()
    b.subscribe(followerSub)
    expect(FakeEventSource.instances).toHaveLength(0)
    advance(LEASE_TTL_MS - 2000)
    expect(FakeEventSource.instances).toHaveLength(0)
    advance(2000)
    expect(FakeEventSource.instances).toHaveLength(1)
    act(() => FakeEventSource.instances[0].open())
    expect(followerSub.onReconnect).toHaveBeenCalledTimes(1)
  })

  it('steps a stale leader down when it sees another live lease, leaving one stream', () => {
    const a = tab()
    a.subscribe(subscriber())
    expect(FakeEventSource.instances).toHaveLength(1)
    // A's lease vanished (e.g. cleared while it was stalled); B elects itself.
    storage.removeItem(SHARED_LEASE_KEY)
    const b = tab()
    b.subscribe(subscriber())
    expect(FakeEventSource.instances).toHaveLength(2)
    advance(HEARTBEAT_MS)
    expect(FakeEventSource.instances[0].closed).toBe(true)
    expect(liveInstances()).toHaveLength(1)
    expect(liveInstances()[0]).toBe(FakeEventSource.instances[1])
  })

  it('falls back to one connection per tab when BroadcastChannel is undefined', () => {
    vi.stubGlobal('BroadcastChannel', undefined)
    const a = new SharedEventStream({ eventSourceFactory: factory, storage, now: () => clock })
    const b = new SharedEventStream({ eventSourceFactory: factory, storage, now: () => clock })
    tabs.push(a, b)
    a.subscribe(subscriber())
    b.subscribe(subscriber())
    expect(FakeEventSource.instances).toHaveLength(2)
  })

  it('falls back to one connection per tab when localStorage throws', () => {
    const broken: StorageLike = {
      getItem: () => {
        throw new Error('blocked')
      },
      setItem: () => {
        throw new Error('blocked')
      },
      removeItem: () => {
        throw new Error('blocked')
      },
    }
    const a = tab({ storage: broken })
    const b = tab({ storage: broken })
    a.subscribe(subscriber())
    b.subscribe(subscriber())
    expect(FakeEventSource.instances).toHaveLength(2)
  })

  it('opens no stream and joins no channel without EventSource', () => {
    vi.stubGlobal('EventSource', undefined)
    const channelFactory = vi.fn((name: string) => new FakeChannel(name))
    const quiet = new SharedEventStream({
      broadcastChannelFactory: channelFactory,
      storage,
      now: () => clock,
    })
    tabs.push(quiet)
    const sub = subscriber()
    quiet.subscribe(sub)
    expect(sub.onStatus).toHaveBeenLastCalledWith('CONNECTING')
    expect(channelFactory).not.toHaveBeenCalled()
    expect(FakeEventSource.instances).toHaveLength(0)
  })

  it('stays isolated from the Go pages channel and lease key', () => {
    expect(SHARED_CHANNEL_NAME).not.toBe('flapboard-sse')
    expect(SHARED_LEASE_KEY).not.toBe('flapboard.sse.leader')
    // A live Go-page lease and a Go-page channel message must not affect this tab.
    storage.setItem('flapboard.sse.leader', JSON.stringify({ id: 'go', exp: 1e12 }))
    const goChannel = new FakeChannel('flapboard-sse')
    const a = tab()
    const sub = subscriber()
    a.subscribe(sub)
    goChannel.postMessage({ type: 'state', state: 'RECONNECTING', sender: 'go' })
    goChannel.postMessage({ type: 'event', data: { ticket_id: 'X' }, sender: 'go' })
    expect(FakeEventSource.instances).toHaveLength(1)
    expect(sub.onEvent).not.toHaveBeenCalled()
    expect(sub.onStatus).toHaveBeenLastCalledWith('CONNECTING')
  })

  it('clears only its own lease and posts resign on pagehide', () => {
    const a = tab()
    const b = tab()
    const followerSub = subscriber()
    a.subscribe(subscriber())
    b.subscribe(followerSub)
    act(() => FakeEventSource.instances[0].open())
    window.dispatchEvent(new Event('pagehide'))
    expect(FakeEventSource.instances[0].closed).toBe(true)
    expect(storage.getItem(SHARED_LEASE_KEY)).toBeNull()
    expect(FakeEventSource.instances).toHaveLength(2)
  })
})

describe('subscribeSharedStream (one coordinator per tab)', () => {
  function sharedOpts(): SharedStreamOptions {
    return {
      eventSourceFactory: factory,
      broadcastChannelFactory: (name) => new FakeChannel(name),
      storage,
      now: () => clock,
    }
  }

  it('shares one stream across same-tab subscribers and tears it down on the last unsubscribe', () => {
    const first = subscriber()
    const second = subscriber()
    const releaseFirst = subscribeSharedStream(sharedOpts(), first)
    const releaseSecond = subscribeSharedStream(sharedOpts(), second)
    expect(FakeEventSource.instances).toHaveLength(1)

    act(() => FakeEventSource.instances[0].open())
    act(() => FakeEventSource.instances[0].named('comment.created', { ticket_id: 'FLAP-2' }))
    expect(first.onEvent).toHaveBeenCalledWith({ ticket_id: 'FLAP-2' })
    expect(second.onEvent).toHaveBeenCalledWith({ ticket_id: 'FLAP-2' })

    releaseFirst()
    expect(FakeEventSource.instances[0].closed).toBe(false)
    releaseSecond()
    expect(FakeEventSource.instances[0].closed).toBe(true)
    expect(storage.getItem(SHARED_LEASE_KEY)).toBeNull()
  })

  it('serves a late same-tab subscriber the current status without a second stream', () => {
    const releaseA = subscribeSharedStream(sharedOpts(), subscriber())
    releases.push(releaseA)
    act(() => FakeEventSource.instances[0].open())
    const late = subscriber()
    releases.push(subscribeSharedStream(sharedOpts(), late))
    expect(late.onStatus).toHaveBeenLastCalledWith('LIVE')
    expect(late.onReconnect).toHaveBeenCalledTimes(1)
    expect(FakeEventSource.instances).toHaveLength(1)
  })
})

describe('useEventStream with shared: true', () => {
  it('gives two hooks one connection and mirrors LIVE to both', () => {
    const shared = {
      shared: true,
      eventSourceFactory: factory,
      broadcastChannelFactory: (n: string) => new FakeChannel(n),
      storage,
      now: () => clock,
    }
    const first = renderHook(() => useEventStream({ onEvent: vi.fn(), ...shared }))
    const second = renderHook(() => useEventStream({ onEvent: vi.fn(), ...shared }))
    expect(FakeEventSource.instances).toHaveLength(1)
    act(() => FakeEventSource.instances[0].open())
    expect(first.result.current).toBe('LIVE')
    expect(second.result.current).toBe('LIVE')
    first.unmount()
    expect(FakeEventSource.instances[0].closed).toBe(false)
    second.unmount()
    expect(FakeEventSource.instances[0].closed).toBe(true)
  })
})
