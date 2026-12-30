import { useEffect, useState, type FormEvent } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { fetchBoard } from '../api/client'
import type { BoardView, FlowOverview } from '../api/types'
import type { LiveStatus } from '../api/sse'
import { useLiveView } from '../api/useLiveView'
import { AppShell } from '../design-system/AppShell'
import { NeedsYouStrip } from '../components/NeedsYou'
import { DepartureTicker } from '../design-system/DepartureTicker'
import { DispatchTable, type DispatchFilter } from '../design-system/DispatchTable'
import { CmdCopy, Disclosure, EmptyState, HonestValue } from '../design-system/Primitives'
import { NAV_LINES } from './nav'
import { nextParams, paramOr, Spark, StaleBanner, type FilterParams } from './viewUtil'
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
export const WAITING_CHIP_LIMIT = 8

/** Activity windows the server accepts for /v1/ui/board; anything else falls back to 24h. */
export const BOARD_WINDOWS = ['6h', '24h', '7d'] as const

const CHIP_LABELS: { key: keyof BoardFilters; label: string }[] = [
  { key: 'q', label: 'Search' },
  { key: 'project', label: 'Project' },
  { key: 'kind', label: 'Kind' },
  { key: 'priority', label: 'Priority' },
  { key: 'severity', label: 'Severity' },
  { key: 'topic', label: 'Topic' },
  { key: 'label', label: 'Label' },
]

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

interface StatusTab {
  value: string
  label: string
  count: number | null
}

function buildStatusTabs(flow: FlowOverview, unavailable: boolean): StatusTab[] {
  return [
    { value: '', label: 'Active', count: unavailable ? null : flow.ActiveCount },
    { value: 'all', label: 'All', count: unavailable ? null : flow.TotalCount },
    { value: 'open', label: 'Open', count: unavailable ? null : flow.WaitingCount },
    { value: 'triaged', label: 'Triaged', count: unavailable ? null : flow.TriagedCount },
    {
      value: 'in_progress',
      label: 'In Progress',
      count: unavailable ? null : flow.InProgressCount,
    },
    { value: 'resolved', label: 'Resolved', count: unavailable ? null : flow.DoneCount },
  ]
}

export interface BoardContentProps {
  view: BoardView
  live: LiveStatus
  filters: BoardFilters
  onFiltersChange: (change: Partial<BoardFilters>) => void
  /** Refreshes the board after a Needs You write; the live view reloads the shared queue. */
  onChanged?: () => void
}

/** Presentational Concourse board: verbatim b5846ed^ hierarchy with live filters. */
export function BoardContent({ view, filters, onFiltersChange, onChanged }: BoardContentProps) {
  const [searchDraft, setSearchDraft] = useState(filters.q)
  // Keep the search box in step with the URL-owned filter (Clear, back/forward, chip removal).
  useEffect(() => {
    setSearchDraft(filters.q)
  }, [filters.q])
  const rows = view.Tickets ?? []
  const cleared = view.RecentlyCleared ?? []
  const flow = view.Flow
  const flowUnavailable = view.FlowUnavailable || flow.Unavailable
  const waiting = view.Flow.WaitingProjects ?? []
  const departures = view.TickerTickets ?? []
  const activeSurveys = view.ActiveSurveys ?? []
  const chips = activeFilterChips(filters)
  const filtered = chips.length > 0
  const windowKey = filters.window || view.SelectedWindow || '24h'
  const statusKey = filters.status || 'active'
  const waitingShown = waiting.slice(0, WAITING_CHIP_LIMIT)
  const waitingRest = waiting.slice(WAITING_CHIP_LIMIT)
  const outgoing = view.FiledByTickets ?? []
  const outgoingShown = Boolean(filters.project) && filters.project !== 'inbox'
  const statusTabs = buildStatusTabs(flow, flowUnavailable)

  function toggleFilter(f: DispatchFilter) {
    const current = filters[f.key]
    onFiltersChange({ [f.key]: current === f.value ? '' : f.value })
  }
  const chipFilters = { onFilter: toggleFilter, activeFilters: filters }

  const onSearchSubmit = (e: FormEvent) => {
    e.preventDefault()
    onFiltersChange({ q: searchDraft })
  }

  return (
    <div className="ds-page concourse-page" aria-label="Concourse board">
      <header className="ds-page-head">
        <DepartureTicker items={departures} />
      </header>

      <NeedsYouStrip
        rows={view.NeedsYou}
        unavailable={view.NeedsYouUnavailable}
        readOnly={view.ReadOnly || !view.Sidebar?.HumanAuthenticated}
        onChanged={onChanged}
      />

      <div className="ds-instruments" aria-label="Concourse health and context">
        {/* Flow Health 5-column instrument (verbatim b5846ed^) */}
        <section className="concourse-panel" aria-label="Flow health">
          <div className="concourse-panel-head">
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
            <div
              className="flow-bar-wrap"
              title={`All-time flow mix: ${flow.DoneCount} cleared, ${flow.InTransitCount} in transit, ${flow.WaitingCount} waiting`}
            >
              {flowUnavailable ? (
                <span className="flow-bar-label">no data</span>
              ) : (
                <>
                  <span className="flow-bar-label">
                    {flow.DoneCount}/{flow.TotalCount} cleared
                  </span>
                  <div
                    className="flow-bar"
                    role="img"
                    aria-label={`${flow.DoneCount} of ${flow.TotalCount} cleared`}
                  >
                    <span className="fb-done" style={{ width: `${flow.PctDone}%` }} />
                    <span className="fb-transit" style={{ width: `${flow.PctInTransit}%` }} />
                    <span className="fb-wait" style={{ width: `${flow.PctWaiting}%` }} />
                    <span className="fb-blocked" style={{ width: `${flow.PctBlocked}%` }} />
                  </div>
                </>
              )}
            </div>
          </div>

          <table className="ds-health" aria-label="Flow health">
            <thead>
              <tr>
                <th scope="col">STATE</th>
                <th scope="col" className="now-col">
                  NOW
                </th>
                <th scope="col">DETAIL</th>
                <th scope="col">WINDOW</th>
                <th scope="col" className="trend-col">
                  TREND
                </th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <th scope="row" className="state-cell">
                  <Link
                    className="state-link"
                    to={`/?${filters.project ? `project=${encodeURIComponent(filters.project)}&` : ''}status=open&window=${windowKey}`}
                  >
                    <span
                      className="signal-dot"
                      data-signal={flow.WaitingCount > 0 ? 'amber' : 'green'}
                      aria-hidden="true"
                    />
                    Waiting
                  </Link>
                </th>
                <td className="now-col">
                  <HonestValue value={flowUnavailable ? null : flow.WaitingCount} />
                </td>
                <td className="detail-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : flow.InboxOpen > 0 ? (
                    `${flow.InboxOpen} inbox`
                  ) : (
                    'untriaged'
                  )}
                </td>
                <td className="window-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    <>
                      <strong
                        className="period-val"
                        data-tone={flow.CreatedInWindow > 0 ? 'amber' : undefined}
                      >
                        {flow.CreatedInWindow > 0 ? `+${flow.CreatedInWindow}` : '0'} filed
                      </strong>{' '}
                      in last {flow.WindowLabel || windowKey}
                    </>
                  )}
                </td>
                <td className="trend-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    <Spark
                      spark={flow.CreatedSparkline}
                      label={`Tickets filed over last ${flow.WindowLabel || windowKey}`}
                      tone="amber"
                      noun="filed"
                      size={{ width: 92, height: 28 }}
                    />
                  )}
                </td>
              </tr>
              <tr>
                <th scope="row" className="state-cell">
                  <Link
                    className="state-link"
                    to={`/?${filters.project ? `project=${encodeURIComponent(filters.project)}&` : ''}status=in_progress&window=${windowKey}`}
                  >
                    <span
                      className="signal-dot"
                      data-signal={flow.InProgressCount > 0 ? 'blue' : undefined}
                      aria-hidden="true"
                    />
                    In Transit
                  </Link>
                </th>
                <td className="now-col">
                  <HonestValue value={flowUnavailable ? null : flow.InTransitCount} />
                </td>
                <td className="detail-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    `${flow.InProgressCount} moving, ${flow.TriagedCount} triaged`
                  )}
                </td>
                <td className="window-col">
                  {flowUnavailable ? <span className="ds-absent">no data</span> : 'active now'}
                </td>
                <td className="trend-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    <span
                      className="bar-inline"
                      role="img"
                      aria-label={`${flow.PctInTransit}% of all tickets in transit`}
                      title={`${flow.PctInTransit}% of all tickets in transit`}
                    >
                      <span
                        className="bar-inline-fill"
                        style={{ width: `${Math.min(100, Math.max(0, flow.PctInTransit))}%` }}
                      />
                    </span>
                  )}
                </td>
              </tr>
              <tr>
                <th scope="row" className="state-cell">
                  <Link
                    className="state-link"
                    to={`/?${filters.project ? `project=${encodeURIComponent(filters.project)}&` : ''}status=active&window=${windowKey}`}
                  >
                    <span
                      className="signal-dot"
                      data-signal={flow.BlockedCount > 0 ? 'red' : 'green'}
                      aria-hidden="true"
                    />
                    Friction
                  </Link>
                </th>
                <td className="now-col">
                  <HonestValue value={flowUnavailable ? null : flow.OpenBugsCount} />
                </td>
                <td className="detail-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    `open bugs, ${flow.HighUrgentCount} urgent, ${flow.NeedsInfoCount} stalled`
                  )}
                </td>
                <td className="window-col">
                  {flowUnavailable ? <span className="ds-absent">no data</span> : 'active now'}
                </td>
                <td className="trend-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    <span
                      className="bar-inline"
                      role="img"
                      aria-label={`${flow.PctBlocked}% of all tickets stalled`}
                      title={`${flow.PctBlocked}% of all tickets stalled`}
                    >
                      <span
                        className="bar-inline-fill bar-friction"
                        style={{ width: `${Math.min(100, Math.max(0, flow.PctBlocked))}%` }}
                      />
                    </span>
                  )}
                </td>
              </tr>
              <tr>
                <th scope="row" className="state-cell">
                  <Link
                    className="state-link"
                    to={`/?${filters.project ? `project=${encodeURIComponent(filters.project)}&` : ''}status=resolved&window=${windowKey}`}
                  >
                    <span className="signal-dot" data-signal="green" aria-hidden="true" />
                    Cleared
                  </Link>
                </th>
                <td className="now-col">
                  <HonestValue value={flowUnavailable ? null : flow.DoneCount} />
                </td>
                <td className="detail-col">
                  {flowUnavailable ? <span className="ds-absent">no data</span> : 'all time'}
                </td>
                <td className="window-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    <>
                      <strong
                        className="period-val"
                        data-tone={flow.ClearedInWindow > 0 ? 'green' : undefined}
                      >
                        {flow.ClearedInWindow > 0 ? `+${flow.ClearedInWindow}` : '0'} cleared
                      </strong>{' '}
                      in last {flow.WindowLabel || windowKey}
                    </>
                  )}
                </td>
                <td className="trend-col">
                  {flowUnavailable ? (
                    <span className="ds-absent">no data</span>
                  ) : (
                    <Spark
                      spark={flow.ClearedSparkline}
                      label={`Tickets cleared over last ${flow.WindowLabel || windowKey}`}
                      tone="green"
                      noun="cleared"
                      size={{ width: 92, height: 28 }}
                    />
                  )}
                </td>
              </tr>
            </tbody>
          </table>
        </section>

        {/* Waiting on Other Lines + Active Surveys context card (verbatim b5846ed^) */}
        <section className="concourse-panel" aria-label="Waiting on other lines">
          <div className="concourse-panel-head">
            <h2 className="concourse-panel-title">
              {view.SelectedDetail ? 'Line Context' : 'Waiting on Other Lines'}
            </h2>
          </div>
          <div className="concourse-context-body">
            {view.SelectedDetail ? (
              <table className="ds-health" aria-label="Line context">
                <tbody>
                  <tr>
                    <td>For {view.SelectedDetail.Slug}</td>
                    <td className="now-col">
                      {flowUnavailable ? (
                        <span className="ds-absent">no data</span>
                      ) : (
                        `${view.SelectedDetail.OpenCount} open · ${view.SelectedDetail.TotalCount} total`
                      )}
                    </td>
                  </tr>
                  {!view.SelectedDetail.IsInbox ? (
                    <tr>
                      <td>Filed by {view.SelectedDetail.Slug}</td>
                      <td className="now-col">
                        {`${view.SelectedDetail.OutgoingOpenCount ?? 0} open · ${view.SelectedDetail.OutgoingTotalCount ?? 0} total`}
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            ) : flowUnavailable ? (
              <p className="ds-absent">no data</p>
            ) : waiting.length === 0 ? (
              <p className="val-absent">No line is waiting on another line.</p>
            ) : (
              <>
                <ul className="ds-waiting">
                  {waitingShown.map((w) => (
                    <li key={w.Project}>
                      <Link
                        className="wait-chip"
                        to={`/?project=${encodeURIComponent(w.Project)}#outgoing`}
                        title={`${w.Project}: ${w.OpenWaiting} open waiting of ${w.TotalFiled} total filed`}
                      >
                        <span className="wait-proj">{w.Project}</span>
                        <span className="wait-num">{w.OpenWaiting}</span>
                      </Link>
                    </li>
                  ))}
                </ul>
                {waitingRest.length > 0 ? (
                  <details className="waiting-more">
                    <summary>+{waitingRest.length} more lines</summary>
                    <ul className="ds-waiting">
                      {waitingRest.map((w) => (
                        <li key={w.Project}>
                          <Link
                            className="wait-chip"
                            to={`/?project=${encodeURIComponent(w.Project)}#outgoing`}
                            title={`${w.Project}: ${w.OpenWaiting} open waiting of ${w.TotalFiled} total filed`}
                          >
                            <span className="wait-proj">{w.Project}</span>
                            <span className="wait-num">{w.OpenWaiting}</span>
                          </Link>
                        </li>
                      ))}
                    </ul>
                  </details>
                ) : null}
              </>
            )}

            {view.ActiveSurveysUnavailable ? (
              <p className="ds-absent">Active surveys: no data</p>
            ) : activeSurveys.length > 0 ? (
              <div className="active-surveys-strip" aria-label="Active surveys">
                <div className="active-surveys-head">
                  <span className="active-surveys-title">
                    <span className="ds-dp-survey">SURVEY</span>
                    <span>Active Surveys ({activeSurveys.length})</span>
                  </span>
                  <Link to="/surveys" className="section-link">
                    View all surveys →
                  </Link>
                </div>
                <div className="active-surveys-list">
                  {activeSurveys.map((s) => (
                    <Link
                      key={s.Ticket.id}
                      to={`/tickets/${s.DisplayID || s.Ticket.id}`}
                      className="active-survey-item"
                    >
                      <span className="active-survey-main">
                        <span className="ds-dp-canon">{s.Ticket.id}</span>
                        <span className="ds-dp-chip">{s.Ticket.project}</span>
                        <span className="active-survey-name">{s.Ticket.title}</span>
                      </span>
                      <span className="active-survey-meta">
                        <span
                          className="survey-progress-compact"
                          title={`${s.Progress.RespondedCount} responded · ${s.Progress.AckedCount} acked · ${s.Progress.PendingCount} pending`}
                        >
                          {s.Progress.RespondedPct > 0 ? (
                            <span
                              className="sp-responded"
                              style={{ width: `${s.Progress.RespondedPct}%` }}
                            />
                          ) : null}
                          {s.Progress.AckedPct > 0 ? (
                            <span
                              className="sp-acked"
                              style={{ width: `${s.Progress.AckedPct}%` }}
                            />
                          ) : null}
                          {s.Progress.PendingPct > 0 ? (
                            <span
                              className="sp-pending"
                              style={{ width: `${s.Progress.PendingPct}%` }}
                            />
                          ) : null}
                        </span>
                        <span>
                          {s.Progress.RespondedCount}/{s.Progress.TotalTargets}
                        </span>
                      </span>
                    </Link>
                  ))}
                </div>
              </div>
            ) : (
              <p className="val-absent">No active surveys.</p>
            )}
          </div>
        </section>
      </div>

      {/* Unified Dispatch Board: eyebrow + single inline toolbar + rich table card */}
      <section className="band-dispatch" aria-label="Dispatch board">
        <div className="band-head">
          <h2 className="band-title">{view.SelectedDetail ? 'Line Dispatch' : 'Dispatch Board'}</h2>
        </div>

        <div className="dispatch-toolbar">
          <div className="ds-seg" role="group" aria-label="Status">
            {statusTabs.map((s) => (
              <button
                type="button"
                key={s.label}
                className="ds-seg-btn"
                aria-pressed={statusKey === (s.value || 'active')}
                onClick={() => onFiltersChange({ status: s.value })}
              >
                <span>{s.label}</span>
                <span className="tab-count">{s.count === null ? '—' : s.count}</span>
              </button>
            ))}
          </div>

          <form
            className="dispatch-filters"
            role="search"
            aria-label="Board filters"
            onSubmit={onSearchSubmit}
          >
            <input
              type="search"
              name="q"
              className="dispatch-search-input"
              aria-label="Search tickets"
              value={searchDraft}
              placeholder="Search titles, bodies, comments (FTS5)..."
              onChange={(e) => {
                setSearchDraft(e.target.value)
                onFiltersChange({ q: e.target.value })
              }}
            />
            <select
              name="kind"
              className="dispatch-kind-select"
              aria-label="Kind"
              value={filters.kind}
              onChange={(e) => onFiltersChange({ kind: e.target.value })}
            >
              <option value="">All kinds</option>
              {(view.Kinds ?? []).map((k) => (
                <option key={k} value={k}>
                  {k}
                </option>
              ))}
            </select>
            <button type="submit" className="btn-search">
              Search
            </button>
            {filtered ? (
              <button
                type="button"
                className="btn btn-muted"
                onClick={() => {
                  setSearchDraft('')
                  onFiltersChange({
                    project: '',
                    q: '',
                    status: '',
                    kind: '',
                    priority: '',
                    severity: '',
                    topic: '',
                    label: '',
                  })
                }}
              >
                Clear
              </button>
            ) : null}
          </form>
        </div>

        {chips.length > 0 ? (
          <div className="ds-filter-chips" role="group" aria-label="Active filters">
            {chips.map((c) => (
              <button
                type="button"
                key={c.key}
                className="ds-chip"
                aria-label={`Remove ${c.label}`}
                title={c.label}
                onClick={() => {
                  if (c.key === 'q') setSearchDraft('')
                  onFiltersChange({ [c.key]: '' })
                }}
              >
                <span className="ds-chip-label">{c.label}</span> <span aria-hidden="true">×</span>
              </button>
            ))}
            <Link to="/" className="section-link" onClick={() => setSearchDraft('')}>
              Clear all
            </Link>
          </div>
        ) : null}

        <div className="board-card">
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
              <div className="table-legend">
                <span>STATE = status + kind + non-normal priority</span>
                <span>speech bubble = replies</span>
                <span>LINE hidden when filtered to one line</span>
              </div>
            </>
          )}
        </div>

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
      </section>

      {outgoingShown ? (
        <section id="outgoing" className="band-dispatch" aria-label="Outgoing dispatches">
          <div className="band-head">
            <h2 className="band-title">Outgoing Dispatches</h2>
          </div>
          <div className="board-card">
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
          </div>
        </section>
      ) : null}

      {statusKey === 'active' ? (
        <section className="band-dispatch" aria-label="Recently cleared">
          <div className="band-head">
            <h2 className="band-title">✓ Recently Cleared</h2>
            <Link
              to={`/?${filters.project ? `project=${encodeURIComponent(filters.project)}&` : ''}status=resolved${filters.kind ? `&kind=${encodeURIComponent(filters.kind)}` : ''}`}
              className="section-link"
            >
              View all →
            </Link>
          </div>
          <div className="board-card board-cleared">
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
                cleared
                {...chipFilters}
              />
            )}
          </div>
        </section>
      ) : null}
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
          onChanged={live.reload}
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
    <AppShell
      lines={NAV_LINES}
      sidebar={live.data?.Sidebar}
      station={{
        dev: live.data?.DevMode,
        readOnly: live.data?.ReadOnly,
        live: live.live,
      }}
    >
      {body}
    </AppShell>
  )
}
