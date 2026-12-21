import { Link } from 'react-router-dom'
import type { BoardRow } from '../api/types'
import { RelativeTime } from '../components/RelativeTime'
import { Badge, type Tone } from './Primitives'
import './dispatch.css'

/**
 * DispatchTable: the narrative ticket-queue family (DESIGN.md §4, parity-recovery §2.1). Compact
 * metadata tracks (ID, optional LINE, STATE, UPDATED, REPORTER) plus one flexible DISPATCH track
 * for the title, labels, reply count and conditional flags. Plain rows reserve no empty flag or
 * reply rows. Rectangular matrices keep using DenseTable.
 */
export interface DispatchTableProps {
  caption: string
  rows: BoardRow[]
  /** Show the LINE column (omitted on single-project incoming views). */
  showLine: boolean
  lineHeader?: 'LINE' | 'TARGET LINE'
  /** Header for the time track: UPDATED on the board, CLEARED in Recently Cleared. */
  timeHeader?: 'UPDATED' | 'CLEARED'
}

const STATUS_TONE: Record<string, Tone> = {
  open: 'warn',
  triaged: 'info',
  in_progress: 'info',
  needs_info: 'danger',
  paused: 'neutral',
  resolved: 'ok',
  closed: 'ok',
  wontfix: 'neutral',
}

function ticketHref(row: BoardRow): string {
  return `/tickets/${row.DisplayID || row.Ticket.id}`
}

export function DispatchTable({
  caption,
  rows,
  showLine,
  lineHeader = 'LINE',
  timeHeader = 'UPDATED',
}: DispatchTableProps) {
  return (
    <table className="ds-dispatch" aria-label={caption}>
      <thead>
        <tr>
          <th scope="col" className="ds-dp-id">
            ID
          </th>
          {showLine ? (
            <th scope="col" className="ds-dp-line">
              {lineHeader}
            </th>
          ) : null}
          <th scope="col" className="ds-dp-state">
            STATE
          </th>
          <th scope="col" className="ds-dp-dispatch">
            DISPATCH
          </th>
          <th scope="col" className="ds-dp-time">
            {timeHeader}
          </th>
          <th scope="col" className="ds-dp-reporter">
            REPORTER
          </th>
        </tr>
      </thead>
      <tbody>
        {rows.map((row) => {
          const t = row.Ticket
          const labels = t.labels ?? []
          const topics = t.topics ?? []
          const replies = row.CommentCount
          const flags = Boolean(t.severity) || Boolean(row.ExternalShortRef)
          return (
            <tr key={t.id}>
              <td className="ds-dp-id">
                <Link className="ds-dp-canon" to={ticketHref(row)}>
                  {t.id}
                </Link>
              </td>
              {showLine ? (
                <td className="ds-dp-line">
                  <span className="ds-dp-chip">{t.project}</span>
                </td>
              ) : null}
              <td className="ds-dp-state">
                <Badge tone={STATUS_TONE[t.status] ?? 'neutral'}>{t.status || 'no data'}</Badge>
                <span className="ds-dp-kind">{t.kind}</span>
                {t.priority && t.priority !== 'normal' ? (
                  <span className="ds-dp-prio" data-priority={t.priority}>
                    {t.priority}
                  </span>
                ) : null}
              </td>
              <td className="ds-dp-dispatch">
                <Link className="ds-dp-title" to={ticketHref(row)}>
                  {t.title}
                </Link>
                {labels.length + topics.length > 0 ? (
                  <span className="ds-dp-labels">
                    {[...labels, ...topics].map((l) => (
                      <span className="ds-dp-label" key={l}>
                        {l}
                      </span>
                    ))}
                  </span>
                ) : null}
                {replies > 0 ? (
                  <span className="reply-pill">{`${replies} ${replies === 1 ? 'reply' : 'replies'}`}</span>
                ) : null}
                {flags ? (
                  <span className="dispatch-flags">
                    {t.severity ? (
                      <span className="ds-dp-severity" data-severity={t.severity}>
                        {t.severity}
                      </span>
                    ) : null}
                    {row.ExternalShortRef ? (
                      <span className="ds-dp-external">{row.ExternalShortRef}</span>
                    ) : null}
                  </span>
                ) : null}
              </td>
              <td className="ds-dp-time">
                <RelativeTime value={t.updated_at} />
              </td>
              <td className="ds-dp-reporter">{row.ReporterDisplay || t.reporter || ''}</td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}
