import type { ReactNode } from 'react'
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
  /** When set, row metadata chips are buttons that report the filter they stand for. */
  onFilter?: (filter: DispatchFilter) => void
  /** The current filter values, used to mark chips whose filter is applied (aria-pressed). */
  activeFilters?: Partial<Record<DispatchFilterKey, string>>
}

/** Board filters a row metadata chip can apply or toggle. */
export type DispatchFilterKey =
  'project' | 'status' | 'kind' | 'priority' | 'severity' | 'topic' | 'label'

export interface DispatchFilter {
  key: DispatchFilterKey
  value: string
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

interface MetaChipProps {
  filter: DispatchFilter
  className: string
  onFilter?: (filter: DispatchFilter) => void
  activeFilters?: Partial<Record<DispatchFilterKey, string>>
  /** Data attribute the stylesheet keys on (data-priority, data-severity). */
  data?: Record<string, string>
  children: ReactNode
}

/** A row metadata chip: a plain element without onFilter, else a button that applies or toggles its filter. */
function MetaChip({ filter, className, onFilter, activeFilters, data, children }: MetaChipProps) {
  if (!onFilter) {
    return (
      <span className={className} {...data}>
        {children}
      </span>
    )
  }
  const active = activeFilters?.[filter.key] === filter.value
  return (
    <button
      type="button"
      className={`${className} ds-dp-filter`}
      {...data}
      aria-pressed={active}
      aria-label={`Filter ${filter.key}: ${filter.value}`}
      title={`Filter ${filter.key}: ${filter.value}`}
      onClick={() => onFilter(filter)}
    >
      {children}
    </button>
  )
}

export function DispatchTable({
  caption,
  rows,
  showLine,
  lineHeader = 'LINE',
  timeHeader = 'UPDATED',
  onFilter,
  activeFilters,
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
          const flags = Boolean(t.severity) || Boolean(row.ExternalShortRef) || row.SurveyTotal > 0
          return (
            <tr key={t.id}>
              <td className="ds-dp-id">
                <Link className="ds-dp-canon" to={ticketHref(row)}>
                  {t.id}
                </Link>
              </td>
              {showLine ? (
                <td className="ds-dp-line">
                  <MetaChip
                    className="ds-dp-chip"
                    filter={{ key: 'project', value: t.project }}
                    onFilter={onFilter}
                    activeFilters={activeFilters}
                  >
                    {t.project}
                  </MetaChip>
                </td>
              ) : null}
              <td className="ds-dp-state">
                <Badge tone={STATUS_TONE[t.status] ?? 'neutral'}>{t.status || 'no data'}</Badge>
                <MetaChip
                  className="ds-dp-kind"
                  filter={{ key: 'kind', value: t.kind }}
                  onFilter={onFilter}
                  activeFilters={activeFilters}
                >
                  {t.kind}
                </MetaChip>
                {t.priority && t.priority !== 'normal' ? (
                  <MetaChip
                    className="ds-dp-prio"
                    data={{ 'data-priority': t.priority }}
                    filter={{ key: 'priority', value: t.priority }}
                    onFilter={onFilter}
                    activeFilters={activeFilters}
                  >
                    {t.priority}
                  </MetaChip>
                ) : null}
              </td>
              <td className="ds-dp-dispatch">
                <Link className="ds-dp-title" to={ticketHref(row)}>
                  {t.title}
                </Link>
                {row.Snippet ? <p className="ds-dp-snippet">{row.Snippet}</p> : null}
                {labels.length + topics.length > 0 ? (
                  <span className="ds-dp-labels">
                    {labels.map((l) => (
                      <MetaChip
                        key={`label:${l}`}
                        className="ds-dp-label"
                        filter={{ key: 'label', value: l }}
                        onFilter={onFilter}
                        activeFilters={activeFilters}
                      >
                        {l}
                      </MetaChip>
                    ))}
                    {topics.map((tp) => (
                      <MetaChip
                        key={`topic:${tp}`}
                        className="ds-dp-label"
                        filter={{ key: 'topic', value: tp }}
                        onFilter={onFilter}
                        activeFilters={activeFilters}
                      >
                        {tp}
                      </MetaChip>
                    ))}
                  </span>
                ) : null}
                {replies > 0 ? (
                  <span className="reply-pill">{`${replies} ${replies === 1 ? 'reply' : 'replies'}`}</span>
                ) : null}
                {flags ? (
                  <span className="dispatch-flags">
                    {t.severity ? (
                      <MetaChip
                        className="ds-dp-severity"
                        data={{ 'data-severity': t.severity }}
                        filter={{ key: 'severity', value: t.severity }}
                        onFilter={onFilter}
                        activeFilters={activeFilters}
                      >
                        {t.severity}
                      </MetaChip>
                    ) : null}
                    {row.SurveyTotal > 0 ? (
                      <span className="ds-dp-survey">{`${row.SurveyResponded}/${row.SurveyTotal} survey`}</span>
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
