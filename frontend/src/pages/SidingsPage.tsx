import { Link, useSearchParams } from 'react-router-dom'
import { fetchSidings } from '../api/client'
import type { BoardRow, ProjectSummary, SidingsView } from '../api/types'
import type { LiveStatus } from '../api/sse'
import { useLiveView } from '../api/useLiveView'
import { DenseTable, type DenseColumn } from '../design-system/DenseTable'
import { Band } from '../design-system/Band'
import {
  Badge,
  CmdCopy,
  Disclosure,
  EmptyState,
  HonestValue,
  Notice,
  type Tone,
} from '../design-system/Primitives'
import { nextParams, paramOr, StaleBanner, type FilterParams } from './viewUtil'
import { AppShell } from '../design-system/AppShell'
import { NAV_LINES } from './nav'

export interface SidingsFilters {
  q: string
  source: string
  status: string
}

const TONE: Record<string, Tone> = { open: 'warn', triaged: 'info', resolved: 'ok', closed: 'ok' }

/** Starter command the operator copies to file a siding ticket; host-only, never executed here. */
export function starterCommand(slug: string): string {
  return `flapboard file --siding ${slug} --kind idea --title "<what you need>"`
}

/** Command that records the upstream repo for a siding; host-only. Replace OWNER/NAME before running. */
export function repoCommand(slug: string): string {
  return `flapboard projects update ${slug} --repo OWNER/NAME`
}

/**
 * Command for the empty state; host-only. Filing the first ticket with --siding creates the
 * siding (an external board), so it appears on /sidings. Replace SIDING with the slug first.
 */
export const EMPTY_STATE_COMMAND =
  'flapboard file --siding SIDING --kind idea --title "<what you need>"'

/** Link to a ticket from a board or sidings row, by its display ID (or canonical ID). */
function ticketLink(row: BoardRow) {
  return <Link to={`/tickets/${row.DisplayID || row.Ticket.id}`}>{row.Ticket.title}</Link>
}

const SOURCE_COLUMNS: DenseColumn<ProjectSummary>[] = [
  { key: 'slug', header: 'Siding', width: 160, render: (p) => p.slug },
  { key: 'name', header: 'Name', width: 240, render: (p) => p.display_name || 'no data' },
  { key: 'open', header: 'Open', width: 90, render: (p) => <HonestValue value={p.open_count} /> },
  {
    key: 'total',
    header: 'Total',
    width: 90,
    render: (p) => <HonestValue value={p.total_count} />,
  },
  { key: 'repo', header: 'Repo', width: 220, render: (p) => p.repo || 'no data' },
  {
    key: 'cmd',
    header: 'Starter',
    width: 260,
    render: (p) => <CmdCopy command={starterCommand(p.slug)} />,
  },
]

const TICKET_COLUMNS: DenseColumn<BoardRow>[] = [
  { key: 'id', header: 'ID', width: 120, render: (r) => r.DisplayID || r.Ticket.id },
  { key: 'title', header: 'Title', width: 360, render: ticketLink },
  { key: 'project', header: 'Siding', width: 140, render: (r) => r.Ticket.project },
  {
    key: 'status',
    header: 'Status',
    width: 120,
    render: (r) => <Badge tone={TONE[r.Ticket.status] ?? 'neutral'}>{r.Ticket.status}</Badge>,
  },
  { key: 'kind', header: 'Kind', width: 90, render: (r) => r.Ticket.kind },
]

export interface SidingsContentProps {
  view: SidingsView
  live: LiveStatus
  filters: SidingsFilters
  onFiltersChange: (change: Partial<SidingsFilters>) => void
}

/** Presentational Sidings page: summary, upstream disclosure, controls, and dense tables. */
export function SidingsContent({ view, live, filters, onFiltersChange }: SidingsContentProps) {
  // The server already applied q (ID, title, body, comments); render its rows as-is.
  const rows = view.Tickets ?? []
  const sources = view.Sources ?? []
  const missing = view.MissingRepoSidings ?? []

  return (
    <div className="ds-page" aria-label="Sidings">
      <header className="ds-page-head">
        <h1>Sidings</h1>
        <span className="ds-live" data-live={live} role="status">
          {live}
        </span>
      </header>

      <Band title="Summary">
        {view.SummaryUnavailable ? (
          <EmptyState title="no data">Siding summary could not be loaded.</EmptyState>
        ) : (
          <dl className="ds-summary">
            <dt>Sidings</dt>
            <dd>
              <HonestValue value={view.Summary.source_count} />
            </dd>
            <dt>Open</dt>
            <dd>
              <HonestValue value={view.Summary.open_count} />
            </dd>
            <dt>Total</dt>
            <dd>
              <HonestValue value={view.Summary.total_count} />
            </dd>
          </dl>
        )}
      </Band>

      <Disclosure summary="GitHub upstream">
        <p>
          Sidings file to GitHub through the host. Upstream filing is host-only; use the copyable
          starter command below.
        </p>
        {view.FallbackIssueURL ? (
          <a href={view.FallbackIssueURL} target="_blank" rel="noreferrer">
            Open a fallback issue
          </a>
        ) : (
          <span className="ds-absent">no data</span>
        )}
      </Disclosure>

      {missing.length > 0 && (
        <Notice tone="warn">
          Missing a repo: {missing.map((m) => m.slug).join(', ')}. Replace OWNER/NAME with the
          GitHub repo, then run:{' '}
          {missing.map((m) => (
            <CmdCopy key={m.slug} command={repoCommand(m.slug)} />
          ))}
        </Notice>
      )}

      <form
        className="ds-filter-bar"
        role="search"
        aria-label="Sidings filters"
        onSubmit={(e) => e.preventDefault()}
      >
        <label>
          Search
          <input
            type="search"
            name="q"
            value={filters.q}
            placeholder="ID, title, siding…"
            onChange={(e) => onFiltersChange({ q: e.target.value })}
          />
        </label>
        <label>
          Siding
          <select
            name="source"
            value={filters.source}
            onChange={(e) => onFiltersChange({ source: e.target.value })}
          >
            <option value="">all sidings</option>
            {sources.map((s) => (
              <option key={s.slug} value={s.slug}>
                {s.slug}
              </option>
            ))}
          </select>
        </label>
        <label>
          Status
          <select
            name="status"
            value={filters.status}
            onChange={(e) => onFiltersChange({ status: e.target.value })}
          >
            <option value="">all statuses</option>
            {(view.Statuses ?? []).map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </label>
      </form>

      <Band title="Sidings">
        {sources.length === 0 ? (
          <EmptyState title="No sidings yet">
            Filing the first ticket for a siding creates it, and it then appears here. Replace
            SIDING with the siding&apos;s slug, then run: <CmdCopy command={EMPTY_STATE_COMMAND} />
          </EmptyState>
        ) : (
          <DenseTable
            columns={SOURCE_COLUMNS}
            rows={sources}
            rowKey={(p) => p.slug}
            caption="Sidings"
          />
        )}
      </Band>

      <Band title="Siding tickets">
        {rows.length === 0 ? (
          <EmptyState title="No siding tickets match">
            Clear the search or filters to see more.
          </EmptyState>
        ) : (
          <DenseTable
            columns={TICKET_COLUMNS}
            rows={rows}
            rowKey={(r) => r.Ticket.id}
            caption="Siding tickets"
          />
        )}
      </Band>
    </div>
  )
}

/** Route container for `/sidings` and `/external`: URL-synced filters, live over SSE. */
export default function SidingsPage() {
  const [params, setParams] = useSearchParams()
  const filters: SidingsFilters = {
    q: paramOr(params, 'q'),
    source: paramOr(params, 'source'),
    status: paramOr(params, 'status'),
  }
  const serverKey = `${filters.q}|${filters.source}|${filters.status}`
  const live = useLiveView(
    (signal) =>
      fetchSidings({ q: filters.q, source: filters.source, status: filters.status }, signal),
    [serverKey],
  )

  function onFiltersChange(change: Partial<SidingsFilters>) {
    setParams((cur) => nextParams(cur, change as FilterParams), { replace: true })
  }

  let body
  if (live.data) {
    body = (
      <>
        {live.error && <StaleBanner error={live.error} onRetry={live.reload} />}
        <SidingsContent
          view={live.data}
          live={live.live}
          filters={filters}
          onFiltersChange={onFiltersChange}
        />
      </>
    )
  } else if (live.error) {
    body = (
      <div className="ds-page">
        <EmptyState title="Sidings unavailable">{live.error}</EmptyState>
      </div>
    )
  } else {
    body = (
      <div className="ds-page" aria-busy="true">
        Loading sidings…
      </div>
    )
  }
  return <AppShell lines={NAV_LINES}>{body}</AppShell>
}
