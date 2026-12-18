import { useEffect, useRef, useState } from 'react'
import { API_BASE } from './client'

/** LIVE while the /v1/events stream is open; RECONNECTING between a drop and the next open. */
export type LiveStatus = 'CONNECTING' | 'LIVE' | 'RECONNECTING'

/**
 * Named /v1/events types the server emits (`event: <type>`). EventSource only routes unnamed
 * frames to onmessage, so each of these needs its own listener or live refresh never fires.
 * `resync_required` tells the client its cursor fell behind; it also triggers a reload.
 */
export const LIVE_EVENT_TYPES = [
  'ticket.acked',
  'ticket.admitted',
  'ticket.all_dependencies_resolved',
  'ticket.build_approved',
  'ticket.cleared',
  'ticket.created',
  'ticket.declined',
  'ticket.defect_verification_cleared',
  'ticket.defect_verified',
  'ticket.dependency_resolved',
  'ticket.moved',
  'ticket.outbox_skipped',
  'ticket.pr_action_executed',
  'ticket.pr_action_proposed',
  'ticket.pr_action_rejected',
  'ticket.status_changed',
  'ticket.updated',
  'ticket.upstreamed',
  'ticket.watchers_changed',
  'comment.created',
  'comment.updated',
  'comment.resolved',
  'comment.reopened',
  'comment.rejected',
  'comment.published',
  'comment.publish_failed',
  'project.adopted',
  'project.updated',
  'roadmap.key_vanished',
  'roadmap.rename_suspected',
  'store.reindexed',
  'resync_required',
] as const

/** Backoff schedule (ms) for reconnect attempts; the last value repeats. */
export const RECONNECT_DELAYS = [500, 1000, 2000, 5000, 10000]

export function reconnectDelay(attempt: number): number {
  const i = Math.min(Math.max(attempt, 0), RECONNECT_DELAYS.length - 1)
  return RECONNECT_DELAYS[i]
}

export interface EventStreamOptions {
  /** Called for every SSE message with its parsed JSON payload (non-JSON is passed as raw text). */
  onEvent: (data: unknown) => void
  /** Called on every successful open (first connect and reconnects) to refresh what may be missed. */
  onReconnect?: () => void
  /** Stream path, default /v1/events. */
  path?: string
  /** Injectable for tests; defaults to the global EventSource. */
  eventSourceFactory?: (url: string) => EventSource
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

  useEffect(() => {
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
      source = make(API_BASE + (optsRef.current.path ?? '/v1/events'))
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
  }, [])

  return status
}
