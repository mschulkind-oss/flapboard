import { useSearchParams } from 'react-router-dom'
import { fetchSidings } from '../api/client'
import type { ProjectSummary, SidingsView } from '../api/types'
import type { LiveStatus } from '../api/sse'
import { useLiveView } from '../api/useLiveView'
import { DenseTable, type DenseColumn } from '../design-system/DenseTable'
import { DispatchTable } from '../design-system/DispatchTable'
import { Band } from '../design-system/Band'
import { CmdCopy, Disclosure, EmptyState, HonestValue, Notice } from '../design-system/Primitives'
import { nextParams, paramOr, StaleBanner, type FilterParams } from './viewUtil'
import { AppShell, type StationIndicators } from '../design-system/AppShell'
import { NAV_LINES } from './nav'
import type { SidebarData } from './uiTypes'
import type { GitHubStatus } from '../api/types'
import './SidingsPage.css'
import { safeExternalHref } from '../api/safeUrl'

export interface SidingsFilters {
  q: string
  source: string
  status: string
}

/**
 * Wire fields `GET /v1/ui/sidings` serializes beyond the typed SidingsView (internal/web/embed.go).
 * Narrowed locally so frontend/src/api/types.ts stays unmodified.
 */
export type SidingsWireView = SidingsView & {
  Sidebar?: SidebarData | null
  DevMode?: boolean
  CommentCountsUnavailable?: boolean
}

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

/** The wire GitHubStatus is the githubsync readiness object (api/types.ts GitHubStatus). */
function hostStatus(view: SidingsWireView): GitHubStatus | null {
  return view.GitHubStatus ?? null
}

const SUMMARY_COLUMNS: DenseColumn<{
  sources: number
  open: number
  total: number
  missing: number
}>[] = [
  {
    key: 'sources',
    header: 'SIDINGS',
    width: 160,
    render: (r) => <HonestValue value={r.sources} />,
  },
  { key: 'open', header: 'OPEN', width: 120, render: (r) => <HonestValue value={r.open} /> },
  { key: 'total', header: 'TOTAL', width: 120, render: (r) => <HonestValue value={r.total} /> },
  {
    key: 'missing',
    header: 'MISSING REPO',
    width: 160,
    render: (r) => <HonestValue value={r.missing} />,
  },
]

export interface SidingsContentProps {
  view: SidingsWireView
  /** Live status is shown by AppShell's station indicator; kept for the route's SSE contract. */
  live: LiveStatus
  filters: SidingsFilters
  onFiltersChange: (change: Partial<SidingsFilters>) => void
}

const CLEAR_FILTERS: SidingsFilters = { q: '', source: '', status: '' }

/** Presentational Sidings page: summary, upstream disclosure, controls, and the ticket queue. */
export function SidingsContent({ view, filters, onFiltersChange }: SidingsContentProps) {
  // The server already applied q (ID, title, body, comments); render its rows as-is.
  const rows = view.Tickets ?? []
  const sources = view.Sources ?? []
  const missing = view.MissingRepoSidings ?? []
  const gh = hostStatus(view)
  const statuses = (view.Statuses ?? []).filter((s) => s !== 'open')
  // The server echoes the status it applied; with none in the URL or view the default is 'open'.
  const effectiveStatus = filters.status || view.SelectedStatus || 'open'
  const filtered = Boolean(
    filters.q || filters.source || (filters.status && filters.status !== 'open'),
  )
  const headline = filters.source ? `${filters.source} — Siding` : 'Sidings — Unadopted & External'

  let upstreamSummary = 'GitHub upstream'
  if (gh && gh.ready === false) upstreamSummary = 'GitHub Upstream is off'
  else if (missing.length > 0) {
    upstreamSummary = `Target GitHub repo needed for ${missing.length} siding(s)`
  }

  return (
    <div className="ds-page" aria-label="Sidings">
      <header className="ds-page-head">
        <h1>Sidings</h1>
      </header>

      <div className="sidings-paired">
        <Band title="Summary">
          {view.SummaryUnavailable ? (
            <EmptyState title="no data">Siding summary could not be loaded.</EmptyState>
          ) : (
            <div className="ds-summary">
              <DenseTable
                columns={SUMMARY_COLUMNS}
                rows={[
                  {
                    sources: view.Summary.source_count,
                    open: view.Summary.open_count,
                    total: view.Summary.total_count,
                    missing: missing.length,
                  },
                ]}
                rowKey={() => 'summary'}
                caption="Siding summary"
              />
            </div>
          )}
        </Band>

        <Disclosure summary={upstreamSummary}>
          {gh && gh.ready === false && !gh.gh_installed && (
            <>
              <p>Install the GitHub CLI on this host:</p>
              <CmdCopy command={gh.install_hint || 'brew install gh'} />
            </>
          )}
          {gh && gh.ready === false && gh.gh_installed && !gh.gh_authenticated && (
            <>
              <p>Authenticate the GitHub CLI on this host:</p>
              <CmdCopy command={gh.auth_hint || 'gh auth login'} />
            </>
          )}
          {gh &&
            gh.ready === false &&
            gh.gh_installed &&
            gh.gh_authenticated &&
            !gh.upstream_enabled && (
              <>
                <p>Enable GitHub upstream filing on this host:</p>
                <CmdCopy command="flapboard github enable" />
              </>
            )}
          {missing.length > 0 && (
            <>
              <p>
                Missing a repo: {missing.map((m) => m.slug).join(', ')}. Replace OWNER/NAME with the
                GitHub repo, then run on this host:
              </p>
              {missing.map((m) => (
                <CmdCopy key={m.slug} command={repoCommand(m.slug)} />
              ))}
            </>
          )}
          {view.ReadOnly && (
            <p className="sidings-note">Read-only: upstream filing is host-only.</p>
          )}
          {view.FallbackIssueURL ? (
            <a
              href={safeExternalHref(view.FallbackIssueURL)}
              className="btn btn-muted"
              target="_blank"
              rel="noreferrer"
            >
              Open pre-filled issue in GitHub
            </a>
          ) : (
            <span className="ds-absent">no data</span>
          )}
        </Disclosure>
      </div>

      <form
        className="ds-filter-bar sidings-filters"
        role="search"
        aria-label="Sidings filters"
        onSubmit={(e) => e.preventDefault()}
      >
        <div className="seg-bar sidings-status-segments" role="group" aria-label="Status">
          <button
            type="button"
            className="seg-btn"
            aria-pressed={effectiveStatus === 'open'}
            onClick={() => onFiltersChange({ status: 'open' })}
          >
            Open <span className="tab-count ds-num">{view.Summary.open_count}</span>
          </button>
          <button
            type="button"
            className="seg-btn"
            aria-pressed={effectiveStatus === 'all'}
            onClick={() => onFiltersChange({ status: 'all' })}
          >
            All <span className="tab-count ds-num">{view.Summary.total_count}</span>
          </button>
          {statuses.map((s) => (
            <button
              key={s}
              type="button"
              className="seg-btn"
              aria-pressed={effectiveStatus === s}
              onClick={() => onFiltersChange({ status: s })}
            >
              {s}
            </button>
          ))}
        </div>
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
        {(filters.q || filters.source || (filters.status && filters.status !== 'open')) && (
          <button type="button" className="ds-btn" onClick={() => onFiltersChange(CLEAR_FILTERS)}>
            Clear
          </button>
        )}
      </form>

      <Band title="Sidings directory">
        {view.SourcesUnavailable ? (
          <EmptyState title="no data">The siding directory could not be loaded.</EmptyState>
        ) : sources.length === 0 ? (
          <EmptyState title="No sidings yet">
            Filing the first ticket for a siding creates it, and it then appears here. Replace
            SIDING with the siding&apos;s slug, then run: <CmdCopy command={EMPTY_STATE_COMMAND} />
          </EmptyState>
        ) : (
          <Disclosure summary={`Sidings directory (${sources.length})`}>
            <DenseTable
              columns={sourceColumns(onFiltersChange)}
              rows={sources}
              rowKey={(p) => p.slug}
              caption="Sidings"
            />
          </Disclosure>
        )}
      </Band>

      <Band title={headline}>
        {view.CommentCountsUnavailable && (
          <Notice tone="warn">Reply counts are unavailable; they are shown as no data.</Notice>
        )}
        <p className="sidings-count">{rows.length} matching</p>
        {rows.length === 0 ? (
          filtered ? (
            <EmptyState title="No siding tickets match">
              Clear the search or filters to see more.
            </EmptyState>
          ) : (
            <EmptyState title="No siding tickets yet">
              File the first one from the host with the starter command in the directory above.
            </EmptyState>
          )
        ) : (
          <>
            <DispatchTable
              caption="Siding tickets"
              rows={rows}
              showLine={!filters.source}
              lineHeader="SIDING"
              dispatchHeader="FRICTION & REPRO"
              activeFilters={{ project: filters.source }}
              onFilter={(f) => {
                if (f.key === 'project') {
                  onFiltersChange({ source: filters.source === f.value ? '' : f.value })
                }
              }}
            />
            <p className="sidings-legend">
              STATE = status + kind + non-normal priority · replies · no data = metric unavailable
              {filters.source ? ' · SIDING hidden when filtered to one siding' : ''}
            </p>
          </>
        )}
      </Band>
    </div>
  )
}

/** Directory rows: each siding name filters the queue to that siding (keeps other params). */
function sourceColumns(
  onFiltersChange: (change: Partial<SidingsFilters>) => void,
): DenseColumn<ProjectSummary>[] {
  return [
    {
      key: 'slug',
      header: 'Siding',
      width: 160,
      render: (p) => (
        <button
          type="button"
          className="sidings-source-link"
          onClick={() => onFiltersChange({ source: p.slug })}
        >
          {p.slug}
        </button>
      ),
    },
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
  const wire = live.data as SidingsWireView | null | undefined

  function onFiltersChange(change: Partial<SidingsFilters>) {
    setParams((cur) => nextParams(cur, change as FilterParams), { replace: true })
  }

  const station: StationIndicators = {
    dev: wire?.DevMode,
    readOnly: wire?.ReadOnly,
    live: live.live,
  }

  let body
  if (wire) {
    body = (
      <>
        {live.error && <StaleBanner error={live.error} onRetry={live.reload} />}
        <SidingsContent
          view={wire}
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
  return (
    <AppShell
      lines={NAV_LINES}
      sidebar={wire?.Sidebar}
      station={station}
      crumbs={[{ label: 'sidings' }]}
    >
      {body}
    </AppShell>
  )
}
