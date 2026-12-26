import { useState } from 'react'
import { Link } from 'react-router-dom'
import { setHumanRank, setTicketPriority } from '../api/client'
import type { BoardRow } from '../api/types'
import { RelativeTime } from './RelativeTime'
import './NeedsYou.css'

export const PRIORITIES = ['urgent', 'high', 'normal', 'low'] as const

export interface NeedsYouProps {
  rows: BoardRow[] | null | undefined
  unavailable?: boolean
  readOnly?: boolean
  onChanged?: () => void
}

/** Priority and rank controls for one queue row. Each write refreshes the shared queue. */
function RowControls({
  row,
  readOnly,
  onChanged,
}: {
  row: BoardRow
  readOnly: boolean
  onChanged?: () => void
}) {
  const t = row.Ticket
  const [rank, setRank] = useState(t.human_rank === undefined ? '' : String(t.human_rank))
  const [error, setError] = useState<string | null>(null)

  async function run(action: () => Promise<unknown>) {
    setError(null)
    try {
      await action()
      onChanged?.()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'update failed')
    }
  }

  function applyRank(value: number | null) {
    void run(() => setHumanRank(t.id, value))
  }

  return (
    <div className="needs-you-controls">
      <label className="needs-you-field">
        <span className="needs-you-label">Priority</span>
        <select
          aria-label={`Priority for ${row.DisplayID}`}
          value={t.priority}
          disabled={readOnly}
          onChange={(e) => void run(() => setTicketPriority(t.id, e.target.value))}
        >
          {PRIORITIES.map((p) => (
            <option key={p} value={p}>
              {p}
            </option>
          ))}
        </select>
      </label>
      <label className="needs-you-field">
        <span className="needs-you-label">Rank</span>
        <input
          type="number"
          aria-label={`Rank for ${row.DisplayID}`}
          value={rank}
          disabled={readOnly}
          onChange={(e) => setRank(e.target.value)}
        />
      </label>
      <button
        type="button"
        className="btn btn-muted"
        disabled={readOnly || rank.trim() === ''}
        onClick={() => applyRank(Number(rank))}
      >
        Set rank
      </button>
      <button
        type="button"
        className="btn btn-muted"
        disabled={readOnly || t.human_rank === undefined}
        onClick={() => {
          setRank('')
          applyRank(null)
        }}
      >
        Clear rank
      </button>
      {error && (
        <p role="alert" className="needs-you-error">
          {error}
        </p>
      )}
    </div>
  )
}

/** Needs You queue: open request tickets in shared queue order, with calm self-filed markers. */
export function NeedsYouStrip({ rows, unavailable, readOnly, onChanged }: NeedsYouProps) {
  const items = rows ?? []
  return (
    <section className="needs-you" aria-label="Needs You">
      <h2 className="needs-you-title">Needs You</h2>
      {unavailable ? (
        <p role="alert" className="needs-you-empty">
          Needs You is unavailable right now.
        </p>
      ) : items.length === 0 ? (
        <p className="needs-you-empty">Nothing needs you right now.</p>
      ) : (
        <ol className="needs-you-list">
          {items.map((row) => {
            const t = row.Ticket
            const req = t.request
            return (
              <li key={t.id} className="needs-you-row" data-testid="needs-you-row">
                <div className="needs-you-head">
                  <span className="needs-you-type">{req?.type ?? 'request'}</span>
                  <span className="needs-you-status">{t.status}</span>
                  <span className="needs-you-priority">{t.priority}</span>
                  <span className="needs-you-rank">
                    {t.human_rank === undefined ? (
                      <>
                        unranked
                        {req?.filed_at && (
                          <>
                            {' · filed '}
                            <RelativeTime value={req.filed_at} />
                          </>
                        )}
                      </>
                    ) : (
                      `rank ${t.human_rank}`
                    )}
                  </span>
                  {t.self_filed && <span className="needs-you-self">self-filed</span>}
                </div>
                <div className="needs-you-title-row">
                  <Link to={`/tickets/${encodeURIComponent(t.id)}`}>
                    <code>{row.DisplayID}</code> {t.title}
                  </Link>
                  {req && req.requester === '' && (
                    <span className="needs-you-redacted muted">requester hidden</span>
                  )}
                </div>
                <RowControls row={row} readOnly={Boolean(readOnly)} onChanged={onChanged} />
              </li>
            )
          })}
        </ol>
      )}
    </section>
  )
}
