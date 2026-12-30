import { useCallback, useContext, useEffect, useRef, useState } from 'react'
import { SidebarContext } from '../design-system/SidebarContext'
import type { SidebarData } from '../pages/uiTypes'
import { useRouteEvents } from './liveEvents'
import type { LiveStatus } from './sseProtocol'

export interface LiveViewState<T> {
  data: T | null
  error: string | null
  loading: boolean
  live: LiveStatus
  /** Resolves once the refresh it requests has settled (success, error, or abort). */
  reload: () => Promise<void>
}

/** Max delay before an SSE burst triggers a reload; bursts are coalesced within this window. */
export const REFRESH_DEBOUNCE_MS = 150

/** One query generation: its abort controller plus the single-flight state for its loads. */
interface Run {
  ctl: AbortController
  busy: boolean
  again: boolean
  /** Highest reload request sequence this run's in-flight load was started to satisfy. */
  covered: number
}

/** A pending reload() caller, resolved only by a load started at or after its request. */
interface Waiter {
  seq: number
  resolve: () => void
}

/**
 * Load a JSON view model, reload it whenever /v1/events delivers a message or the stream
 * reconnects, and expose the LIVE/RECONNECTING status. Under a LiveEventsProvider the events come
 * from the router-root stream; otherwise the hook opens its own connection. The view's Sidebar,
 * when present, is published to the shell. `load` must be stable per query.
 *
 * Loads are single-flight: a refresh never aborts an in-flight request. Refreshes that arrive
 * while one is running collapse into a single follow-up load that starts once it settles, so
 * sustained event traffic can never cancel every request before it finishes.
 */
export function useLiveView<T>(
  load: (signal: AbortSignal) => Promise<T>,
  deps: unknown[],
  opts: { eventSourceFactory?: (url: string) => EventSource; enabled?: boolean } = {},
): LiveViewState<T> {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const [tick, setTick] = useState(0)
  const loadRef = useRef(load)
  loadRef.current = load
  const enabled = opts.enabled ?? true
  const runRef = useRef<Run | null>(null)
  // Each reload() call takes the next sequence number; waiters settle only once a load that
  // started at or after their own sequence has finished, never early on an older in-flight load.
  const reqSeqRef = useRef(0)
  const waitersRef = useRef<Waiter[]>([])

  const flushWaiters = useCallback((upTo: number) => {
    const ready = waitersRef.current.filter((w) => w.seq <= upTo)
    waitersRef.current = waitersRef.current.filter((w) => w.seq > upTo)
    for (const w of ready) w.resolve()
  }, [])

  // Start a load for the current query, or queue one follow-up if a load is already running.
  const runLoad = useCallback(() => {
    const run = runRef.current
    if (!run || run.ctl.signal.aborted) return
    if (run.busy) {
      run.again = true
      return
    }
    run.busy = true
    run.again = false
    run.covered = reqSeqRef.current
    loadRef
      .current(run.ctl.signal)
      .then((v) => {
        if (run.ctl.signal.aborted) return
        setData(v)
        setError(null)
      })
      .catch((e: unknown) => {
        if (run.ctl.signal.aborted) return
        setError(e instanceof Error ? e.message : String(e))
      })
      .finally(() => {
        run.busy = false
        // An aborted generation is superseded; its successor settles the waiters it inherits.
        if (run.ctl.signal.aborted) return
        flushWaiters(run.covered)
        if (run.again) runLoad()
        else setLoading(false)
      })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // A new query (deps) or enablement change starts a fresh generation and aborts the old one.
  useEffect(() => {
    if (!enabled) return
    const ctl = new AbortController()
    runRef.current = { ctl, busy: false, again: false, covered: 0 }
    setLoading(true)
    runLoad()
    return () => ctl.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, ...deps])

  // A disabled view never loads, so release any reload() callers instead of leaving them pending.
  useEffect(() => {
    if (!enabled) flushWaiters(Number.MAX_SAFE_INTEGER)
  }, [enabled, flushWaiters])

  // Refreshes reuse the current generation; they never abort the request in flight.
  useEffect(() => {
    if (tick === 0) return
    runLoad()
  }, [tick, runLoad])

  // Throttle, not debounce: the first event in a burst arms one timer and later events in the
  // window join it, so a steady stream still refreshes at least every REFRESH_DEBOUNCE_MS.
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const bump = useCallback(() => {
    if (timer.current) return
    timer.current = setTimeout(() => {
      timer.current = undefined
      setTick((n) => n + 1)
    }, REFRESH_DEBOUNCE_MS)
  }, [])
  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current)
    },
    [],
  )

  // Join the router-root stream when mounted under it; otherwise this hook's own connection.
  const live = useRouteEvents({
    onEvent: bump,
    onReconnect: bump,
    eventSourceFactory: opts.eventSourceFactory,
  })

  // Publish the view's sidebar counts and station indicators so the shell on every route stays current.
  const ctx = useContext(SidebarContext)
  const publish = ctx?.publish
  const publishStation = ctx?.publishStation
  useEffect(() => {
    const view = data as {
      Sidebar?: SidebarData
      DevMode?: boolean
      ReadOnly?: boolean
    } | null
    if (view?.Sidebar && publish) publish(view.Sidebar)
    if (publishStation) {
      const patch: { dev?: boolean; readOnly?: boolean; live: LiveStatus } = { live }
      if (typeof view?.DevMode === 'boolean') patch.dev = view.DevMode
      if (typeof view?.ReadOnly === 'boolean') patch.readOnly = view.ReadOnly
      publishStation(patch)
    }
  }, [data, live, publish, publishStation])

  const reload = useCallback(
    () =>
      new Promise<void>((resolve) => {
        waitersRef.current.push({ seq: ++reqSeqRef.current, resolve })
        setTick((n) => n + 1)
      }),
    [],
  )
  return { data, error, loading, live, reload }
}
