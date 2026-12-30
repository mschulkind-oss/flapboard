import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import type { BoardRow } from '../api/types'
import { safeExternalHref } from '../api/safeUrl'
import { RelativeTime } from '../components/RelativeTime'
import './dispatch.css'

/**
 * DispatchTable: the narrative ticket-queue family (verbatim b5846ed^ visual vocabulary).
 * Compact metadata tracks (ID, optional LINE, STATE, UPDATED, REPORTER) plus one flexible
 * DISPATCH track for crisp --text title, labels/topics, speech-bubble reply count, and semantic
 * severity / survey / external flags.
 */
export interface DispatchTableProps {
  caption: string
  rows: BoardRow[]
  /** Show the LINE column (omitted on single-project incoming views). */
  showLine: boolean
  lineHeader?: 'LINE' | 'TARGET LINE' | 'SIDING'
  dispatchHeader?: 'DISPATCH' | 'FRICTION & REPRO'
  /** Header for the time track: UPDATED on the board, CLEARED in Recently Cleared. */
  timeHeader?: 'UPDATED' | 'CLEARED'
  /** Style rows as cleared (green ID, muted title). */
  cleared?: boolean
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

function ticketHref(row: BoardRow): string {
  return `/tickets/${row.DisplayID || row.Ticket.id}`
}

interface MetaChipProps {
  filter: DispatchFilter
  className: string
  onFilter?: (filter: DispatchFilter) => void
  activeFilters?: Partial<Record<DispatchFilterKey, string>>
  data?: Record<string, string>
  children: ReactNode
}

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
  dispatchHeader = 'DISPATCH',
  timeHeader = 'UPDATED',
  cleared = false,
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
            {dispatchHeader}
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
          const ext = t.external_ref ?? null
          const ciStatus =
            t.context?.ci_status && t.context.ci_status !== 'none' ? t.context.ci_status : ''
          const hasFlags =
            Boolean(t.severity) ||
            Boolean(row.ExternalShortRef) ||
            Boolean(ciStatus) ||
            row.SurveyTotal > 0
          const hasMeta = labels.length + topics.length > 0 || replies > 0 || hasFlags
          const extParts = [
            ext?.key,
            ext?.direction,
            ext?.head_sha ? ext.head_sha.slice(0, 7) : '',
            ciStatus ? `CI ${ciStatus}` : '',
            ext?.state,
          ].filter(Boolean)
          const extTitle = extParts.length
            ? `Linked to GitHub (${extParts.join(' · ')})`
            : `Linked ${row.ExternalShortRef}`
          const ghIcon = (
            <svg
              className="gh-icon"
              viewBox="0 0 16 16"
              width="12"
              height="12"
              fill="currentColor"
              aria-hidden="true"
            >
              <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z" />
            </svg>
          )
          const extContent = (
            <>
              {ghIcon}
              <span>{row.ExternalShortRef}</span>
              {ext?.state ? (
                <span className={`ext-state ext-state-${ext.state}`}>{ext.state}</span>
              ) : null}
            </>
          )
          return (
            <tr key={t.id} className={cleared ? 'row-cleared' : undefined}>
              <td className="ds-dp-id">
                <Link className="ds-dp-canon" to={ticketHref(row)}>
                  {t.id}
                </Link>
              </td>
              {showLine ? (
                <td className="ds-dp-line">
                  <MetaChip
                    className="ds-dp-chip"
                    data={t.project === 'inbox' ? { 'data-inbox': 'true' } : undefined}
                    filter={{ key: 'project', value: t.project }}
                    onFilter={onFilter}
                    activeFilters={activeFilters}
                  >
                    {t.project}
                  </MetaChip>
                </td>
              ) : null}
              <td className="ds-dp-state">
                <span className="state-cluster">
                  <MetaChip
                    className="status-pill"
                    data={t.status ? { 'data-status': t.status } : undefined}
                    filter={{ key: 'status', value: t.status }}
                    onFilter={onFilter}
                    activeFilters={activeFilters}
                  >
                    {t.status ? t.status.toUpperCase() : 'NO DATA'}
                  </MetaChip>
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
                </span>
              </td>
              <td className="ds-dp-dispatch">
                <Link className="ds-dp-title" to={ticketHref(row)}>
                  {t.title}
                </Link>
                {row.Snippet ? <p className="ds-dp-snippet">{row.Snippet}</p> : null}
                {t.self_filed ? <span className="needs-you-self">self-filed</span> : null}
                {hasMeta ? (
                  <div className="ds-dp-meta-line">
                    {labels.length + topics.length > 0 ? (
                      <span className="ds-dp-labels">
                        {topics.map((tp) => (
                          <MetaChip
                            key={`topic:${tp}`}
                            className="ds-dp-label"
                            filter={{ key: 'topic', value: tp }}
                            onFilter={onFilter}
                            activeFilters={activeFilters}
                          >
                            #{tp}
                          </MetaChip>
                        ))}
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
                      </span>
                    ) : null}
                    {replies > 0 ? (
                      <span
                        className="reply-pill"
                        title={`${replies} ${replies === 1 ? 'reply' : 'replies'}`}
                      >
                        <svg
                          viewBox="0 0 16 16"
                          width="12"
                          height="12"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="1.4"
                          aria-hidden="true"
                        >
                          <path d="M2 2.5h12v8H8l-3.5 3v-3H2z" />
                        </svg>
                        {replies}
                      </span>
                    ) : null}
                    {hasFlags ? (
                      <span className="dispatch-flags">
                        {row.SurveyTotal > 0 ? (
                          <span
                            className="ds-dp-survey"
                            title={`Survey: ${row.SurveyResponded}/${row.SurveyTotal} responded`}
                          >
                            SURVEY {row.SurveyResponded}/{row.SurveyTotal}
                          </span>
                        ) : null}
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
                        {row.ExternalShortRef ? (
                          ext?.url ? (
                            <a
                              className="ds-dp-external"
                              href={safeExternalHref(ext.url)}
                              target="_blank"
                              rel="noopener noreferrer"
                              aria-label={`Linked ${row.ExternalShortRef}`}
                              title={extTitle}
                            >
                              {extContent}
                            </a>
                          ) : (
                            <span
                              className="ds-dp-external"
                              aria-label={`Linked ${row.ExternalShortRef}`}
                              title={extTitle}
                            >
                              {extContent}
                            </span>
                          )
                        ) : null}
                        {ciStatus ? (
                          <span
                            className={`ci-badge ci-${ciStatus}`}
                            title={`CI status: ${ciStatus}`}
                          >
                            CI {ciStatus}
                          </span>
                        ) : null}
                      </span>
                    ) : null}
                  </div>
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
