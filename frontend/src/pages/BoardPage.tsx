import { Link, useSearchParams } from 'react-router-dom'
import { fetchBoard } from '../api/client'
import type { BoardRow, BoardView } from '../api/types'
import type { LiveStatus } from '../api/sse'
import { useLiveView } from '../api/useLiveView'
import { DenseTable, type DenseColumn } from '../design-system/DenseTable'
import { SplitFlapTicker } from '../design-system/SplitFlapTicker'
import { Band } from '../design-system/Band'
import {
  Badge,
  CmdCopy,
  Disclosure,
  EmptyState,
  HonestValue,
  type Tone,
} from '../design-system/Primitives'
import { RelativeTime } from '../components/RelativeTime'
import { nextParams, paramOr, Spark, StaleBanner, type FilterParams } from './viewUtil'
import { AppShell } from '../design-system/AppShell'
import { NAV_LINES } from './nav'

export interface BoardFilters {
  q: string
  project: string
  status: string
  kind: string
  window: string
}

/** Activity windows the server accepts for /v1/ui/board; anything else falls back to 24h. */
export const BOARD_WINDOWS = ['6h', '24h', '7d'] as const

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

function statusBadge(status: string) {
  return <Badge tone={STATUS_TONE[status] ?? 'neutral'}>{status || 'no data'}</Badge>
}

/** Link to a ticket from a board or sidings row, by its display ID (or canonical ID). */
function ticketLink(row: BoardRow) {
  return <Link to={`/tickets/${row.DisplayID || row.Ticket.id}`}>{row.Ticket.title}</Link>
}

const DISPATCH_COLUMNS: DenseColumn<BoardRow>[] = [
  { key: 'id', header: 'ID', width: 120, render: (r) => r.DisplayID || r.Ticket.id },
  { key: 'title', header: 'Title', width: 340, render: ticketLink },
  { key: 'project', header: 'Project', width: 120, render: (r) => r.Ticket.project },
  { key: 'kind', header: 'Kind', width: 90, render: (r) => r.Ticket.kind },
  { key: 'status', header: 'Status', width: 120, render: (r) => statusBadge(r.Ticket.status) },
  {
    key: 'updated',
    header: 'Age / Updated',
    width: 130,
    render: (r) => <RelativeTime value={r.Ticket.updated_at} />,
  },
  { key: 'priority', header: 'Priority', width: 90, render: (r) => r.Ticket.priority },
]

const CLEARED_COLUMNS: DenseColumn<BoardRow>[] = [
  { key: 'id', header: 'ID', width: 120, render: (r) => r.DisplayID || r.Ticket.id },
  { key: 'title', header: 'Title', width: 340, render: ticketLink },
  { key: 'project', header: 'Project', width: 120, render: (r) => r.Ticket.project },
  { key: 'status', header: 'Status', width: 120, render: (r) => statusBadge(r.Ticket.status) },
]

/** Filters that narrow the board. The default Status (`active`) is the server's baseline, not a filter. */
function activeFilterChips(filters: BoardFilters): { key: keyof BoardFilters; label: string }[] {
  const chips: { key: keyof BoardFilters; label: string }[] = []
  if (filters.q) chips.push({ key: 'q', label: `Search: ${filters.q}` })
  if (filters.project) chips.push({ key: 'project', label: `Project: ${filters.project}` })
  if (filters.status && filters.status !== 'active')
    chips.push({ key: 'status', label: `Status: ${filters.status}` })
  if (filters.kind) chips.push({ key: 'kind', label: `Kind: ${filters.kind}` })
  return chips
}

export interface BoardContentProps {
  view: BoardView
  live: LiveStatus
  filters: BoardFilters
  onFiltersChange: (change: Partial<BoardFilters>) => void
}

/** Presentational Concourse board: renders a BoardView with filters, no fetching. */
export function BoardContent({ view, live, filters, onFiltersChange }: BoardContentProps) {
  // The server already applied q (ID, title, body, comments); render its rows as-is.
  const rows = view.Tickets ?? []
  const cleared = view.RecentlyCleared ?? []
  const flow = view.Flow
  const waiting = view.Flow.WaitingProjects ?? []
  const ticker = `${view.TotalCount} tickets · ${flow.ActiveCount} active`
  const chips = activeFilterChips(filters)
  const filtered = chips.length > 0

  return (
    <div className="ds-page" aria-label="Concourse board">
      <header className="ds-page-head">
        <SplitFlapTicker text={ticker} cells={32} />
        <span className="ds-live" data-live={live} role="status">
          {live}
        </span>
      </header>

      <form
        className="ds-filter-bar"
        role="search"
        aria-label="Board filters"
        onSubmit={(e) => e.preventDefault()}
      >
        <label>
          Search
          <input
            type="search"
            name="q"
            value={filters.q}
            placeholder="ID, title, project…"
            onChange={(e) => onFiltersChange({ q: e.target.value })}
          />
        </label>
        <label>
          Project
          <select
            name="project"
            value={filters.project}
            onChange={(e) => onFiltersChange({ project: e.target.value })}
          >
            <option value="">all projects</option>
            {(view.Projects ?? []).map((p) => (
              <option key={p} value={p}>
                {p}
              </option>
            ))}
          </select>
        </label>
        <label>
          Status
          <select
            name="status"
            value={filters.status === 'active' ? '' : filters.status}
            onChange={(e) => onFiltersChange({ status: e.target.value })}
          >
            <option value="">active (default)</option>
            <option value="all">all statuses</option>
            {(view.Statuses ?? []).map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </label>
        <label>
          Kind
          <select
            name="kind"
            value={filters.kind}
            onChange={(e) => onFiltersChange({ kind: e.target.value })}
          >
            <option value="">all kinds</option>
            {(view.Kinds ?? []).map((k) => (
              <option key={k} value={k}>
                {k}
              </option>
            ))}
          </select>
        </label>
        <label>
          Window
          <select
            name="window"
            value={filters.window || '24h'}
            onChange={(e) => onFiltersChange({ window: e.target.value })}
          >
            {BOARD_WINDOWS.map((w) => (
              <option key={w} value={w}>
                {w}
              </option>
            ))}
          </select>
        </label>
      </form>

      <Band title="Flow health">
        <table className="ds-health" style={{ tableLayout: 'fixed', width: '100%' }}>
          <caption>Flow health, window {flow.WindowLabel || 'no data'}</caption>
          <colgroup>
            <col style={{ width: 200 }} />
            <col style={{ width: 120 }} />
            <col style={{ width: 160 }} />
          </colgroup>
          <thead>
            <tr>
              <th scope="col">Measure</th>
              <th scope="col">Value</th>
              <th scope="col">Trend</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <th scope="row">Created in window</th>
              <td>
                <HonestValue value={flow.Unavailable ? null : flow.CreatedInWindow} />
              </td>
              <td>
                <Spark spark={flow.CreatedSparkline} label="created per bucket" />
              </td>
            </tr>
            <tr>
              <th scope="row">Cleared in window</th>
              <td>
                <HonestValue value={flow.Unavailable ? null : flow.ClearedInWindow} />
              </td>
              <td>
                <Spark spark={flow.ClearedSparkline} label="cleared per bucket" />
              </td>
            </tr>
          </tbody>
        </table>
      </Band>

      <Band title="Waiting on other lines">
        {waiting.length === 0 ? (
          <EmptyState title="Nothing waiting">
            No open outgoing tickets are waiting on other lines.
          </EmptyState>
        ) : (
          <ul className="ds-waiting">
            {waiting.map((w) => (
              <li key={w.Project}>
                {w.Project}: {w.OpenWaiting} open of {w.TotalFiled} filed
              </li>
            ))}
          </ul>
        )}
      </Band>

      <Band title="Dispatch">
        {chips.length > 0 && (
          <div className="ds-filter-chips" role="group" aria-label="Active filters">
            {chips.map((c) => (
              <button
                type="button"
                key={c.key}
                className="ds-chip"
                aria-label={`Remove ${c.label}`}
                title={c.label}
                onClick={() => onFiltersChange({ [c.key]: '' })}
              >
                <span className="ds-chip-label">{c.label}</span> <span aria-hidden="true">×</span>
              </button>
            ))}
            <Link to="/">Clear all</Link>
          </div>
        )}
        {rows.length === 0 ? (
          filtered ? (
            <EmptyState title="No tickets match">
              Clear the search or filters to see more.
            </EmptyState>
          ) : flow.TotalCount === 0 ? (
            <div className="ds-empty" role="status">
              <strong>No tickets yet</strong>
              <p>Register a project, then file the first ticket into it from the host:</p>
              <p>
                <CmdCopy command="flapboard adopt <slug>" />
              </p>
              <p>
                <CmdCopy command={'flapboard file --project <slug> --title "..."'} />
              </p>
            </div>
          ) : (
            <EmptyState title="No active tickets">
              Nothing is open, triaged, in progress, or waiting.
              {cleared.length > 0 && !view.RecentlyClearedUnavailable
                ? ' Cleared tickets are listed below.'
                : ' Set Status to all to see other tickets.'}
            </EmptyState>
          )
        ) : (
          <DenseTable
            columns={DISPATCH_COLUMNS}
            rows={rows}
            rowKey={(r) => r.Ticket.id}
            caption="Dispatch tickets"
          />
        )}
        {rows.length > 0 ? (
          <Disclosure summary="Add a project or file a ticket on the CLI">
            <p>
              <CmdCopy command="flapboard adopt <slug>" />
            </p>
            <p>
              <CmdCopy command={'flapboard file --project <slug> --title "..."'} />
            </p>
          </Disclosure>
        ) : null}
      </Band>

      <Band title="Recently cleared">
        {view.RecentlyClearedUnavailable ? (
          <EmptyState title="no data">Recently cleared tickets could not be loaded.</EmptyState>
        ) : cleared.length === 0 ? (
          <EmptyState title="Nothing cleared yet" />
        ) : (
          <DenseTable
            columns={CLEARED_COLUMNS}
            rows={cleared}
            rowKey={(r) => r.Ticket.id}
            caption="Recently cleared tickets"
          />
        )}
      </Band>
    </div>
  )
}

/** Route container for `/`: reads filters from the URL and keeps the board live over SSE. */
export default function BoardPage() {
  const [params, setParams] = useSearchParams()
  const filters: BoardFilters = {
    q: paramOr(params, 'q'),
    project: paramOr(params, 'project'),
    status: paramOr(params, 'status'),
    kind: paramOr(params, 'kind'),
    window: paramOr(params, 'window'),
  }
  const serverKey = `${filters.q}|${filters.project}|${filters.status}|${filters.kind}|${filters.window}`
  const live = useLiveView(
    (signal) =>
      fetchBoard(
        {
          q: filters.q,
          project: filters.project,
          status: filters.status,
          kind: filters.kind,
          window: filters.window,
        },
        signal,
      ),
    [serverKey],
  )

  function onFiltersChange(change: Partial<BoardFilters>) {
    setParams((cur) => nextParams(cur, change as FilterParams), { replace: true })
  }

  let body
  if (live.data) {
    body = (
      <>
        {live.error && <StaleBanner error={live.error} onRetry={live.reload} />}
        <BoardContent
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
        <EmptyState title="Board unavailable">{live.error}</EmptyState>
      </div>
    )
  } else {
    body = (
      <div className="ds-page" aria-busy="true">
        Loading board…
      </div>
    )
  }
  return <AppShell lines={NAV_LINES}>{body}</AppShell>
}
