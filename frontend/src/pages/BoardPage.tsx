import { useContext } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { fetchBoard } from '../api/client'
import type { BoardView } from '../api/types'
import type { LiveStatus } from '../api/sse'
import { useLiveView } from '../api/useLiveView'
import { DepartureTicker } from '../design-system/DepartureTicker'
import { DispatchTable, type DispatchFilter } from '../design-system/DispatchTable'
import { Band } from '../design-system/Band'
import { CmdCopy, Disclosure, EmptyState, HonestValue } from '../design-system/Primitives'
import { SidebarContext } from '../design-system/SidebarContext'
import { nextParams, paramOr, Spark, StaleBanner, type FilterParams } from './viewUtil'
import { AppShell } from '../design-system/AppShell'
import { NAV_LINES } from './nav'
import './instruments.css'

export interface BoardFilters {
  q: string
  project: string
  status: string
  kind: string
  window: string
  priority: string
  severity: string
  topic: string
  label: string
}

/** Waiting-on-other-lines chips shown before the list collapses into a disclosure. */
export const WAITING_CHIP_LIMIT = 3

/** Activity windows the server accepts for /v1/ui/board; anything else falls back to 24h. */
export const BOARD_WINDOWS = ['6h', '24h', '7d'] as const

/** Labels for the filters that narrow the board, in chip order. */
const CHIP_LABELS: { key: keyof BoardFilters; label: string }[] = [
  { key: 'q', label: 'Search' },
  { key: 'project', label: 'Project' },
  { key: 'kind', label: 'Kind' },
  { key: 'priority', label: 'Priority' },
  { key: 'severity', label: 'Severity' },
  { key: 'topic', label: 'Topic' },
  { key: 'label', label: 'Label' },
]

/** Filters that narrow the board. The default Status (`active`) is the server's baseline, not a filter. */
function activeFilterChips(filters: BoardFilters): { key: keyof BoardFilters; label: string }[] {
  const chips: { key: keyof BoardFilters; label: string }[] = []
  for (const { key, label } of CHIP_LABELS) {
    const value = filters[key]
    if (value) chips.push({ key, label: `${label}: ${value}` })
  }
  if (filters.status && filters.status !== 'active')
    chips.push({ key: 'status', label: `Status: ${filters.status}` })
  return chips
}

/** The segmented status control: Active (the server default), each server status, then All. */
function statusSegments(statuses: string[] | null | undefined): { value: string; label: string }[] {
  return [
    { value: '', label: 'Active' },
    ...(statuses ?? []).map((s) => ({ value: s, label: s })),
    { value: 'all', label: 'All' },
  ]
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
  const departures = view.TickerTickets ?? []
  const chips = activeFilterChips(filters)
  const filtered = chips.length > 0
  const shared = useContext(SidebarContext)?.sidebar ?? null
  const windowKey = filters.window || '24h'
  const statusKey = filters.status || 'active'
  const clearedPct = flow.TotalCount > 0 ? Math.round((flow.DoneCount / flow.TotalCount) * 100) : 0
  const waitingShown = waiting.slice(0, WAITING_CHIP_LIMIT)
  const waitingRest = waiting.slice(WAITING_CHIP_LIMIT)
  const outgoing = view.FiledByTickets ?? []
  const outgoingShown = Boolean(filters.project) && filters.project !== 'inbox'

  /** A clicked row chip applies its filter, or clears it when that filter is already applied. */
  function toggleFilter(f: DispatchFilter) {
    const current = filters[f.key]
    onFiltersChange({ [f.key]: current === f.value ? '' : f.value })
  }
  const chipFilters = { onFilter: toggleFilter, activeFilters: filters }

  return (
    <div className="ds-page" aria-label="Concourse board">
      <header className="ds-page-head">
        <DepartureTicker items={departures} />
        <span className="ds-live" data-live={live} role="status">
          {live}
        </span>
      </header>

      <div className="ds-instruments">
        <Band title="Flow health">
          <div className="ds-seg" role="group" aria-label="Flow window">
            {BOARD_WINDOWS.map((w) => (
              <button
                type="button"
                key={w}
                className="ds-seg-btn"
                aria-pressed={windowKey === w}
                onClick={() => onFiltersChange({ window: w })}
              >
                {w}
              </button>
            ))}
          </div>
          <table className="ds-health" style={{ tableLayout: 'fixed', width: '100%' }}>
            <caption>Flow health, window {flow.WindowLabel || 'no data'}</caption>
            <colgroup>
              <col style={{ width: 160 }} />
              <col style={{ width: 110 }} />
              <col style={{ width: 180 }} />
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
                <th scope="row">Waiting</th>
                <td>
                  <HonestValue value={flow.Unavailable ? null : flow.WaitingCount} />
                </td>
                <td>
                  <Spark
                    spark={flow.CreatedSparkline}
                    label="created per bucket"
                    size={{ width: 160, height: 32 }}
                  />
                </td>
              </tr>
              <tr>
                <th scope="row">In Transit</th>
                <td>
                  <HonestValue value={flow.Unavailable ? null : flow.InTransitCount} />
                </td>
                <td>
                  <span className="ds-absent">
                    {flow.Unavailable ? 'no data' : `${flow.PctInTransit}%`}
                  </span>
                </td>
              </tr>
              <tr>
                <th scope="row">Friction</th>
                <td>
                  <HonestValue
                    value={flow.Unavailable ? null : flow.BlockedCount + flow.NeedsInfoCount}
                  />
                </td>
                <td>
                  <span className="ds-absent">
                    {flow.Unavailable ? 'no data' : `${flow.PctBlocked}%`}
                  </span>
                </td>
              </tr>
              <tr>
                <th scope="row">Cleared</th>
                <td>
                  <HonestValue value={flow.Unavailable ? null : flow.ClearedInWindow} />
                </td>
                <td>
                  <Spark
                    spark={flow.ClearedSparkline}
                    label="cleared per bucket"
                    size={{ width: 160, height: 32 }}
                  />
                </td>
              </tr>
            </tbody>
          </table>
          <div className="ds-mix-row">
            <div
              className="ds-mix"
              role="img"
              aria-label={`Cleared ${flow.DoneCount} of ${flow.TotalCount} tickets, all time`}
            >
              <span className="ds-mix-fill" style={{ width: `${clearedPct}%` }} />
            </div>
            <span className="ds-mix-text">
              {flow.DoneCount} of {flow.TotalCount} cleared, all time
            </span>
          </div>
        </Band>

        <Band title="Waiting on other lines">
          {waiting.length === 0 ? (
            <EmptyState title="Nothing waiting">
              No open outgoing tickets are waiting on other lines.
            </EmptyState>
          ) : (
            <ul className="ds-waiting">
              {waitingShown.map((w) => (
                <li key={w.Project}>
                  <Link to={`/?project=${encodeURIComponent(w.Project)}#outgoing`}>
                    {w.Project}: {w.OpenWaiting} open of {w.TotalFiled} filed
                  </Link>
                </li>
              ))}
              {waitingRest.length > 0 ? (
                <li>
                  <details>
                    <summary>+{waitingRest.length} more lines</summary>
                    <ul>
                      {waitingRest.map((w) => (
                        <li key={w.Project}>
                          <Link to={`/?project=${encodeURIComponent(w.Project)}#outgoing`}>
                            {w.Project}: {w.OpenWaiting} open of {w.TotalFiled} filed
                          </Link>
                        </li>
                      ))}
                    </ul>
                  </details>
                </li>
              ) : null}
            </ul>
          )}
          <div className="ds-surveys-strip">
            <span>Active surveys</span>
            {shared && !shared.ActiveSurveyUnavailable ? (
              <Link to="/surveys">{shared.ActiveSurveyCount ?? 0} active</Link>
            ) : (
              <span className="ds-absent">no data</span>
            )}
          </div>
        </Band>
      </div>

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
        {filters.q ? (
          <button type="button" className="ds-btn" onClick={() => onFiltersChange({ q: '' })}>
            Clear search
          </button>
        ) : null}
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
      </form>

      <Band title="Dispatch">
        <div className="ds-seg" role="group" aria-label="Status">
          {statusSegments(view.Statuses).map((s) => (
            <button
              type="button"
              key={s.label}
              className="ds-seg-btn"
              aria-pressed={statusKey === (s.value || 'active')}
              onClick={() => onFiltersChange({ status: s.value })}
            >
              {s.label}
            </button>
          ))}
        </div>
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
          <>
            <DispatchTable
              caption="Dispatch tickets"
              rows={rows}
              showLine={!filters.project}
              {...chipFilters}
            />
            <p className="table-legend">
              STATE shows status, kind and priority. Replies and flags sit inside DISPATCH.
            </p>
          </>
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

      {outgoingShown ? (
        <div id="outgoing">
          <Band title="Outgoing dispatches">
            {outgoing.length === 0 ? (
              <EmptyState title="No outgoing dispatches">
                {`${filters.project} has not filed any open tickets into other lines.`}
              </EmptyState>
            ) : (
              <DispatchTable
                caption="Outgoing dispatches"
                rows={outgoing}
                showLine
                lineHeader="TARGET LINE"
                {...chipFilters}
              />
            )}
          </Band>
        </div>
      ) : null}

      <Band title="Recently cleared">
        {view.RecentlyClearedUnavailable ? (
          <EmptyState title="no data">Recently cleared tickets could not be loaded.</EmptyState>
        ) : cleared.length === 0 ? (
          <EmptyState title="Nothing cleared yet" />
        ) : (
          <DispatchTable
            caption="Recently cleared tickets"
            rows={cleared}
            showLine={!filters.project}
            timeHeader="CLEARED"
            {...chipFilters}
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
    priority: paramOr(params, 'priority'),
    severity: paramOr(params, 'severity'),
    topic: paramOr(params, 'topic'),
    label: paramOr(params, 'label'),
  }
  const serverKey = [
    filters.q,
    filters.project,
    filters.status,
    filters.kind,
    filters.window,
    filters.priority,
    filters.severity,
    filters.topic,
    filters.label,
  ].join('|')
  const live = useLiveView(
    (signal) =>
      fetchBoard(
        {
          q: filters.q,
          project: filters.project,
          status: filters.status,
          kind: filters.kind,
          window: filters.window,
          priority: filters.priority,
          severity: filters.severity,
          topic: filters.topic,
          label: filters.label,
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
  return (
    <AppShell lines={NAV_LINES} sidebar={live.data?.Sidebar}>
      {body}
    </AppShell>
  )
}
