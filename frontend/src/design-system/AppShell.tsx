import { useContext, useEffect, useState, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import type { LiveStatus } from '../api/sseProtocol'
import type { ProjectNavItem, SidebarData } from '../pages/uiTypes'
import { SidebarContext } from './SidebarContext'

export const THEME_STORAGE_KEY = 'flapboard-theme'
/** Legacy key read as a fallback when `flapboard-theme` is unset. */
const LEGACY_THEME_KEY = 'flapboard.theme'
const LIGHT_QUERY = '(prefers-color-scheme: light)'
/** Legacy or alias paths that name the same destination as a canonical one. */
const PATH_ALIAS: Record<string, string> = { '/external': '/sidings' }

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
  count?: number | null
  title?: string
  /** Project lines show "open/total"; the badge is the open count. */
  total?: number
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
      title: 'Count unavailable',
    }
  }
  return {
    label: p.DisplayName || p.Slug,
    href: filterHref(p.Slug),
    count: p.OpenCount,
    total: p.TotalCount,
    title: `${p.OpenCount} open of ${p.TotalCount} total`,
  }
}

/**
 * AppShell: the unified chrome of every route. A top bar with station indicators and the 3-state
 * theme selector (auto / light / dark), and a sidebar of React Router links. Each fixed destination
 * and project line carries `aria-current="page"` when it names the current view. Live project and
 * Outbox counts come from `sidebar`, or from the shell-wide counts that the route's view publishes.
 * Callers that pass only `lines` keep working unchanged.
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
    return (
      <li key={item.href + item.label}>
        <Link
          to={item.href}
          aria-current={current ? 'page' : undefined}
          title={item.title}
          className={current ? 'ds-nav-current' : undefined}
        >
          {item.label}
        </Link>
        {item.count !== undefined && (
          <span className="ds-nav-count">
            {item.count === null
              ? '—'
              : item.total !== undefined
                ? `${item.count}/${item.total}`
                : item.count}
          </span>
        )}
      </li>
    )
  }

  const fixedVisible = fixed.filter((i) => visibleKeys.has(i))
  const inboxVisible = inbox.filter((i) => visibleKeys.has(i))
  const activeVisible = active.filter((i) => visibleKeys.has(i))
  const otherVisible = other.filter((i) => visibleKeys.has(i))

  return (
    <div className="ds-shell" data-theme={theme}>
      <header className="ds-topbar">
        <div className="ds-topbar-brand">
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
          {station?.dev ? <span className="ds-station-badge dev-badge">DEV</span> : null}
          {station?.readOnly ? <span className="ds-station-badge ro-badge">READ-ONLY</span> : null}
          {station?.humanAuth ? (
            <span className="ds-station-badge">{station.humanAuth}</span>
          ) : null}
        </div>
        <div className="ds-topbar-right">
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
        </div>
      </header>
      <nav className="ds-sidebar" aria-label="primary">
        <input
          type="search"
          aria-label="Filter lines"
          placeholder="Filter lines"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <ul>{fixedVisible.map(renderItem)}</ul>
        {inboxVisible.length > 0 ? <ul>{inboxVisible.map(renderItem)}</ul> : null}
        {activeVisible.length > 0 ? (
          <>
            <div className="ds-nav-label">Lines</div>
            <ul>{activeVisible.map(renderItem)}</ul>
          </>
        ) : null}
        {otherVisible.length > 0 ? (
          <>
            <div className="ds-nav-label">More lines</div>
            <ul>{otherVisible.map(renderItem)}</ul>
          </>
        ) : null}
      </nav>
      <main className="ds-main">{children}</main>
    </div>
  )
}
