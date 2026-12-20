import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  type ReactNode,
} from 'react'
import type { LiveStatus } from './sseProtocol'
import { useEventStream } from './sse'

/** A router-root delivery: an event with its payload, or a reconnect to reconcile against. */
export type LiveEventListener = (kind: 'event' | 'reconnect', data?: unknown) => void

/** The router-root /v1/events subscription, shared by every route in this tab. */
export interface LiveEvents {
  /** Register a listener; returns the unsubscribe function. */
  subscribe: (listener: LiveEventListener) => () => void
  status: LiveStatus
}

export const LiveEventsContext = createContext<LiveEvents | null>(null)

/**
 * Holds one persistent /v1/events subscription above the routes, so navigating between routes never
 * closes the connection. Events and reconnects fan out to every subscribed listener.
 */
export function LiveEventsProvider({ children }: { children: ReactNode }) {
  const listeners = useRef(new Set<LiveEventListener>())
  const fan = useCallback((kind: 'event' | 'reconnect', data?: unknown) => {
    for (const fn of Array.from(listeners.current)) fn(kind, data)
  }, [])
  const onEvent = useCallback((data: unknown) => fan('event', data), [fan])
  const onReconnect = useCallback(() => fan('reconnect'), [fan])
  const status = useEventStream({ shared: true, onEvent, onReconnect })
  const subscribe = useCallback((listener: LiveEventListener) => {
    listeners.current.add(listener)
    return () => {
      listeners.current.delete(listener)
    }
  }, [])
  const value = useMemo(() => ({ subscribe, status }), [subscribe, status])
  return <LiveEventsContext.Provider value={value}>{children}</LiveEventsContext.Provider>
}

export interface RouteEventsOptions {
  onEvent: (data: unknown) => void
  onReconnect: () => void
  eventSourceFactory?: (url: string) => EventSource
  /** Shared mode for the fallback connection only (no router-root provider). */
  shared?: boolean
}

/**
 * Join the router-root stream when mounted under LiveEventsProvider; otherwise open a single
 * connection of this hook's own. Either way the handlers see every event and reconnect, and the
 * returned status reflects the connection the route is actually riding on.
 */
export function useRouteEvents(opts: RouteEventsOptions): LiveStatus {
  const hub = useContext(LiveEventsContext)
  const handlers = useRef(opts)
  handlers.current = opts
  const own = useEventStream({
    shared: opts.shared,
    eventSourceFactory: opts.eventSourceFactory,
    enabled: hub === null,
    onEvent: (data) => handlers.current.onEvent(data),
    onReconnect: () => handlers.current.onReconnect(),
  })
  useEffect(() => {
    if (!hub) return
    return hub.subscribe((kind, data) => {
      if (kind === 'reconnect') handlers.current.onReconnect()
      else handlers.current.onEvent(data)
    })
  }, [hub])
  return hub ? hub.status : own
}
