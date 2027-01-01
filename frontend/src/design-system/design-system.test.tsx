import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { MemoryRouter } from 'react-router-dom'
import { AppShell, THEME_STORAGE_KEY, filterNavLines, isCurrentDestination } from './AppShell'
import type { SidebarData } from '../pages/uiTypes'
import { CmdCopy, HonestValue, BarInline, ReplyPill } from './Primitives'
import { DenseTable, type DenseColumn } from './DenseTable'
import { DispatchTable } from './DispatchTable'
import { StateCluster } from './StateCluster'

describe('HonestValue', () => {
  it('renders "no data" for unknown values, never 0 or a dash', () => {
    render(<HonestValue value={null} />)
    const el = screen.getByText('no data')
    expect(el).toHaveAttribute('data-honest', 'no-data')
    expect(screen.queryByText('0')).toBeNull()
  })

  it('renders "—" for inapplicable fields even when a value is absent', () => {
    render(<HonestValue value={undefined} inapplicable />)
    expect(screen.getByText('—')).toHaveAttribute('data-honest', 'inapplicable')
    expect(screen.queryByText('no data')).toBeNull()
  })

  it('renders a real zero as "0"', () => {
    render(<HonestValue value={0} />)
    expect(screen.getByText('0')).toHaveAttribute('data-honest', 'value')
    expect(screen.queryByText('no data')).toBeNull()
  })

  it('treats an empty string as unknown, not as a value', () => {
    render(<HonestValue value="" />)
    expect(screen.getByText('no data')).toBeInTheDocument()
  })
})

describe('ReplyPill and BarInline honest absence', () => {
  it('ReplyPill shows "no data" for unknown counts and "0 replies" for zero', () => {
    const { rerender } = render(<ReplyPill count={null} />)
    expect(screen.getByText('no data')).toBeInTheDocument()
    rerender(<ReplyPill count={0} />)
    expect(screen.getByText('0 replies')).toBeInTheDocument()
  })

  it('BarInline renders no meter when the value is unknown', () => {
    render(<BarInline value={null} max={10} label="x" />)
    expect(screen.queryByRole('meter')).toBeNull()
    expect(screen.getByText('no data')).toBeInTheDocument()
  })

  it('BarInline zero renders an empty meter labelled 0', () => {
    render(<BarInline value={0} max={10} label="z" />)
    const meter = screen.getByRole('meter', { name: 'z' })
    expect(meter).toHaveAttribute('aria-valuenow', '0')
    expect(meter.querySelector('.ds-bar-fill')).toHaveStyle({ width: '0%' })
  })
})

describe('StateCluster', () => {
  it('shows counts honestly: unknown → "no data", zero → "0"', () => {
    render(
      <StateCluster
        states={[
          { state: 'open', count: 4 },
          { state: 'blocked', count: 0 },
          { state: 'queued', count: null },
        ]}
      />,
    )
    const open = screen.getByText('open').closest('[role=listitem]') as HTMLElement
    expect(within(open).getByText('4')).toBeInTheDocument()
    const blocked = screen.getByText('blocked').closest('[role=listitem]') as HTMLElement
    expect(within(blocked).getByText('0')).toBeInTheDocument()
    const queued = screen.getByText('queued').closest('[role=listitem]') as HTMLElement
    expect(within(queued).getByText('no data')).toBeInTheDocument()
  })
})

describe('DenseTable (rectangular fixed-width family)', () => {
  interface Row {
    id: string
    note: string | null
  }
  const columns: DenseColumn<Row>[] = [
    { key: 'id', header: 'ID', width: 120, render: (r) => r.id },
    { key: 'note', header: 'Note', width: 240, render: (r) => <HonestValue value={r.note} /> },
  ]
  const rows: Row[] = [
    { id: 'FB-1', note: 'hello' },
    { id: 'FB-2', note: null },
  ]

  it('scopes fixed-width colgroup to the rectangular DenseTable family: explicit px width per column under fixed layout', () => {
    const { container } = render(
      <DenseTable columns={columns} rows={rows} rowKey={(r) => r.id} caption="Rows" />,
    )
    const table = container.querySelector('table') as HTMLTableElement
    expect(table.style.tableLayout).toBe('fixed')
    const cols = Array.from(container.querySelectorAll('colgroup col')) as HTMLTableColElement[]
    expect(cols.map((c) => c.style.width)).toEqual(['120px', '240px'])
    expect(table.style.width).toBe('100%')
    expect(table.style.minWidth).toBe('360px')
  })

  it('renders honest absence inside cells', () => {
    render(<DenseTable columns={columns} rows={rows} rowKey={(r) => r.id} caption="Rows" />)
    expect(screen.getByText('hello')).toBeInTheDocument()
    expect(screen.getByText('no data')).toBeInTheDocument()
  })

  it('exposes a header per column and a row per record', () => {
    render(<DenseTable columns={columns} rows={rows} rowKey={(r) => r.id} caption="Rows" />)
    expect(screen.getAllByRole('columnheader')).toHaveLength(2)
    expect(screen.getAllByRole('row')).toHaveLength(3)
  })
})

describe('CmdCopy clipboard behaviour', () => {
  let writeText: ReturnType<typeof vi.fn>

  beforeEach(() => {
    writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('copies the exact command text and reports Copied', async () => {
    render(<CmdCopy command="flapboard auth browser" />)
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
    })
    expect(writeText).toHaveBeenCalledWith('flapboard auth browser')
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
  })

  it('reports Copy failed when the clipboard rejects', async () => {
    writeText.mockRejectedValueOnce(new Error('denied'))
    render(<CmdCopy command="flapboard doctor" />)
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
    })
    expect(screen.getByRole('button', { name: 'Copy failed' })).toBeInTheDocument()
  })
})

describe('AppShell', () => {
  const lines = [
    { label: 'Concourse board', href: '/' },
    { label: 'Sidings', href: '/sidings' },
    { label: 'Surveys', href: '/surveys' },
  ]
  const shell = (props: Partial<Parameters<typeof AppShell>[0]> = {}, path = '/') => (
    <MemoryRouter initialEntries={[path]}>
      <AppShell lines={lines} {...props}>
        <p>body</p>
      </AppShell>
    </MemoryRouter>
  )

  beforeEach(() => {
    window.localStorage.clear()
    document.documentElement.removeAttribute('data-theme')
  })

  it('filterNavLines keeps lines containing the query, case-insensitively', () => {
    expect(filterNavLines(lines, 'SID').map((l) => l.label)).toEqual(['Sidings'])
    expect(filterNavLines(lines, '  ')).toHaveLength(3)
    expect(filterNavLines(lines, 'nothing')).toEqual([])
  })

  it('filters sidebar lines as the operator types', () => {
    render(shell())
    fireEvent.change(screen.getByLabelText('Filter lines'), { target: { value: 'surv' } })
    expect(screen.getByRole('link', { name: 'Surveys' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Sidings' })).toBeNull()
  })

  it('renders router links and marks only the current destination aria-current', () => {
    render(shell({}, '/sidings'))
    expect(screen.getByRole('link', { name: 'Sidings' })).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('link', { name: 'Surveys' })).not.toHaveAttribute('aria-current')
    expect(screen.getByRole('link', { name: 'Concourse board' })).not.toHaveAttribute(
      'aria-current',
    )
  })

  it('defaults to auto (dark without a color-scheme query) and persists the chosen preference', () => {
    const { container } = render(shell())
    const root = container.querySelector('.ds-shell') as HTMLElement
    expect(root.getAttribute('data-theme')).toBe('dark')
    expect(screen.getByRole('button', { name: 'Auto' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('button', { name: 'Light' }))
    expect(root.getAttribute('data-theme')).toBe('light')
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('light')
    // The shell must never write the document root (would leak into other stories/pages).
    expect(document.documentElement.getAttribute('data-theme')).toBeNull()
  })

  it('reads the legacy flapboard.theme key when flapboard-theme is unset', () => {
    window.localStorage.setItem('flapboard.theme', 'light')
    const { container } = render(shell())
    expect((container.querySelector('.ds-shell') as HTMLElement).getAttribute('data-theme')).toBe(
      'light',
    )
    expect(screen.getByRole('button', { name: 'Light' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('prefers flapboard-theme over the legacy key', () => {
    window.localStorage.setItem('flapboard.theme', 'light')
    window.localStorage.setItem(THEME_STORAGE_KEY, 'dark')
    const { container } = render(shell())
    expect((container.querySelector('.ds-shell') as HTMLElement).getAttribute('data-theme')).toBe(
      'dark',
    )
  })

  it('follows prefers-color-scheme only in auto mode', () => {
    vi.stubGlobal(
      'matchMedia',
      vi.fn((query: string) => ({
        matches: query.includes('light'),
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    )
    try {
      const { container } = render(shell())
      const root = () => container.querySelector('.ds-shell') as HTMLElement
      expect(root().getAttribute('data-theme')).toBe('light')
      fireEvent.click(screen.getByRole('button', { name: 'Dark' }))
      expect(root().getAttribute('data-theme')).toBe('dark')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('renders live project and Outbox counts from the sidebar data', () => {
    const sidebar: SidebarData = {
      OutboxCount: 7,
      ActiveSurveyCount: 2,
      TopProjects: [{ Slug: 'alpha', DisplayName: 'Alpha', OpenCount: 3, TotalCount: 9 }],
      OtherProjects: [{ Slug: 'beta', OpenCount: 0, TotalCount: 1 }],
    }
    const routed = [
      { label: 'Outbox', href: '/outbox' },
      { label: 'Surveys', href: '/surveys' },
    ]
    render(shell({ lines: routed, sidebar }))
    expect(screen.getByRole('link', { name: 'Outbox' }).parentElement).toHaveTextContent('7')
    expect(screen.getByRole('link', { name: 'Surveys' }).parentElement).toHaveTextContent('2')
    expect(screen.getByRole('link', { name: 'Alpha' })).toHaveTextContent('Alpha')
    expect(screen.getByRole('link', { name: 'Alpha' })).toHaveTextContent('↓3')
    expect(screen.getByRole('link', { name: 'Alpha' })).toHaveAttribute(
      'title',
      expect.stringContaining('9 total'),
    )
    expect(screen.getByRole('link', { name: 'beta' })).toBeInTheDocument()
  })

  it('partitions top and other project lines; other lines stay reachable and filterable', () => {
    const sidebar: SidebarData = {
      TopProjects: [{ Slug: 'alpha', DisplayName: 'Alpha', OpenCount: 3, TotalCount: 9 }],
      OtherProjects: [{ Slug: 'beta', DisplayName: 'Beta', OpenCount: 0, TotalCount: 1 }],
    }
    render(shell({ lines: [{ label: 'Concourse board', href: '/' }], sidebar }, '/?project=alpha'))
    const nav = screen.getByRole('navigation', { name: 'primary' })
    // The active top line is current; the other line is still a real link to its filter.
    expect(within(nav).getByRole('link', { name: 'Alpha' })).toHaveAttribute('aria-current', 'page')
    expect(within(nav).getByRole('link', { name: 'Beta' })).toHaveAttribute(
      'href',
      '/?project=beta',
    )
    fireEvent.change(screen.getByLabelText('Filter lines'), { target: { value: 'bet' } })
    expect(within(nav).getByRole('link', { name: 'Beta' })).toBeInTheDocument()
    expect(within(nav).queryByRole('link', { name: 'Alpha' })).toBeNull()
  })

  it('shows the honest "no data" mark when a count read failed', () => {
    render(
      shell({
        lines: [{ label: 'Outbox', href: '/outbox' }],
        sidebar: {
          OutboxUnavailable: true,
          OpenUnavailable: true,
          InboxItem: { Slug: 'inbox', DisplayName: 'Inbox', OpenCount: 4, TotalCount: 9 },
          TopProjects: [{ Slug: 'alpha', DisplayName: 'Alpha', OpenCount: 2, TotalCount: 7 }],
        },
      }),
    )
    expect(screen.getByRole('link', { name: 'Outbox' }).parentElement).toHaveTextContent('—')
    expect(screen.getByRole('link', { name: 'Inbox' }).parentElement).toHaveTextContent('—')
    expect(screen.getByRole('link', { name: 'Alpha' }).parentElement).toHaveTextContent('—')
    expect(screen.getByRole('link', { name: 'Alpha' }).parentElement).not.toHaveTextContent('2/7')
  })

  it('follows an explicit initialTheme (Storybook toolbar) when it changes', () => {
    const { container, rerender } = render(shell({ initialTheme: 'dark' }))
    const root = () => container.querySelector('.ds-shell') as HTMLElement
    expect(root().getAttribute('data-theme')).toBe('dark')
    rerender(
      <MemoryRouter>
        <AppShell lines={lines} initialTheme="light">
          <p>body</p>
        </AppShell>
      </MemoryRouter>,
    )
    expect(root().getAttribute('data-theme')).toBe('light')
  })

  it('renders the split-flap brand logo and groups live indicator with theme controls', () => {
    const { container } = render(shell({ station: { live: 'LIVE', dev: true } }))
    const logo = screen.getByRole('link', { name: 'Flapboard — Concourse' })
    expect(logo).toHaveAttribute('href', '/')
    expect(logo.querySelector('svg.ds-brand-icon')).not.toBeNull()
    const flaps = Array.from(logo.querySelectorAll('.ds-flap')).map((el) => el.textContent)
    expect(flaps.join('')).toBe('FLAPBOARD')
    const right = container.querySelector('.ds-topbar-right') as HTMLElement
    expect(right).not.toBeNull()
    expect(right.querySelector('.ds-live[data-live="LIVE"] .ds-live-dot')).not.toBeNull()
    expect(within(right).getByRole('group', { name: 'Theme' })).toBeInTheDocument()
  })

  it('isCurrentDestination treats a project line as current only for that project', () => {
    expect(
      isCurrentDestination('/?project=alpha', { pathname: '/', search: '?project=alpha' }),
    ).toBe(true)
    expect(
      isCurrentDestination('/?project=beta', { pathname: '/', search: '?project=alpha' }),
    ).toBe(false)
    expect(isCurrentDestination('/', { pathname: '/', search: '?project=alpha' })).toBe(false)
    expect(isCurrentDestination('/external', { pathname: '/sidings', search: '' })).toBe(true)
  })
})

describe('tokens.css regressions', () => {
  const css = readFileSync(resolve(__dirname, 'tokens.css'), 'utf8')

  it('re-declares surface and split-flap logo tokens inside [data-theme="light"]', () => {
    const match = css.match(/\[data-theme=['"]light['"]\]\s*\{([^}]*)\}/)
    expect(match).not.toBeNull()
    const lightBlock = match![1]
    for (const token of [
      '--bg:',
      '--sidebar-bg:',
      '--panel:',
      '--panel-alt:',
      '--flap-logo-bg:',
      '--flap-logo-border:',
      '--flap-id:',
    ]) {
      expect(lightBlock).toContain(token)
    }
  })

  it('explicitly styles :visited anchors so visited links never revert to browser purple', () => {
    for (const selector of [
      ':where(a, a:visited)',
      '.ds-shell a:visited',
      '.ds-sidebar li a:visited',
      '.ds-sidebar li a:visited .nav-name',
      '.ds-shell a.ds-btn:visited',
      '.ds-shell a.ds-logo:visited',
    ]) {
      expect(css).toContain(selector)
    }
  })

  it('styles split-flap brand tiles, live status dots, segmented theme control, and form controls', () => {
    for (const selector of [
      '.ds-flap',
      '.ds-brand-icon',
      'grid-template-rows: auto minmax(0, 1fr)',
      ".ds-live[data-live='LIVE' i]",
      '.ds-theme .ds-btn[aria-pressed=',
      '.ds-filter-bar input',
      '.ds-filter-bar select',
    ]) {
      expect(css).toContain(selector)
    }
  })

  it('renders GitHub PR and Issue badges with Octocat icon, external link, state pill, and CI status', () => {
    const { container } = render(
      <MemoryRouter>
        <DispatchTable
          caption="GitHub linked dispatch"
          showLine={true}
          rows={[
            {
              Ticket: {
                id: 'FORMS-9',
                project: 'forms',
                kind: 'pr',
                status: 'in_progress',
                priority: 'normal',
                title: 'Parallelize functional test suites',
                updated_at: '2026-12-22T12:00:00Z',
                context: { ci_status: 'passing' },
                external_ref: {
                  adapter: 'github',
                  kind: 'pr',
                  key: 'org/repo#71936',
                  url: 'https://github.com/org/repo/pull/71936',
                  state: 'open',
                  direction: 'outbound',
                  head_sha: 'abc1234567890',
                },
              },
              DisplayID: 'FORMS-9-parallelize',
              Snippet: '',
              CommentCount: 3,
              SurveyResponded: 0,
              SurveyTotal: 0,
              ReporterDisplay: 'agent',
              ExternalShortRef: 'PR #71936',
            },
          ]}
        />
      </MemoryRouter>,
    )
    const link = screen.getByRole('link', { name: 'Linked PR #71936' })
    expect(link).toHaveAttribute('href', 'https://github.com/org/repo/pull/71936')
    expect(link.querySelector('svg.gh-icon')).not.toBeNull()
    expect(link).toHaveTextContent('PR #71936')
    expect(link.querySelector('.ext-state-open')).toHaveTextContent('open')
    expect(container.querySelector('.ci-badge.ci-passing')).toHaveTextContent('CI passing')
  })
})
