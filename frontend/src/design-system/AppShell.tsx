import { useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import type { LiveStatus } from '../api/sseProtocol'
import type { ProjectNavItem, SidebarData } from '../pages/uiTypes'
import { CmdCopy } from './Primitives'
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

const UI_COMMIT = typeof __FLAPBOARD_UI_COMMIT__ === 'string' ? __FLAPBOARD_UI_COMMIT__ : 'unknown'
const UI_BUILT_AT = typeof __FLAPBOARD_UI_BUILT_AT__ === 'string' ? __FLAPBOARD_UI_BUILT_AT__ : ''

/**
 * One fixed sidebar destination. `count`, when set, renders as a badge; `null` shows a dash
 * ("no data") and `undefined` shows no badge. Live counts fill the badge when `count` is unset.
 */
export interface NavLine {
  label: string
  href: string
  count?: number | null
}

/** Optional contextual breadcrumb segment for the station topbar. */
export interface BreadcrumbItem {
  label: string
  href?: string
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
  const want = target.searchParams.get('project')
  if (want !== null) return want === have
  return target.pathname !== '/' || have === null
}

/** Vector icon for each fixed sidebar destination (verbatim b5846ed^). */
function FixedNavIcon({ href }: { href: string }) {
  switch (href) {
    case '/':
      return (
        <svg
          className="nav-svg"
          viewBox="0 0 16 16"
          width="14"
          height="14"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          aria-hidden="true"
        >
          <rect x="1.5" y="2.5" width="13" height="11" rx="1.5" />
          <path d="M1.5 6h13M5.5 6v7.5" />
        </svg>
      )
    case '/surveys':
      return (
        <svg
          className="nav-svg"
          viewBox="0 0 16 16"
          width="14"
          height="14"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          aria-hidden="true"
        >
          <path d="M3 4h10M3 8h7M3 12h5" />
          <circle cx="12.5" cy="10.5" r="2" />
        </svg>
      )
    case '/roadmap':
      return (
        <svg
          className="nav-svg"
          viewBox="0 0 16 16"
          width="14"
          height="14"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          aria-hidden="true"
        >
          <path d="M3 2.5h7l3 3V13.5H3z" />
          <path d="M10 2.5v3h3M5.5 8h5M5.5 10.5h3.5" />
        </svg>
      )
    case '/outbox':
      return (
        <svg
          className="nav-svg"
          viewBox="0 0 16 16"
          width="14"
          height="14"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          aria-hidden="true"
        >
          <path d="M2 8.5l12-6-4.5 11.5-2.2-4.3L2 8.5z" />
        </svg>
      )
    case '/?project=inbox':
      return (
        <svg
          className="nav-svg"
          viewBox="0 0 16 16"
          width="14"
          height="14"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          aria-hidden="true"
        >
          <path d="M2 10h3.2l1.3 2h3l1.3-2H14M3 3h10l1 7v3.5H2V10l1-7z" />
        </svg>
      )
    case '/sidings':
      return (
        <svg
          className="nav-svg"
          viewBox="0 0 16 16"
          width="14"
          height="14"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          aria-hidden="true"
        >
          <path d="M6.5 3.5H3.5a1 1 0 0 0-1 1v8a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1v-3M9.5 2.5h4v4M7.5 8.5l6-6" />
        </svg>
      )
    default:
      return null
  }
}

interface FixedPill {
  text: string
  kind?: 'in' | 'survey' | 'roadmap' | 'outbox' | 'siding'
  active?: boolean
  title?: string
}

function fixedPill(
  href: string,
  explicitCount: number | null | undefined,
  sidebar: SidebarData | null,
): FixedPill | null {
  if (explicitCount !== undefined) {
    if (explicitCount === null) return { text: '—', title: 'no data' }
    return { text: String(explicitCount) }
  }
  if (!sidebar) return null
  switch (href) {
    case '/': {
      if (sidebar.OpenUnavailable) return { text: '—', title: 'no data' }
      const n = sidebar.AllOpenCount ?? 0
      return {
        text: `${n} open`,
        kind: 'in',
        active: n > 0,
        title: 'Active open tickets across all lines',
      }
    }
    case '/surveys': {
      if (sidebar.ActiveSurveyUnavailable) return { text: '—', title: 'no data' }
      const n = sidebar.ActiveSurveyCount ?? 0
      return {
        text: `${n} active`,
        kind: 'survey',
        active: n > 0,
        title: `${n} active fleet surveys`,
      }
    }
    case '/roadmap': {
      if (sidebar.RoadmapUnavailable) return { text: '—', title: 'no data' }
      const n = sidebar.RoadmapCount ?? 0
      return {
        text: `${n} entries`,
        kind: 'roadmap',
        active: n > 0,
        title: `${n} roadmap entries you can read`,
      }
    }
    case '/outbox': {
      if (sidebar.OutboxUnavailable) return { text: '—', title: 'no data' }
      const n = sidebar.OutboxCount ?? 0
      return {
        text: `${n} pending`,
        kind: 'outbox',
        active: n > 0,
        title: `${n} pending outbound items`,
      }
    }
    case '/sidings': {
      if (sidebar.ExternalUnavailable) return { text: '—', title: 'no data' }
      const ext = sidebar.ExternalSummary
      if (!ext) return null
      return {
        text: `${ext.open_count} · ${ext.source_count}`,
        kind: 'siding',
        active: ext.open_count > 0,
        title: `${ext.open_count} open across ${ext.source_count} sidings (${ext.total_count} total)`,
      }
    }
    default:
      return null
  }
}

interface LineNavItem {
  slug: string
  label: string
  href: string
  title: string
  incoming: number | null
  outgoing: number | null
  isInbox?: boolean
}

function projectItem(
  p: ProjectNavItem,
  unavailable?: boolean,
  outgoingUnavailable?: boolean,
): LineNavItem {
  const href = `/?project=${encodeURIComponent(p.Slug)}`
  if (unavailable) {
    return {
      slug: p.Slug,
      label: p.DisplayName || p.Slug,
      href,
      incoming: null,
      outgoing: null,
      title: `${p.Slug} — count unavailable`,
      isInbox: p.IsInbox || p.Slug === 'inbox',
    }
  }
  const outgoing = outgoingUnavailable ? null : (p.OutgoingOpenCount ?? 0)
  return {
    slug: p.Slug,
    label: p.DisplayName || p.Slug,
    href,
    incoming: p.OpenCount,
    outgoing,
    title: `${p.Slug}: ${p.OpenCount} open incoming of ${p.TotalCount} total; ${outgoing ?? 'no data'} open outgoing`,
    isInbox: p.IsInbox || p.Slug === 'inbox',
  }
}

/** A project line with no open incoming and no open outgoing work is "quiet" and folds away. */
function isQuiet(item: LineNavItem): boolean {
  return item.incoming === 0 && (item.outgoing ?? 0) === 0
}

/** HumanAuthControl: certified human pill or unlock disclosure in the unified topbar. */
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
      <summary
        className="human-auth-summary"
        title="Human approval locked — click for unlock command"
      >
        Allegedly a Bot (unverified)
      </summary>
      <div className="human-auth-hint">
        <p>Human approvals require a host-signed session cookie. Run on the host:</p>
        <CmdCopy command={command} />
      </div>
    </details>
  )
}

/** Sidebar footer build stamp with live stale-tab drift detection. */
function SidebarBuildFooter({ sidebar }: { sidebar: SidebarData | null }) {
  const initialBundle = useRef<string | null>(null)
  const [copied, setCopied] = useState(false)
  const build = sidebar?.Build ?? null

  useEffect(() => {
    if (build?.web_bundle && build.web_bundle !== 'none' && initialBundle.current === null) {
      initialBundle.current = build.web_bundle
    }
  }, [build?.web_bundle])

  const version = build?.version || 'dev'
  const commit = build?.commit && build.commit !== 'unknown' ? build.commit : UI_COMMIT
  const dirtyMark = build?.dirty ? '*' : ''
  const label = `HUB ${version} · ${commit}${dirtyMark}`
  const tooltip = [
    `Hub: ${version} (${commit}${dirtyMark})`,
    build?.build_time ? `Built: ${build.build_time}` : null,
    build?.web_bundle ? `Bundle: ${build.web_bundle}` : null,
    `Tab UI: ${UI_COMMIT}${UI_BUILT_AT ? ` (${UI_BUILT_AT})` : ''}`,
  ]
    .filter(Boolean)
    .join(' · ')

  const commitDrifted =
    Boolean(build?.commit) &&
    build!.commit !== 'unknown' &&
    UI_COMMIT !== 'unknown' &&
    build!.commit !== UI_COMMIT
  const bundleDrifted =
    Boolean(initialBundle.current) &&
    Boolean(build?.web_bundle) &&
    build!.web_bundle !== 'none' &&
    build!.web_bundle !== initialBundle.current
  const drifted = commitDrifted || bundleDrifted

  const copyStamp = () => {
    try {
      void navigator.clipboard?.writeText(tooltip)
    } catch {
      /* ignore clipboard refusal */
    }
    setCopied(true)
    window.setTimeout(() => setCopied(false), 1500)
  }

  return (
    <footer className="sidebar-build-footer" aria-label="Build information">
      <button
        type="button"
        className="build-stamp-btn"
        title={tooltip}
        data-testid="build-stamp"
        onClick={copyStamp}
      >
        <span>{copied ? 'Copied build info' : label}</span>
      </button>
      {drifted ? (
        <button
          type="button"
          className="build-drift-btn"
          data-testid="build-drift-reload"
          onClick={() => window.location.reload()}
        >
          Reload for {build?.commit || 'new build'}
        </button>
      ) : null}
    </footer>
  )
}

/**
 * AppShell: the unified station chrome of every route (verbatim b5846ed^ visual hierarchy).
 * Topbar carries brand flaps, contextual breadcrumbs (never redundant on `/`), DEV/READ-ONLY,
 * HumanAuthControl, Send Feedback, 3-state theme selector, Docs badge, and ● LIVE indicator.
 * Sidebar carries CONCOURSE (with icons, counts, and Inbox siding), LINES (with ↓in · ↑out legend
 * and clean flex pills), SIDINGS, and the bottom Build Stamp footer.
 */
export function AppShell({
  lines,
  sidebar: sidebarProp,
  station: stationProp,
  crumbs: crumbsProp,
  backLink,
  children,
  initialTheme,
}: {
  lines: NavLine[]
  sidebar?: SidebarData | null
  station?: StationIndicators
  crumbs?: BreadcrumbItem[]
  backLink?: { label: string; href: string }
  children: ReactNode
  initialTheme?: ThemePref
}) {
  const location = useLocation()
  const sharedCtx = useContext(SidebarContext)
  const sidebar = sidebarProp ?? sharedCtx?.sidebar ?? null
  const station: StationIndicators = {
    ...sharedCtx?.station,
    ...stationProp,
  }
  const [pref, setPref] = useState<ThemePref>(initialTheme ?? readStoredPref)
  const [systemLight, setSystemLight] = useState<boolean>(() => lightQuery()?.matches ?? false)
  const [query, setQuery] = useState('')
  const [navOpen, setNavOpen] = useState(false)

  useEffect(() => {
    if (initialTheme) setPref(initialTheme)
  }, [initialTheme])

  useEffect(() => {
    const mql = lightQuery()
    if (!mql) return
    setSystemLight(mql.matches)
    if (typeof mql.addEventListener !== 'function') return
    const onChange = (event: MediaQueryListEvent) => setSystemLight(event.matches)
    mql.addEventListener('change', onChange)
    return () => mql.removeEventListener('change', onChange)
  }, [])

  const choose = (next: ThemePref) => {
    setPref(next)
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, next)
    } catch {
      /* storage unavailable: the theme still applies for this session */
    }
  }

  const theme: ThemeName = pref === 'auto' ? (systemLight ? 'light' : 'dark') : pref

  const countsUnavailable = Boolean(sidebar?.OpenUnavailable)
  const outgoingUnavailable = Boolean(sidebar?.OutgoingUnavailable)

  const inboxItem = sidebar?.InboxItem
    ? projectItem(sidebar.InboxItem, countsUnavailable, outgoingUnavailable)
    : null
  const topProjects = (sidebar?.TopProjects ?? sidebar?.AdoptedProjects ?? []).map((p) =>
    projectItem(p, countsUnavailable, outgoingUnavailable),
  )
  const otherProjects = (sidebar?.OtherProjects ?? []).map((p) =>
    projectItem(p, countsUnavailable, outgoingUnavailable),
  )
  const allAdoptedCount =
    sidebar?.AdoptedProjects?.length ?? topProjects.length + otherProjects.length

  const visibleFixed = filterNavLines(lines, query)
  const concourseFixed = visibleFixed.filter((i) => !SIDING_HREFS.includes(i.href))
  const sidingFixed = visibleFixed.filter((i) => SIDING_HREFS.includes(i.href))
  const showInbox =
    inboxItem !== null &&
    (query.trim() === '' ||
      `inbox siding ${inboxItem.label}`.toLowerCase().includes(query.trim().toLowerCase()))

  const visibleLines = filterNavLines([...topProjects, ...otherProjects], query)
  const liveLines = visibleLines.filter((i) => !isQuiet(i))
  const quietLines = visibleLines.filter((i) => isQuiet(i))

  // Contextual breadcrumb: never redundant on `/`, shows active sub-route or project filter.
  const activeProject = new URLSearchParams(location.search).get('project')
  const currentFixed = lines.find((i) => i.href !== '/' && isCurrentDestination(i.href, location))
  const crumbs: BreadcrumbItem[] =
    crumbsProp ??
    (currentFixed
      ? [{ label: currentFixed.label }]
      : activeProject
        ? [{ label: activeProject }]
        : [])

  const renderFixedItem = (item: NavLine) => {
    const current = isCurrentDestination(item.href, location)
    const pill = fixedPill(item.href, item.count, sidebar)
    return (
      <li key={item.href + item.label}>
        <Link
          to={item.href}
          aria-label={item.label}
          aria-current={current ? 'page' : undefined}
          className={current ? 'ds-nav-current' : undefined}
          onClick={() => setNavOpen(false)}
        >
          <span className="nav-name-row">
            <FixedNavIcon href={item.href} />
            <span className="nav-name">{item.label}</span>
          </span>
          {pill ? (
            <span className="nav-io">
              <span
                className="io-pill"
                data-kind={pill.kind}
                data-active={pill.active ? 'true' : undefined}
                title={pill.title}
              >
                {pill.text}
              </span>
            </span>
          ) : null}
        </Link>
      </li>
    )
  }

  const renderLineItem = (item: LineNavItem) => {
    const current = isCurrentDestination(item.href, location)
    return (
      <li key={item.href}>
        <Link
          to={item.href}
          aria-label={item.label}
          aria-current={current ? 'page' : undefined}
          title={item.title}
          className={current ? 'ds-nav-current' : undefined}
          onClick={() => setNavOpen(false)}
        >
          <span className="nav-name">{item.label}</span>
          <span className="nav-io">
            <span
              className="io-pill"
              data-kind="in"
              data-active={(item.incoming ?? 0) > 0 ? 'true' : undefined}
              title={`${item.incoming ?? 'no data'} open incoming for ${item.slug}`}
            >
              ↓{item.incoming === null ? '—' : item.incoming}
            </span>
            <span
              className="io-pill"
              data-kind="out"
              data-active={(item.outgoing ?? 0) > 0 ? 'true' : undefined}
              title={`${item.outgoing ?? 'no data'} open outgoing filed by ${item.slug}`}
            >
              ↑{item.outgoing === null ? '—' : item.outgoing}
            </span>
          </span>
        </Link>
      </li>
    )
  }

  const hasExplicitLive = stationProp !== undefined && 'live' in stationProp
  const liveStatus: LiveStatus | undefined = hasExplicitLive
    ? stationProp.live
    : (sharedCtx?.station?.live ?? (sharedCtx ? 'LIVE' : undefined))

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
          {crumbs.length > 0 ? (
            <nav className="ds-crumbs" aria-label="Breadcrumb">
              <Link to="/">concourse</Link>
              {crumbs.map((c, idx) => (
                <span key={`${c.label}-${idx}`}>
                  {' / '}
                  {c.href ? <Link to={c.href}>{c.label}</Link> : <strong>{c.label}</strong>}
                </span>
              ))}
            </nav>
          ) : null}
          {station.dev ? <span className="ds-station-badge dev-badge">DEV</span> : null}
          {station.readOnly ? <span className="ds-station-badge ro-badge">READ-ONLY</span> : null}
        </div>
        <div className="ds-topbar-right">
          <HumanAuthControl sidebar={sidebar} />
          <Link to="/feedback" className="btn btn-muted">
            Send Feedback
          </Link>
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
          <span
            className="link-mode-badge"
            data-vantage={sidebar?.VantageActive ? 'true' : undefined}
            title={
              sidebar?.VantageActive
                ? 'Documentation links open in Vantage (local doc viewer)'
                : 'Documentation links open on GitHub'
            }
          >
            Docs: {sidebar?.VantageActive ? 'Vantage' : 'GitHub'}
          </span>
          {liveStatus ? (
            <span
              className="ds-live"
              data-live={liveStatus}
              role="status"
              aria-label="Live connection"
            >
              <span className="ds-live-dot" aria-hidden="true" />
              <span>{liveStatus}</span>
            </span>
          ) : null}
          {backLink ? (
            <Link to={backLink.href} className="ds-btn">
              ← {backLink.label}
            </Link>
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
          placeholder="Filter lines…"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        {concourseFixed.length > 0 || showInbox ? (
          <div className="sidebar-section">
            <p className="ds-nav-label">Concourse</p>
            <ul>
              {concourseFixed.map(renderFixedItem)}
              {showInbox && inboxItem ? (
                <li key={inboxItem.href}>
                  <Link
                    to={inboxItem.href}
                    aria-label={inboxItem.label}
                    aria-current={
                      isCurrentDestination(inboxItem.href, location) ? 'page' : undefined
                    }
                    title={inboxItem.title}
                    className={
                      isCurrentDestination(inboxItem.href, location) ? 'ds-nav-current' : undefined
                    }
                    onClick={() => setNavOpen(false)}
                  >
                    <span className="nav-name-row">
                      <FixedNavIcon href="/?project=inbox" />
                      <span className="nav-name">
                        Inbox <span className="nav-hint">siding</span>
                      </span>
                    </span>
                    <span className="nav-io">
                      <span
                        className="io-pill"
                        data-kind="inbox"
                        data-active={(inboxItem.incoming ?? 0) > 0 ? 'true' : undefined}
                        title="Untriaged tickets waiting in inbox"
                      >
                        {inboxItem.incoming === null ? '—' : inboxItem.incoming}
                      </span>
                    </span>
                  </Link>
                </li>
              ) : null}
            </ul>
          </div>
        ) : null}
        {liveLines.length > 0 || quietLines.length > 0 ? (
          <div className="sidebar-section">
            <div className="sidebar-label-row">
              <p className="ds-nav-label">Lines ({allAdoptedCount})</p>
              <span
                className="sidebar-legend"
                title="Incoming open for project / Outgoing open filed by project"
              >
                ↓in · ↑out
              </span>
            </div>
            <ul>{liveLines.map(renderLineItem)}</ul>
            {quietLines.length > 0 ? (
              <details className="ds-nav-quiet" open={query.trim() !== '' || undefined}>
                <summary>{quietLines.length} quiet lines</summary>
                <ul>{quietLines.map(renderLineItem)}</ul>
              </details>
            ) : null}
          </div>
        ) : null}
        {sidingFixed.length > 0 ? (
          <div className="sidebar-section">
            <p className="ds-nav-label">Sidings</p>
            <ul>{sidingFixed.map(renderFixedItem)}</ul>
          </div>
        ) : null}
        <SidebarBuildFooter sidebar={sidebar} />
      </nav>
      <main className="ds-main">{children}</main>
    </div>
  )
}
