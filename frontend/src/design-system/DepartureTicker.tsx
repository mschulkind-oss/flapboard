import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import type { BoardRow } from '../api/types'
import { SplitFlapTicker } from './SplitFlapTicker'
import './departure.css'

/** Rotation period between departures (the old Solari board used about 4.6 seconds). */
export const DEPARTURE_PERIOD_MS = 4600

/** Flap text for one departure: canonical ID, lifecycle state, then the title. */
function label(row: BoardRow): string {
  return `${row.Ticket.id} ${row.Ticket.status.replace(/_/g, ' ')} ${row.Ticket.title}`.toUpperCase()
}

/**
 * DepartureTicker: the Concourse Solari departure display. Items come from view.TickerTickets, not
 * a synthetic counts string. The selection is held by canonical ID so an SSE refresh keeps the
 * same departure when it still exists. Motion stops under prefers-reduced-motion and while paused.
 */
export function DepartureTicker({ items }: { items: BoardRow[] }) {
  const [selected, setSelected] = useState<string | null>(null)
  const [paused, setPaused] = useState(false)
  const index = Math.max(
    0,
    items.findIndex((r) => r.Ticket.id === selected),
  )
  const count = items.length
  const current = count > 0 ? items[Math.min(index, count - 1)] : undefined

  useEffect(() => {
    if (paused || count < 2) return
    if (
      typeof window !== 'undefined' &&
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    )
      return
    // Advance from the displayed index, so the first tick moves past the fallback first item.
    const timer = window.setInterval(() => {
      const next = items[(index + 1) % count]
      if (next) setSelected(next.Ticket.id)
    }, DEPARTURE_PERIOD_MS)
    return () => window.clearInterval(timer)
  }, [paused, count, items, index])

  const next = () => {
    if (count === 0) return
    setSelected(items[(index + 1) % count]!.Ticket.id)
  }

  return (
    <section className="ds-departure" aria-label="Departures">
      <div className="ds-departure-housing">
        <span
          className="ds-departure-lamp"
          aria-hidden="true"
          data-paused={paused ? 'true' : undefined}
        />
        {current ? (
          <Link
            className="ds-departure-link"
            to={`/tickets/${current.DisplayID || current.Ticket.id}`}
            data-testid="departure-link"
          >
            <SplitFlapTicker text={label(current)} cells={56} />
          </Link>
        ) : (
          <SplitFlapTicker text="NO DEPARTURES" cells={56} />
        )}
        <span className="ds-departure-counter">{count > 0 ? `${index + 1}/${count}` : '0/0'}</span>
        <button type="button" className="ds-departure-btn" onClick={next} disabled={count < 2}>
          Next
        </button>
        <button
          type="button"
          className="ds-departure-btn"
          aria-pressed={paused}
          onClick={() => setPaused((p) => !p)}
          disabled={count < 2}
        >
          {paused ? 'Play' : 'Pause'}
        </button>
      </div>
    </section>
  )
}
