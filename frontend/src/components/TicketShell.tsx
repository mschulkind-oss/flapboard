import { useEffect, useState, type ReactNode } from 'react'
import type { LiveStatus } from '../api/sse'
import { HonestValue, THEME_STORAGE_KEY, type ThemeName } from '../design-system'
import { CmdCopy } from '../design-system/Primitives'
import { NAV_LINES } from '../pages/nav'
import './TicketShell.css'

/** ProjectNavItemData mirrors the web.ProjectNavItem fields the shell reads (Go names, no tags). */
export interface ProjectNavItemData {
  Slug: string
  DisplayName: string
  OpenCount: number
  OutgoingOpenCount: number
}

/**
 * SidebarData mirrors web.SidebarData. A missing (null/undefined) SidebarData behaves like the Go
 * zero value: every count is absent ("no data") and the operator is not human-verified.
 */
export interface SidebarData {
  InboxItem?: ProjectNavItemData | null
  AdoptedProjects?: ProjectNavItemData[] | null
  TopProjects?: ProjectNavItemData[] | null
  OtherProjects?: ProjectNavItemData[] | null
  AllOpenCount?: number
  AllTotalCount?: number
  ActiveSurveyCount?: number
  OutboxCount?: number
  SurveysActive?: boolean
  OutboxActive?: boolean
  RoadmapActive?: boolean
  VantageActive?: boolean
  HumanAuthenticated?: boolean
  HumanAuthOrigin?: string
  /** Inverse availability flags: a set flag means the backing read failed, so "no data" is shown. */
  OpenUnavailable?: boolean
  ActiveSurveyUnavailable?: boolean
  OutboxUnavailable?: boolean
  RoadmapUnavailable?: boolean
  OutgoingUnavailable?: boolean
}

/** TicketShellTicket is the ticket identity the topbar breadcrumb and back link need. */
export interface TicketShellTicket {
  id: string
  project: string
}

export interface TicketShellProps {
  /** Present only when the ticket loaded; drives the breadcrumb and the back link. */
  ticket?: TicketShellTicket | null
  devMode?: boolean
  readOnly?: boolean
  sidebar?: SidebarData | null
  /** Live /v1/events status; the indicator renders once, here, when provided. */
  live?: LiveStatus
  /** Storybook / fixture override of the stored theme. */
  initialTheme?: ThemeName
  children: ReactNode
}

function readStoredTheme(): ThemeName {
  try {
    return window.localStorage.getItem(THEME_STORAGE_KEY) === 'light' ? 'light' : 'dark'
  } catch {
    return 'dark'
  }
}

/** Keep a line when the query is empty or matches its display name or slug (case-insensitive). */
function lineMatches(p: ProjectNavItemData, q: string): boolean {
  return q === '' || p.DisplayName.toLowerCase().includes(q) || p.Slug.toLowerCase().includes(q)
}

/** Count renders a number, or the honest "no data" when the backing read is unavailable. */
function Count({ value, suffix = '' }: { value: number | null; suffix?: string }) {
  if (value === null) return <HonestValue value={null} />
  return (
    <span className="ds-num">
      {value}
      {suffix ? ` ${suffix}` : ''}
    </span>
  )
}

/** HumanAuthControl: a certified human badge, or the calm unlock disclosure for unverified sessions. */
function HumanAuthControl({ sidebar }: { sidebar?: SidebarData | null }) {
  if (sidebar?.HumanAuthenticated) {
    return (
      <span
        className="human-auth-badge human-verified"
        title="Valid host-signed human browser session"
      >
        Certified Human
      </span>
    )
  }
  const origin = sidebar?.HumanAuthOrigin?.trim() ?? ''
  const command = origin ? `flapboard auth browser --url ${origin}` : 'flapboard auth browser'
  return (
    <details className="human-auth-badge human-unverified">
      <summary title="Human approval locked — click for unlock command">
        Allegedly a Bot (unverified)
      </summary>
      <div className="human-auth-hint">
        <p>Human approvals require a host-signed session cookie. Run on the host:</p>
        <CmdCopy command={command} />
      </div>
    </details>
  )
}

/** FlowCounts shows a line's incoming (↓) and outgoing (↑) open counts, or honest "no data". */
function FlowCounts({ p, sidebar }: { p: ProjectNavItemData; sidebar?: SidebarData | null }) {
  const inValue = sidebar?.OpenUnavailable || !sidebar ? null : p.OpenCount
  const outValue = sidebar?.OutgoingUnavailable || !sidebar ? null : p.OutgoingOpenCount
  return (
    <span className="nav-io">
      <span
        className={`io-pill io-in${inValue ? ' active' : ''}`}
        title={`${p.OpenCount} open incoming for ${p.Slug}`}
      >
        {inValue === null ? (
          <>
            ↓<HonestValue value={null} />
          </>
        ) : (
          `↓${inValue}`
        )}
      </span>
      <span
        className={`io-pill io-out${outValue ? ' active' : ''}`}
        title={`${p.OutgoingOpenCount} open outgoing filed by ${p.Slug}`}
      >
        {outValue === null ? (
          <>
            ↑<HonestValue value={null} />
          </>
        ) : (
          `↑${outValue}`
        )}
      </span>
    </span>
  )
}

/** StationLines is the left navigation rail: Concourse links, Adopted Lines, and the line filter. */
function StationLines({
  ticketProject,
  sidebar,
}: {
  ticketProject?: string
  sidebar?: SidebarData | null
}) {
  const [query, setQuery] = useState('')
  const [expanded, setExpanded] = useState(false)
  const q = query.trim().toLowerCase()
  const filtering = q !== ''

  const adopted = sidebar?.AdoptedProjects ?? []
  const other = sidebar?.OtherProjects ?? []
  const top = other.length > 0 ? (sidebar?.TopProjects ?? []) : adopted
  const visibleTop = top.filter((p) => lineMatches(p, q))
  const visibleOther = other.filter((p) => lineMatches(p, q))
  const visibleFallback = NAV_LINES.filter((l) => q === '' || l.label.toLowerCase().includes(q))

  const allOpen = sidebar && !sidebar.OpenUnavailable ? (sidebar.AllOpenCount ?? 0) : null
  const surveys =
    sidebar && !sidebar.ActiveSurveyUnavailable ? (sidebar.ActiveSurveyCount ?? 0) : null
  const outbox = sidebar && !sidebar.OutboxUnavailable ? (sidebar.OutboxCount ?? 0) : null

  return (
    <nav className="ds-sidebar ticket-sidebar" aria-label="Station Lines">
      <input
        type="search"
        aria-label="Filter lines"
        placeholder="Filter lines…"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
      />
      {sidebar ? (
        <>
          <div className="sidebar-section">
            <div className="sidebar-label">Concourse</div>
            <ul>
              <li>
                <a href="/" className="nav-item">
                  <span className="nav-name">All Lines</span>
                  <span className="nav-io">
                    <Count value={allOpen} suffix="open" />
                  </span>
                </a>
              </li>
              <li>
                <a
                  href="/surveys"
                  className={`nav-item${sidebar.SurveysActive ? ' active' : ''}`}
                  aria-current={sidebar.SurveysActive ? 'page' : undefined}
                >
                  <span className="nav-name">Surveys</span>
                  <span className="nav-io">
                    <Count value={surveys} suffix="active" />
                  </span>
                </a>
              </li>
              <li>
                <a
                  href="/roadmap"
                  className={`nav-item${sidebar.RoadmapActive ? ' active' : ''}`}
                  aria-current={sidebar.RoadmapActive ? 'page' : undefined}
                >
                  <span className="nav-name">Roadmap &amp; Docs</span>
                </a>
              </li>
              <li>
                <a
                  href="/outbox"
                  className={`nav-item${sidebar.OutboxActive ? ' active' : ''}`}
                  aria-current={sidebar.OutboxActive ? 'page' : undefined}
                >
                  <span className="nav-name">Outbox</span>
                  <span className="nav-io">
                    <Count value={outbox} suffix="pending" />
                  </span>
                </a>
              </li>
              <li>
                <a href="/sidings" className="nav-item">
                  <span className="nav-name">Sidings</span>
                </a>
              </li>
              {sidebar.InboxItem ? (
                <li>
                  <a href="/?project=inbox" className="nav-item nav-inbox">
                    <span className="nav-name">Inbox</span>
                    <span className="nav-io">
                      <Count value={sidebar.InboxItem.OpenCount} />
                    </span>
                  </a>
                </li>
              ) : null}
            </ul>
          </div>

          <div className="sidebar-section">
            <div className="sidebar-label-row">
              <span className="sidebar-label">Lines ({adopted.length})</span>
              <span className="sidebar-legend" title="Incoming open / Outgoing open">
                ↓in · ↑out
              </span>
            </div>
            <ul>
              {visibleTop.map((p) => {
                const active = p.Slug === ticketProject
                return (
                  <li key={p.Slug}>
                    <a
                      href={`/?project=${encodeURIComponent(p.Slug)}`}
                      className={`nav-item sidebar-project${active ? ' active' : ''}`}
                      aria-current={active ? 'page' : undefined}
                      title={p.Slug}
                    >
                      <span className="nav-name">{p.DisplayName || p.Slug}</span>
                      <FlowCounts p={p} sidebar={sidebar} />
                    </a>
                  </li>
                )
              })}
            </ul>
            {other.length > 0 ? (
              <details
                className="sidebar-all-lines"
                open={filtering || expanded}
                onToggle={(e) => setExpanded(e.currentTarget.open)}
              >
                <summary>All lines (+{other.length} more)</summary>
                <ul>
                  {visibleOther.map((p) => {
                    const active = p.Slug === ticketProject
                    return (
                      <li key={p.Slug}>
                        <a
                          href={`/?project=${encodeURIComponent(p.Slug)}`}
                          className={`nav-item sidebar-project${active ? ' active' : ''}`}
                          aria-current={active ? 'page' : undefined}
                          title={p.Slug}
                        >
                          <span className="nav-name">{p.DisplayName || p.Slug}</span>
                          <FlowCounts p={p} sidebar={sidebar} />
                        </a>
                      </li>
                    )
                  })}
                </ul>
              </details>
            ) : null}
            {filtering && visibleTop.length === 0 && visibleOther.length === 0 ? (
              <p className="muted sidebar-empty">No lines match.</p>
            ) : null}
          </div>
        </>
      ) : (
        <div className="sidebar-section">
          <div className="sidebar-label">Lines</div>
          <ul>
            {visibleFallback.map((l) => (
              <li key={l.href}>
                <a href={l.href} className="nav-item">
                  <span className="nav-name">{l.label}</span>
                </a>
              </li>
            ))}
          </ul>
          {filtering && visibleFallback.length === 0 ? (
            <p className="muted sidebar-empty">No lines match.</p>
          ) : null}
        </div>
      )}
    </nav>
  )
}

/**
 * TicketShell owns the single `<main>` landmark for the ticket route and wraps it in the Go-parity
 * topbar and Station Lines rail. It holds only the theme state (scoped to `.ds-shell[data-theme]`,
 * never the document root) and the line filter; everything else is passed in.
 */
export function TicketShell({
  ticket,
  devMode = false,
  readOnly = false,
  sidebar,
  live,
  initialTheme,
  children,
}: TicketShellProps) {
  const [theme, setTheme] = useState<ThemeName>(initialTheme ?? readStoredTheme)

  useEffect(() => {
    if (initialTheme) setTheme(initialTheme)
  }, [initialTheme])

  useEffect(() => {
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, theme)
    } catch {
      /* storage unavailable: the theme still applies for this session */
    }
  }, [theme])

  const project = ticket?.project

  return (
    <div className="ds-shell ticket-shell" data-theme={theme}>
      <header className="ds-topbar ticket-topbar">
        <div className="ticket-topbar-group">
          <a href="/" className="ticket-brand">
            Flapboard
          </a>
          {ticket ? (
            <span className="ticket-crumbs">
              <a href="/">concourse</a> /{' '}
              <a href={`/?project=${encodeURIComponent(ticket.project)}`}>{ticket.project}</a> /{' '}
              <strong>{ticket.id}</strong>
            </span>
          ) : null}
          {devMode ? <span className="ticket-mode-badge dev-badge">DEV</span> : null}
          {readOnly ? <span className="ticket-mode-badge ro-badge">READ-ONLY</span> : null}
        </div>
        <div className="ticket-topbar-group">
          <HumanAuthControl sidebar={sidebar} />
          <a href="/feedback" className="ds-btn">
            Send Feedback
          </a>
          <button
            type="button"
            className="ds-btn"
            aria-pressed={theme === 'light'}
            onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
          >
            {theme === 'dark' ? 'Light' : 'Dark'} theme
          </button>
          <span className="link-mode-badge" title="Document link target">
            {sidebar?.VantageActive ? 'Docs: Vantage' : 'Docs: GitHub'}
          </span>
          {live ? (
            <span className="ds-live" data-live={live} role="status" aria-label="Live connection">
              {live}
            </span>
          ) : null}
          {project ? (
            <a href={`/?project=${encodeURIComponent(project)}`} className="ds-btn">
              ← {project}
            </a>
          ) : null}
        </div>
      </header>
      <StationLines ticketProject={project} sidebar={sidebar} />
      <main className="ds-main ticket-page">{children}</main>
    </div>
  )
}
