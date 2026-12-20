import { useEffect, useRef, useState } from 'react'
import { API_BASE } from './client'
import { subscribeSharedStream, type SharedStreamOptions } from './sharedEventStream'
import { LIVE_EVENT_TYPES, reconnectDelay, type LiveStatus } from './sseProtocol'

export { LIVE_EVENT_TYPES, RECONNECT_DELAYS, reconnectDelay } from './sseProtocol'
export type { LiveStatus } from './sseProtocol'

export interface EventStreamOptions {
  /** Called for every SSE message with its parsed JSON payload (non-JSON is passed as raw text). */
  onEvent: (data: unknown) => void
  /** Called on every successful open (first connect and reconnects) to refresh what may be missed. */
  onReconnect?: () => void
  /** Stream path, default /ui/events (browser-authenticated SSE endpoint). */
  path?: string
  /** Injectable for tests; defaults to the global EventSource. */
  eventSourceFactory?: (url: string) => EventSource
  /**
   * Share one /v1/events connection per browser profile: the tab holding the localStorage lease
   * opens the stream and relays events and status over BroadcastChannel. Off by default.
   */
  shared?: boolean
  /** Shared mode only: injectable BroadcastChannel for tests. */
  broadcastChannelFactory?: SharedStreamOptions['broadcastChannelFactory']
  /** Shared mode only: injectable localStorage for tests; null means unusable. */
  storage?: SharedStreamOptions['storage']
  /** Shared mode only: injectable clock for lease expiry in tests. */
  now?: SharedStreamOptions['now']
  /** Set false to skip connecting entirely (a consumer that joins a router-root stream instead). */
  enabled?: boolean
}

/**
 * Subscribe to /v1/events with bounded-backoff reconnect. The browser's own auto-reconnect is
 * replaced by explicit close + timed reopen so the status flips predictably LIVE <-> RECONNECTING.
 * Returns the live status for the top-bar indicator.
 */
export function useEventStream(opts: EventStreamOptions): LiveStatus {
  const [status, setStatus] = useState<LiveStatus>('CONNECTING')
  const optsRef = useRef(opts)
  optsRef.current = opts
  const enabled = opts.enabled ?? true

  useEffect(() => {
    if (!enabled) return
    const o = optsRef.current
    if (o.shared) {
      return subscribeSharedStream(
        {
          eventSourceFactory: o.eventSourceFactory,
          broadcastChannelFactory: o.broadcastChannelFactory,
          storage: o.storage,
          now: o.now,
          path: o.path,
        },
        {
          onEvent: (data) => optsRef.current.onEvent(data),
          onReconnect: () => optsRef.current.onReconnect?.(),
          onStatus: setStatus,
        },
      )
    }
    let closed = false
    let attempt = 0
    let source: EventSource | null = null
    let timer: ReturnType<typeof setTimeout> | undefined

    const make = optsRef.current.eventSourceFactory ?? ((url: string) => new EventSource(url))

    function schedule() {
      if (closed) return
      setStatus('RECONNECTING')
      timer = setTimeout(connect, reconnectDelay(attempt))
      attempt++
    }

    function connect() {
      if (closed) return
      // No EventSource (old browsers, jsdom without a stub): stay CONNECTING and skip the stream.
      if (!optsRef.current.eventSourceFactory && typeof EventSource === 'undefined') return
      source = make(API_BASE + (optsRef.current.path ?? '/ui/events'))
      source.onopen = () => {
        attempt = 0
        setStatus('LIVE')
        // Every open reconciles: the snapshot may predate this subscription, so a change in that
        // gap emits no event. Reloading on open closes it for the first connection as well.
        optsRef.current.onReconnect?.()
      }
      const handle = (ev: MessageEvent) => {
        let data: unknown = ev.data
        try {
          data = JSON.parse(String(ev.data))
        } catch {
          // keep raw text
        }
        optsRef.current.onEvent(data)
      }
      source.onmessage = handle
      for (const type of LIVE_EVENT_TYPES) {
        source.addEventListener(type, handle as EventListener)
      }
      source.onerror = () => {
        source?.close()
        source = null
        schedule()
      }
    }

    connect()
    return () => {
      closed = true
      if (timer) clearTimeout(timer)
      source?.close()
    }
  }, [enabled])

  return status
}
