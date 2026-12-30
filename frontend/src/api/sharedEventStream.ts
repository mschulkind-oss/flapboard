import { API_BASE } from './client'
import { LIVE_EVENT_TYPES, reconnectDelay, type LiveStatus } from './sseProtocol'

/**
 * Cross-tab sharing for /v1/events. One tab per browser profile holds a renewable localStorage
 * lease and opens the only EventSource; it relays every event and its status over a
 * BroadcastChannel, and followers reconcile when the leader's stream (re)opens. The name and
 * lease key are deliberately distinct from the Go pages' `flapboard-sse` / `flapboard.sse.leader`.
 */
export const SHARED_CHANNEL_NAME = 'flapboard-sse-v1'
export const SHARED_LEASE_KEY = 'flapboard.sse.v1.leader'
/** A lease not renewed within this window is free for takeover. */
export const LEASE_TTL_MS = 6000
/** Leader renews its lease and re-announces its status on this cadence. */
export const HEARTBEAT_MS = 2000

export interface BroadcastChannelLike {
  onmessage: ((ev: MessageEvent) => void) | null
  postMessage(message: unknown): void
  close(): void
}

export interface StorageLike {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

export interface SharedStreamOptions {
  eventSourceFactory?: (url: string) => EventSource
  /** Defaults to `new BroadcastChannel(name)` when the global exists. */
  broadcastChannelFactory?: (name: string) => BroadcastChannelLike
  /** Defaults to window.localStorage; `null` (or a throwing store) means unusable. */
  storage?: StorageLike | null
  now?: () => number
  /** Stream path, default /ui/events. */
  path?: string
}

export interface SharedSubscriber {
  onEvent: (data: unknown) => void
  onReconnect?: () => void
  onStatus?: (status: LiveStatus) => void
}

interface Lease {
  id: string
  exp: number
}

type Message =
  | { type: 'event'; data: unknown; sender: string }
  | { type: 'state'; state: LiveStatus; sender: string }
  | { type: 'hello'; sender: string }
  | { type: 'resign'; sender: string }

function randomId(): string {
  return Math.random().toString(36).slice(2) + Date.now().toString(36)
}

/** Returns the store only if reading it works; a throwing or missing store is unusable. */
function probeStorage(store: StorageLike | null | undefined): StorageLike | null {
  if (!store) return null
  try {
    store.getItem(SHARED_LEASE_KEY)
    return store
  } catch {
    return null
  }
}

function defaultStorage(): StorageLike | null {
  try {
    return window.localStorage
  } catch {
    return null
  }
}

function openChannel(opts: SharedStreamOptions): BroadcastChannelLike | null {
  try {
    if (opts.broadcastChannelFactory) return opts.broadcastChannelFactory(SHARED_CHANNEL_NAME)
    if (typeof BroadcastChannel === 'undefined') return null
    return new BroadcastChannel(SHARED_CHANNEL_NAME)
  } catch {
    return null
  }
}

function isMessage(v: unknown): v is Message {
  if (!v || typeof v !== 'object') return false
  const m = v as { type?: unknown; sender?: unknown }
  return typeof m.sender === 'string' && typeof m.type === 'string'
}

/**
 * SharedEventStream is one tab's end of the protocol. Construct it once per tab; subscribers join
 * with subscribe(). Without a usable BroadcastChannel and localStorage it runs as a solo tab with
 * its own connection. Without EventSource it stays CONNECTING and opens nothing.
 */
export class SharedEventStream {
  private readonly id = randomId()
  private readonly subs = new Set<SharedSubscriber>()
  private readonly now: () => number
  private readonly path: string
  private storage: StorageLike | null = null
  private channel: BroadcastChannelLike | null = null
  private status: LiveStatus = 'CONNECTING'
  private leading = false
  private leaderId: string | null = null
  private source: EventSource | null = null
  private attempt = 0
  private reconnectTimer: ReturnType<typeof setTimeout> | undefined
  private heartbeat: ReturnType<typeof setInterval> | undefined
  private disposed = false
  private readonly onPageExit = () => this.dispose()
  /**
   * bfcache: a persisted pagehide freezes the page with its JS heap intact. Drop the connection and
   * lease now, then re-elect on pageshow so the restored page reconnects instead of sitting dead.
   */
  private readonly onPageHide = (ev: PageTransitionEvent) => {
    if (ev.persisted) this.suspend()
    else this.dispose()
  }
  private readonly onPageShow = (ev: PageTransitionEvent) => {
    if (ev.persisted) this.resume()
  }

  constructor(private readonly opts: SharedStreamOptions = {}) {
    this.now = opts.now ?? Date.now
    this.path = opts.path ?? '/ui/events'
    // Without EventSource the coordinator stays CONNECTING and never opens a stream.
    if (!opts.eventSourceFactory && typeof EventSource === 'undefined') return
    const storage = probeStorage(opts.storage === undefined ? defaultStorage() : opts.storage)
    const channel = storage ? openChannel(opts) : null
    if (storage && channel) {
      this.storage = storage
      this.channel = channel
      channel.onmessage = (ev) => this.onMessage(ev.data)
      if (typeof window !== 'undefined') {
        window.addEventListener('pagehide', this.onPageHide as EventListener)
        window.addEventListener('pageshow', this.onPageShow as EventListener)
        window.addEventListener('beforeunload', this.onPageExit)
      }
      this.elect()
      this.heartbeat = setInterval(() => this.tick(), HEARTBEAT_MS)
    } else {
      this.leading = true
      this.connect()
    }
  }

  /** Frozen by bfcache: release the stream and lease without disposing this coordinator. */
  private suspend(): void {
    if (this.disposed) return
    if (this.leading && this.readLease()?.id === this.id) this.removeLease()
    this.closeStream()
    this.leading = false
    this.leaderId = null
    this.publishStatus('CONNECTING')
  }

  /** Restored from bfcache: rejoin the election as a fresh tab would. */
  private resume(): void {
    if (this.disposed || !this.storage) return
    this.elect()
  }

  isDisposed(): boolean {
    return this.disposed
  }

  /** Joins a subscriber. A joiner that finds the stream LIVE reconciles, as a reopen would. */
  subscribe(sub: SharedSubscriber): () => void {
    if (this.disposed) return () => {}
    this.subs.add(sub)
    sub.onStatus?.(this.status)
    if (this.status === 'LIVE') sub.onReconnect?.()
    return () => {
      this.subs.delete(sub)
    }
  }

  /** Stops the heartbeat and stream, clears this tab's lease, posts `resign` if leader, closes the channel. */
  dispose(): void {
    if (this.disposed) return
    this.disposed = true
    if (this.heartbeat) clearInterval(this.heartbeat)
    this.heartbeat = undefined
    this.closeStream()
    if (this.channel) {
      if (this.leading) {
        if (this.readLease()?.id === this.id) this.removeLease()
        this.post({ type: 'resign', sender: this.id })
      }
      try {
        this.channel.close()
      } catch {
        // already closed
      }
      this.channel = null
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('pagehide', this.onPageHide as EventListener)
      window.removeEventListener('pageshow', this.onPageShow as EventListener)
      window.removeEventListener('beforeunload', this.onPageExit)
    }
    this.leading = false
    this.subs.clear()
  }

  private elect(): void {
    const lease = this.readLease()
    if (lease && lease.id !== this.id && lease.exp > this.now()) this.follow()
    else this.takeLease()
  }

  private tick(): void {
    if (this.disposed) return
    const lease = this.readLease()
    const now = this.now()
    if (this.leading) {
      if (lease && lease.id !== this.id && lease.exp > now) {
        this.stepDown()
        return
      }
      if (!this.writeLease()) return this.degrade()
      this.broadcastState()
    } else if (!lease || lease.exp <= now) {
      this.takeLease()
    }
  }

  private takeLease(): void {
    if (!this.writeLease()) return this.degrade()
    const lease = this.readLease()
    // Another tab won the write race: follow it instead.
    if (lease && lease.id !== this.id) return this.follow()
    this.leading = true
    this.leaderId = null
    // A fresh lease holder is not LIVE until its own stream opens; followers must see CONNECTING first.
    this.publishStatus('CONNECTING')
    this.connect()
    this.broadcastState()
  }

  private follow(): void {
    this.closeStream()
    this.leading = false
    this.leaderId = null
    this.post({ type: 'hello', sender: this.id })
  }

  private stepDown(): void {
    this.follow()
    this.publishStatus('CONNECTING')
  }

  /** Storage or channel failed mid-session: keep this tab's own connection instead. */
  private degrade(): void {
    this.storage = null
    if (this.channel) {
      try {
        this.channel.close()
      } catch {
        // ignore
      }
      this.channel = null
    }
    if (this.heartbeat) clearInterval(this.heartbeat)
    this.heartbeat = undefined
    this.leading = true
    this.leaderId = null
    if (!this.source) this.connect()
  }

  private connect(): void {
    if (this.disposed || !this.leading || this.source) return
    const make = this.opts.eventSourceFactory ?? ((url: string) => new EventSource(url))
    const source = make(API_BASE + this.path)
    this.source = source
    source.onopen = () => {
      if (this.source !== source) return
      this.attempt = 0
      this.setStatus('LIVE')
      // Every open reconciles: changes made before or during a drop emit no event on their own.
      this.forEach((s) => s.onReconnect?.())
    }
    const handle = (ev: MessageEvent) => {
      if (this.source !== source) return
      let data: unknown = ev.data
      try {
        data = JSON.parse(String(ev.data))
      } catch {
        // keep raw text
      }
      this.deliverEvent(data)
      this.post({ type: 'event', data, sender: this.id })
    }
    source.onmessage = handle
    for (const type of LIVE_EVENT_TYPES) {
      source.addEventListener(type, handle as EventListener)
    }
    source.onerror = () => {
      if (this.source !== source) return
      source.close()
      this.source = null
      this.scheduleReconnect()
    }
  }

  private scheduleReconnect(): void {
    if (this.disposed || !this.leading) return
    this.setStatus('RECONNECTING')
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = undefined
      this.connect()
    }, reconnectDelay(this.attempt))
    this.attempt++
  }

  private closeStream(): void {
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer)
    this.reconnectTimer = undefined
    this.source?.close()
    this.source = null
    this.attempt = 0
  }

  private onMessage(raw: unknown): void {
    if (this.disposed || !isMessage(raw) || raw.sender === this.id) return
    switch (raw.type) {
      case 'hello':
        if (this.leading) this.broadcastState()
        return
      case 'state':
        if (!this.leading) this.onLeaderState(raw.state, raw.sender)
        return
      case 'event':
        if (!this.leading) this.deliverEvent(raw.data)
        return
      case 'resign':
        if (!this.leading) this.onResign()
        return
    }
  }

  private onLeaderState(state: LiveStatus, sender: string): void {
    // A LIVE from a new leader counts as a reopen even when this follower already saw LIVE.
    const reconcile = state === 'LIVE' && (this.status !== 'LIVE' || sender !== this.leaderId)
    this.leaderId = sender
    this.publishStatus(state)
    if (reconcile) this.forEach((s) => s.onReconnect?.())
  }

  private onResign(): void {
    this.leaderId = null
    this.publishStatus('CONNECTING')
    const lease = this.readLease()
    if (!lease || lease.exp <= this.now()) this.takeLease()
  }

  /** Leader-side status change: notify local subscribers and relay to followers. */
  private setStatus(next: LiveStatus): void {
    this.publishStatus(next)
    if (this.leading) this.broadcastState()
  }

  private publishStatus(next: LiveStatus): void {
    this.status = next
    this.forEach((s) => s.onStatus?.(next))
  }

  private broadcastState(): void {
    this.post({ type: 'state', state: this.status, sender: this.id })
  }

  private deliverEvent(data: unknown): void {
    this.forEach((s) => s.onEvent(data))
  }

  private forEach(fn: (s: SharedSubscriber) => void): void {
    for (const s of Array.from(this.subs)) fn(s)
  }

  private post(msg: Message): void {
    if (!this.channel) return
    try {
      this.channel.postMessage(msg)
    } catch {
      // channel closed or unusable: followers will time out the lease instead
    }
  }

  private readLease(): Lease | null {
    if (!this.storage) return null
    try {
      const raw = this.storage.getItem(SHARED_LEASE_KEY)
      if (!raw) return null
      const parsed = JSON.parse(raw) as Partial<Lease>
      if (typeof parsed.id === 'string' && typeof parsed.exp === 'number') {
        return { id: parsed.id, exp: parsed.exp }
      }
      return null
    } catch {
      return null
    }
  }

  private writeLease(): boolean {
    if (!this.storage) return false
    try {
      this.storage.setItem(
        SHARED_LEASE_KEY,
        JSON.stringify({ id: this.id, exp: this.now() + LEASE_TTL_MS }),
      )
      return true
    } catch {
      return false
    }
  }

  private removeLease(): void {
    try {
      this.storage?.removeItem(SHARED_LEASE_KEY)
    } catch {
      // storage unusable: nothing to clear
    }
  }
}

let current: { stream: SharedEventStream; refs: number } | null = null

/**
 * Joins this document's shared stream, creating it on first use. The last unsubscribe disposes
 * it, so the lease, channel and heartbeat go away with the last ticket subscriber in the tab.
 */
export function subscribeSharedStream(
  opts: SharedStreamOptions,
  sub: SharedSubscriber,
): () => void {
  if (!current || current.stream.isDisposed())
    current = { stream: new SharedEventStream(opts), refs: 0 }
  const entry = current
  entry.refs++
  const unsubscribe = entry.stream.subscribe(sub)
  let released = false
  return () => {
    if (released) return
    released = true
    unsubscribe()
    entry.refs--
    if (entry.refs === 0) {
      entry.stream.dispose()
      if (current === entry) current = null
    }
  }
}
