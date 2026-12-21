import { useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import type { BoardRow } from '../api/types'
import './departure.css'

/** Rotation period between departures (verbatim b5846ed^: 4.6 seconds). */
export const DEPARTURE_PERIOD_MS = 4600

const PAUSE_STORAGE_KEY = 'flapboard.solari.paused'
const WHEEL = ' ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-/:.#_'
const ID_LEN = 12
const ST_LEN = 11
const CELL_PITCH_PX = 17 // 15px cell + 2px gap

function readPausedPref(): boolean {
  try {
    return window.localStorage.getItem(PAUSE_STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  )
}

function normalizeChar(ch: string | undefined): string {
  const up = (ch || ' ').toUpperCase()
  return WHEEL.includes(up) ? up : ' '
}

function computeCols(widthPx: number): number {
  if (!widthPx || widthPx <= 0) return 52
  return Math.max(18, Math.min(76, Math.floor((widthPx - 4) / CELL_PITCH_PX)))
}

function formatDeparture(row: BoardRow | undefined, cols: number): string {
  if (!row) {
    return 'NO DEPARTURES'.slice(0, cols).padEnd(cols, ' ')
  }
  const idPart = row.Ticket.id.toUpperCase().slice(0, ID_LEN).padEnd(ID_LEN, ' ')
  const stPart = row.Ticket.status
    .replace(/_/g, ' ')
    .toUpperCase()
    .slice(0, ST_LEN)
    .padEnd(ST_LEN, ' ')
  const titleLen = Math.max(4, cols - ID_LEN - ST_LEN - 2)
  const titlePart = row.Ticket.title.toUpperCase().slice(0, titleLen).padEnd(titleLen, ' ')
  return `${idPart} ${stPart} ${titlePart}`.slice(0, cols).padEnd(cols, ' ')
}

function cellRole(index: number): 'sf-id' | 'sf-status' | 'sf-title' {
  if (index < ID_LEN) return 'sf-id'
  if (index >= ID_LEN + 1 && index < ID_LEN + 1 + ST_LEN) return 'sf-status'
  return 'sf-title'
}

interface CellState {
  prev: string
  cur: string
  flipKey: number
}

/**
 * DepartureTicker: the Concourse mechanical Solari split-flap departure display (verbatim b5846ed^).
 * Dynamically computes cell count via ResizeObserver so cells physically never wrap onto 2 lines.
 * Holds selection by canonical ID across SSE refreshes without resetting the rotation interval.
 */
export function DepartureTicker({ items }: { items: BoardRow[] }) {
  const [selected, setSelected] = useState<string | null>(null)
  const [paused, setPaused] = useState<boolean>(readPausedPref)
  const [cols, setCols] = useState<number>(52)
  const cellsRef = useRef<HTMLDivElement | null>(null)

  const count = items.length
  const index = Math.max(
    0,
    items.findIndex((r) => r.Ticket.id === selected),
  )
  const current = count > 0 ? items[Math.min(index, count - 1)] : undefined
  const targetText = useMemo(() => formatDeparture(current, cols), [current, cols])

  // Keep latest items & index in refs so SSE refreshes never tear down the rotation timer.
  const itemsRef = useRef(items)
  itemsRef.current = items
  const indexRef = useRef(index)
  indexRef.current = index

  // Dynamic single-row cell allocation via ResizeObserver.
  useEffect(() => {
    const el = cellsRef.current
    if (!el) return
    const update = () => {
      const next = computeCols(el.clientWidth)
      setCols((prev) => (prev === next ? prev : next))
    }
    update()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  // Stable auto-rotation interval.
  useEffect(() => {
    if (paused || count < 2 || prefersReducedMotion()) return
    const timer = window.setInterval(() => {
      const list = itemsRef.current
      if (list.length < 2) return
      const nextItem = list[(indexRef.current + 1) % list.length]
      if (nextItem) setSelected(nextItem.Ticket.id)
    }, DEPARTURE_PERIOD_MS)
    return () => window.clearInterval(timer)
  }, [paused, count])

  // Per-cell split-flap character state with staggered flip transitions.
  const [cells, setCells] = useState<CellState[]>(() =>
    Array.from(targetText, (ch) => {
      const c = normalizeChar(ch)
      return { prev: c, cur: c, flipKey: 0 }
    }),
  )

  useEffect(() => {
    const reduced = prefersReducedMotion()
    const targetChars = Array.from(targetText, normalizeChar)

    if (reduced) {
      setCells(targetChars.map((c) => ({ prev: c, cur: c, flipKey: 0 })))
      return
    }

    const timers: number[] = []
    setCells((prevCells) => {
      const resized: CellState[] = targetChars.map((ch, i) => {
        const existing = prevCells[i]
        if (!existing) return { prev: ch, cur: ch, flipKey: 0 }
        return existing
      })
      targetChars.forEach((ch, i) => {
        const existing = resized[i]
        if (!existing || existing.cur === ch) return
        const t = window.setTimeout(() => {
          setCells((curCells) => {
            const cell = curCells[i]
            if (!cell || cell.cur === ch) return curCells
            const copy = curCells.slice()
            copy[i] = { prev: cell.cur, cur: ch, flipKey: cell.flipKey + 1 }
            return copy
          })
        }, i * 14)
        timers.push(t)
      })
      return resized
    })

    return () => {
      timers.forEach((t) => window.clearTimeout(t))
    }
  }, [targetText])

  const next = () => {
    if (count === 0) return
    setSelected(items[(index + 1) % count]!.Ticket.id)
  }

  const togglePause = () => {
    setPaused((prev) => {
      const nextPaused = !prev
      try {
        window.localStorage.setItem(PAUSE_STORAGE_KEY, nextPaused ? '1' : '0')
      } catch {
        /* storage unavailable */
      }
      return nextPaused
    })
  }

  const cellStrip = (
    <div
      ref={cellsRef}
      className="solari-cells"
      role="img"
      aria-label={
        current
          ? `${current.Ticket.id} ${current.Ticket.status.replace(/_/g, ' ')} ${current.Ticket.title}`
          : 'No departures'
      }
    >
      {cells.map((cell, i) => {
        const role = cellRole(i)
        const isSpace = cell.cur === ' '
        const flipping = cell.flipKey > 0 && cell.prev !== cell.cur
        return (
          <span
            key={i}
            className="sf-cell ds-ticker-cell"
            data-role={role}
            data-space={isSpace ? 'true' : undefined}
            aria-hidden="true"
          >
            <span className="sf-half sf-top">
              <span>{cell.cur}</span>
            </span>
            <span className="sf-half sf-bottom">
              <span>{cell.cur}</span>
            </span>
            {flipping ? (
              <span key={`t-${cell.flipKey}`} className="sf-half sf-top sf-flip-top">
                <span>{cell.prev}</span>
              </span>
            ) : null}
            {flipping ? (
              <span key={`b-${cell.flipKey}`} className="sf-half sf-bottom sf-flip-bottom">
                <span>{cell.cur}</span>
              </span>
            ) : null}
          </span>
        )
      })}
    </div>
  )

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
            title={`Open ${current.Ticket.id}: ${current.Ticket.title}`}
          >
            {cellStrip}
          </Link>
        ) : (
          <div className="ds-departure-link">{cellStrip}</div>
        )}
        <div className="solari-controls">
          <span className="ds-departure-counter">
            {count > 0 ? `${index + 1}/${count}` : '0/0'}
          </span>
          <button
            type="button"
            className="ds-departure-btn"
            onClick={next}
            disabled={count < 2}
            title="Flip to next ticket"
          >
            NEXT ▸
          </button>
          <button
            type="button"
            className="ds-departure-btn"
            aria-pressed={paused}
            onClick={togglePause}
            disabled={count < 2}
            title="Pause or resume ticker"
          >
            {paused ? 'PLAY' : 'PAUSE'}
          </button>
        </div>
      </div>
    </section>
  )
}
