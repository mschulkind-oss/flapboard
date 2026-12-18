import { useEffect, useState, type ReactNode } from 'react'

export const THEME_STORAGE_KEY = 'flapboard-theme'

/** Sidebar lines the operator can filter by typing. */
export interface NavLine {
  label: string
  href: string
}

/** Keep the lines whose label contains the query (case-insensitive). */
export function filterNavLines(lines: NavLine[], query: string): NavLine[] {
  const q = query.trim().toLowerCase()
  if (q === '') return lines
  return lines.filter((l) => l.label.toLowerCase().includes(q))
}

export type ThemeName = 'dark' | 'light'

function readStoredTheme(): ThemeName {
  try {
    return window.localStorage.getItem(THEME_STORAGE_KEY) === 'light' ? 'light' : 'dark'
  } catch {
    return 'dark'
  }
}

/**
 * AppShell: top bar with a Dark/Light toggle, and a sidebar whose line filter narrows the
 * navigation list. The theme is scoped to this shell's element (`.ds-shell[data-theme]`);
 * it never writes to the document root, so it cannot leak into other stories or pages.
 * An explicit `initialTheme` (e.g. from the Storybook toolbar) wins whenever it changes.
 */
export function AppShell({
  lines,
  children,
  initialTheme,
}: {
  lines: NavLine[]
  children: ReactNode
  initialTheme?: ThemeName
}) {
  const [theme, setTheme] = useState<ThemeName>(initialTheme ?? readStoredTheme)
  const [query, setQuery] = useState('')

  useEffect(() => {
    if (initialTheme) setTheme(initialTheme)
  }, [initialTheme])

  useEffect(() => {
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, theme)
    } catch {
      /* storage unavailable: theme still applies for this session */
    }
  }, [theme])

  const visible = filterNavLines(lines, query)
  return (
    <div className="ds-shell" data-theme={theme}>
      <header className="ds-topbar">
        <strong>Flapboard</strong>
        <button
          type="button"
          className="ds-btn"
          aria-pressed={theme === 'light'}
          onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
        >
          {theme === 'dark' ? 'Light' : 'Dark'} theme
        </button>
      </header>
      <nav className="ds-sidebar" aria-label="primary">
        <input
          type="search"
          aria-label="Filter lines"
          placeholder="Filter lines"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <ul>
          {visible.map((l) => (
            <li key={l.href}>
              <a href={l.href}>{l.label}</a>
            </li>
          ))}
        </ul>
      </nav>
      <main className="ds-main">{children}</main>
    </div>
  )
}
