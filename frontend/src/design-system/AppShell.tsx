import { useContext, useEffect, useState, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import type { LiveStatus } from '../api/sseProtocol'
import type { ProjectNavItem, SidebarData } from '../pages/uiTypes'
import { SidebarContext } from './SidebarContext'
import './shell.css'

export const THEME_STORAGE_KEY = 'flapboard-theme'
/** Legacy key read as a fallback when `flapboard-theme` is unset. */
const LEGACY_THEME_KEY = 'flapboard.theme'
const LIGHT_QUERY = '(prefers-color-scheme: light)'
/** Legacy or alias paths that name the same destination as a canonical one. */
const PATH_ALIAS: Record<string, string> = { '/external': '/sidings' }
/** Fixed destinations that the SIDINGS group carries instead of CONCOURSE. */
const SIDING_HREFS = ['/sidings']

/**
 * One fixed sidebar destination. `count`, when set, renders as a badge; `null` shows a dash
 * ("no data") and `undefined` shows no badge. Live counts fill the badge when `count` is unset.
 */
export interface NavLine {
  label: string
  href: string
  count?: number | null
}

/** The applied (resolved) theme that `.ds-shell[data-theme]` carries. */
export type ThemeName = 'dark' | 'light'
/** The 3-state operator preference; `auto` follows prefers-color-scheme. */
export type ThemePref = 'auto' | 'light' | 'dark'

const THEME_PREFS: ThemePref[] = ['auto', 'light', 'dark']
const THEME_LABEL: Record<ThemePref, string> = { auto: 'Auto', light: 'Light', dark: 'Dark' }
const BRAND_LETTERS = ['F', 'L', 'A', 'P', 'B', 'O', 'A', 'R', 'D'] as const

/** Station header indicators: DEV, READ-ONLY, human-auth status, and the live SSE state. */
export interface StationIndicators {
  dev?: boolean
  readOnly?: boolean
  humanAuth?: string
  live?: LiveStatus
}

/** Keep the items whose label contains the query (case-insensitive). */
export function filterNavLines<T extends { label: string }>(lines: T[], query: string): T[] {
  const q = query.trim().toLowerCase()
  if (q === '') return lines
  return lines.filter((l) => l.label.toLowerCase().includes(q))
}

function isThemePref(value: unknown): value is ThemePref {
  return value === 'auto' || value === 'light' || value === 'dark'
}

function readStoredPref(): ThemePref {
  try {
    const current = window.localStorage.getItem(THEME_STORAGE_KEY)
    if (isThemePref(current)) return current
    const legacy = window.localStorage.getItem(LEGACY_THEME_KEY)
    if (isThemePref(legacy)) return legacy
  } catch {
    /* storage unavailable: fall through to the default */
  }
  return 'auto'
}

function lightQuery(): MediaQueryList | null {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return null
  return window.matchMedia(LIGHT_QUERY)
}

/** True when a sidebar href names the current location (project filters and aliases included). */
export function isCurrentDestination(
  href: string,
  location: { pathname: string; search: string },
): boolean {
  const target = new URL(href, 'http://flapboard.local')
  const normalize = (p: string) => PATH_ALIAS[p] ?? p
  if (normalize(target.pathname) !== normalize(location.pathname)) return false
  const have = new URLSearchParams(location.search).get('project')
  // A project line names its filter: it is current only for that exact project.
  const want = target.searchParams.get('project')
  if (want !== null) return want === have
  // A fixed destination matches its path; the Concourse root yields to an active project filter.
  return target.pathname !== '/' || have === null
}

/** A badge value: a number, `null` for unavailable ("no data"), or `undefined` for no badge. */
function badge(
  unavailable: boolean | undefined,
  value: number | undefined,
): number | null | undefined {
  if (unavailable) return null
  return typeof value === 'number' ? value : undefined
}

/** Live badge for a fixed destination, read from the sidebar data. */
function liveCount(href: string, sidebar: SidebarData | null): number | null | undefined {
  if (!sidebar) return undefined
  switch (href) {
    case '/outbox':
      return badge(sidebar.OutboxUnavailable, sidebar.OutboxCount)
    case '/surveys':
      return badge(sidebar.ActiveSurveyUnavailable, sidebar.ActiveSurveyCount)
    case '/roadmap':
      return badge(sidebar.RoadmapUnavailable, sidebar.RoadmapCount)
    default:
      return undefined
  }
}

interface NavItem {
  label: string
  href: string
  count?: number | string | null
  title?: string
  /** Project lines: open tickets on the line (`↓`, green) and open tickets it filed elsewhere (`↑`, blue). */
  incoming?: number | null
  outgoing?: number | null
}

function projectItem(
  p: ProjectNavItem,
  filterHref: (slug: string) => string,
  unavailable?: boolean,
): NavItem {
  if (unavailable) {
    return {
      label: p.DisplayName || p.Slug,
      href: filterHref(p.Slug),
      count: null,
      incoming: null,
      outgoing: null,
      title: 'Count unavailable',
    }
  }
  const outgoing = p.OutgoingOpenCount ?? 0
  return {
    label: p.DisplayName || p.Slug,
    href: filterHref(p.Slug),
    count: `${p.OpenCount}/${p.TotalCount}`,
    incoming: p.OpenCount,
    outgoing,
    title: `${p.OpenCount} open incoming of ${p.TotalCount} total; ${outgoing} open outgoing`,
  }
}

/** A project line with no open incoming and no open outgoing work is "quiet" and folds away. */
function isQuiet(item: NavItem): boolean {
  return item.incoming === 0 && (item.outgoing ?? 0) === 0
}

/**
 * AppShell: the unified station chrome of every route. The topbar carries breadcrumbs, the station
 * mode and identity, the shared Feedback and Docs controls, the 3-state theme selector, and the
 * live indicator. The sidebar is grouped into CONCOURSE, LINES (green `↓` incoming and blue `↑`
 * outgoing counts, quiet lines folded away), and SIDINGS, and collapses into a drawer on narrow
 * screens. Each fixed destination and project line carries `aria-current="page"` when it names the
 * current view. Live project and Outbox counts come from `sidebar`, or from the shell-wide counts
 * that the route's view publishes. Callers that pass only `lines` keep working unchanged.
 *
 * The theme is scoped to this shell (`.ds-shell[data-theme]`) and never writes the document root.
 * An explicit `initialTheme` (e.g. from the Storybook toolbar) wins whenever it changes.
 */
export function AppShell({
  lines,
  sidebar: sidebarProp,
  station,
  children,
  initialTheme,
}: {
  lines: NavLine[]
  sidebar?: SidebarData | null
  station?: StationIndicators
  children: ReactNode
  initialTheme?: ThemePref
}) {
  const location = useLocation()
  const shared = useContext(SidebarContext)?.sidebar ?? null
  const sidebar = sidebarProp ?? shared
  const [pref, setPref] = useState<ThemePref>(initialTheme ?? readStoredPref)
  const [systemLight, setSystemLight] = useState<boolean>(() => lightQuery()?.matches ?? false)
  const [query, setQuery] = useState('')
  const [navOpen, setNavOpen] = useState(false)

  useEffect(() => {
    if (initialTheme) setPref(initialTheme)
  }, [initialTheme])

  // Follow live changes of the system scheme; only `auto` reads it.
  useEffect(() => {
    const mql = lightQuery()
    if (!mql) return
    setSystemLight(mql.matches)
    if (typeof mql.addEventListener !== 'function') return
    const onChange = (event: MediaQueryListEvent) => setSystemLight(event.matches)
    mql.addEventListener('change', onChange)
    return () => mql.removeEventListener('change', onChange)
  }, [])

  // Persist only operator choices, never the initialTheme override, so mounts leave storage alone.
  const choose = (next: ThemePref) => {
    setPref(next)
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, next)
    } catch {
      /* storage unavailable: the theme still applies for this session */
    }
  }

  const theme: ThemeName = pref === 'auto' ? (systemLight ? 'light' : 'dark') : pref

  const fixed: NavItem[] = lines.map((l) => ({
    label: l.label,
    href: l.href,
    count: l.count !== undefined ? l.count : liveCount(l.href, sidebar),
  }))
  const countsUnavailable = Boolean(sidebar?.OpenUnavailable)
  const inbox: NavItem[] = sidebar?.InboxItem
    ? [
        projectItem(
          sidebar.InboxItem,
          (slug) => `/?project=${encodeURIComponent(slug)}`,
          countsUnavailable,
        ),
      ]
    : []
  const projectFilter = (slug: string) => `/?project=${encodeURIComponent(slug)}`
  const active = (sidebar?.TopProjects ?? sidebar?.AdoptedProjects ?? []).map((p) =>
    projectItem(p, projectFilter, countsUnavailable),
  )
  const other = (sidebar?.OtherProjects ?? []).map((p) =>
    projectItem(p, projectFilter, countsUnavailable),
  )

  const visible = filterNavLines([...fixed, ...inbox, ...active, ...other], query)
  const visibleKeys = new Set(visible)

  const renderItem = (item: NavItem) => {
    const current = isCurrentDestination(item.href, location)
    const isLine = item.incoming !== undefined
    return (
      <li key={item.href + item.label}>
        <Link
          to={item.href}
          aria-current={current ? 'page' : undefined}
          title={item.title}
          className={current ? 'ds-nav-current' : undefined}
          onClick={() => setNavOpen(false)}
        >
          {item.label}
          {isLine ? <LineCounts item={item} /> : null}
        </Link>
        {item.count !== undefined && (
          <span className="ds-nav-count">{item.count === null ? '—' : item.count}</span>
        )}
      </li>
    )
  }

  const fixedVisible = fixed.filter((i) => visibleKeys.has(i))
  const concourseItems = fixedVisible.filter((i) => !SIDING_HREFS.includes(i.href))
  const sidingItems = fixedVisible.filter((i) => SIDING_HREFS.includes(i.href))
  const lineItems = [...inbox, ...active, ...other].filter((i) => visibleKeys.has(i))
  const liveLines = lineItems.filter((i) => !isQuiet(i))
  const quietLines = lineItems.filter((i) => isQuiet(i))

  const current = fixed.find((i) => i.href !== '/' && isCurrentDestination(i.href, location))

  return (
    <div className="ds-shell" data-theme={theme}>
      <header className="ds-topbar">
        <div className="ds-topbar-brand">
          <button
            type="button"
            className="ds-nav-toggle"
            aria-expanded={navOpen}
            aria-controls="ds-primary-nav"
            onClick={() => setNavOpen((open) => !open)}
          >
            Menu
          </button>
          <Link to="/" className="ds-logo" aria-label="Flapboard — Concourse">
            <svg
              className="ds-brand-icon"
              viewBox="0 0 24 24"
              width="20"
              height="20"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.8"
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-hidden="true"
            >
              <rect x="4" y="3" width="16" height="14" rx="3" />
              <path d="M4 11h16" />
              <path d="M12 3v8" />
              <circle cx="8.5" cy="14" r="1" fill="currentColor" />
              <circle cx="15.5" cy="14" r="1" fill="currentColor" />
              <path d="M8 17l-2.5 4M16 17l2.5 4M6.5 19.5h11" />
            </svg>
            {BRAND_LETTERS.map((ch, i) => (
              <span key={i} className="ds-flap" aria-hidden="true">
                {ch}
              </span>
            ))}
          </Link>
          <nav className="ds-crumbs" aria-label="Station">
            <Link to="/">Concourse</Link>
            {current ? (
              <>
                {' / '}
                <span>{current.label}</span>
              </>
            ) : null}
          </nav>
          {station?.dev ? <span className="ds-station-badge dev-badge">DEV</span> : null}
          {station?.readOnly ? <span className="ds-station-badge ro-badge">READ-ONLY</span> : null}
          {station?.humanAuth ? (
            <span className="ds-station-badge">{station.humanAuth}</span>
          ) : null}
        </div>
        <div className="ds-topbar-right">
          <Link to="/feedback" className="ds-btn">
            Feedback
          </Link>
          <span className="link-mode-badge" title="Document link target">
            Docs: {sidebar?.VantageActive ? 'Vantage' : 'GitHub'}
          </span>
          <div className="ds-theme" role="group" aria-label="Theme">
            {THEME_PREFS.map((p) => (
              <button
                key={p}
                type="button"
                className="ds-btn"
                aria-pressed={pref === p}
                onClick={() => choose(p)}
              >
                {THEME_LABEL[p]}
              </button>
            ))}
          </div>
          {station?.live ? (
            <span
              className="ds-live"
              data-live={station.live}
              role="status"
              aria-label="Live connection"
            >
              <span className="ds-live-dot" aria-hidden="true" />
              <span>{station.live}</span>
            </span>
          ) : null}
        </div>
      </header>
      <nav
        id="ds-primary-nav"
        className={navOpen ? 'ds-sidebar' : 'ds-sidebar ds-nav-closed'}
        aria-label="primary"
      >
        <input
          type="search"
          aria-label="Filter lines"
          placeholder="Filter lines"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        {concourseItems.length > 0 ? (
          <>
            <div className="ds-nav-label">Concourse</div>
            <ul>{concourseItems.map(renderItem)}</ul>
          </>
        ) : null}
        {liveLines.length > 0 || quietLines.length > 0 ? (
          <>
            <div className="ds-nav-label">Lines</div>
            <ul>{liveLines.map(renderItem)}</ul>
          </>
        ) : null}
        {quietLines.length > 0 ? (
          <details className="ds-nav-quiet" open={query.trim() !== ''}>
            <summary>{quietLines.length} quiet lines</summary>
            <ul>{quietLines.map(renderItem)}</ul>
          </details>
        ) : null}
        {sidingItems.length > 0 ? (
          <>
            <div className="ds-nav-label">Sidings</div>
            <ul>{sidingItems.map(renderItem)}</ul>
          </>
        ) : null}
      </nav>
      <main className="ds-main">{children}</main>
    </div>
  )
}

/**
 * The `↓` incoming (green) and `↑` outgoing (blue) open counts of a project line. The badges are
 * decorative: the link keeps its exact name, and the open/total count sits in the row beside it.
 */
function LineCounts({ item }: { item: NavItem }) {
  const incoming = item.incoming
  const outgoing = item.outgoing
  return (
    <span className="ds-line-counts" aria-hidden="true">
      <span className="ds-badge-in">
        ↓ {incoming === null || incoming === undefined ? '—' : incoming}
      </span>
      {typeof outgoing === 'number' && outgoing > 0 ? (
        <span className="ds-badge-out">↑ {outgoing}</span>
      ) : null}
    </span>
  )
}
