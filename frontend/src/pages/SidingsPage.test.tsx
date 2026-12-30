import '@testing-library/jest-dom/vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SidingsPage, {
  EMPTY_STATE_COMMAND,
  SidingsContent,
  repoCommand,
  starterCommand,
  type SidingsWireView,
} from './SidingsPage'
import { SIDINGS_VIEW, SIDINGS_VIEW_EMPTY, row, ticket } from './boardFixtures'

class FakeES {
  static instances: FakeES[] = []
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  private listeners = new Map<string, (ev: MessageEvent) => void>()
  constructor(public url: string) {
    FakeES.instances.push(this)
  }
  addEventListener(type: string, fn: (ev: MessageEvent) => void) {
    this.listeners.set(type, fn)
  }
  /** Named frame, as the server sends it (`event: <type>`). */
  named(type: string, data: unknown) {
    this.listeners.get(type)?.(new MessageEvent(type, { data: JSON.stringify(data) }))
  }
  close() {}
}

let fetchMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  FakeES.instances = []
  vi.stubGlobal('EventSource', FakeES)
  fetchMock = vi.fn(async () => new Response(JSON.stringify(SIDINGS_VIEW), { status: 200 }))
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/sidings" element={<SidingsPage />} />
        <Route path="/external" element={<SidingsPage />} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('SidingsPage', () => {
  it('loads /v1/ui/sidings and renders the summary, sources, and tickets', async () => {
    renderAt('/sidings')
    expect(await screen.findByText('Upstream fails on Node 24')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/sidings')
    expect(screen.getAllByText('vendor-kit').length).toBeGreaterThan(0)
  })

  it('also serves the /external alias', async () => {
    renderAt('/external')
    expect(await screen.findByText('Upstream fails on Node 24')).toBeInTheDocument()
  })

  it('filters by search text and by siding in the URL-synced query', async () => {
    // Mock the server's q handling: it filters titles, not the page.
    fetchMock.mockImplementation(async (url: string) => {
      const q = (new URL(url, 'http://x').searchParams.get('q') ?? '').toLowerCase()
      const body = {
        ...SIDINGS_VIEW,
        Tickets: (SIDINGS_VIEW.Tickets ?? []).filter((r) =>
          r.Ticket.title.toLowerCase().includes(q),
        ),
      }
      return new Response(JSON.stringify(body), { status: 200 })
    })
    renderAt('/sidings?source=partner-api')
    await screen.findByText('Webhook retry window too short')
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/sidings?source=partner-api')
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search' }), {
      target: { value: 'node' },
    })
    await waitFor(() =>
      expect(screen.queryByText('Webhook retry window too short')).not.toBeInTheDocument(),
    )
    expect(screen.getByText('Upstream fails on Node 24')).toBeInTheDocument()
  })

  it('refreshes on SSE messages and shows RECONNECTING after an error', async () => {
    renderAt('/sidings')
    await screen.findByText('Upstream fails on Node 24')
    const es = FakeES.instances[0]
    act(() => es.onopen?.(new Event('open')))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    act(() => es.named('ticket.created', { type: 'ticket.created' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3))
    act(() => es.onerror?.(new Event('error')))
    expect(screen.getByText('RECONNECTING')).toBeInTheDocument()
  })

  it('sends the search to the server so matches outside the unsearched rows still appear', async () => {
    const hit = row(ticket({ id: 'EXT-900', title: 'Old siding ticket outside window' }))
    fetchMock.mockImplementation(async (url: string) => {
      const body = url.includes('q=outside') ? { ...SIDINGS_VIEW, Tickets: [hit] } : SIDINGS_VIEW
      return new Response(JSON.stringify(body), { status: 200 })
    })
    renderAt('/sidings?q=outside')
    expect(await screen.findByText('Old siding ticket outside window')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/sidings?q=outside')
  })

  it('renders server matches whose text the local row fields do not contain', async () => {
    // The server matched this ticket on a comment body; the page must not re-filter it.
    const hit = row(ticket({ id: 'EXT-901', title: 'Siding retry notes' }))
    fetchMock.mockImplementation(
      async () =>
        new Response(JSON.stringify({ ...SIDINGS_VIEW, Tickets: [hit] }), { status: 200 }),
    )
    renderAt('/sidings?q=comment-only-term')
    expect(await screen.findByText('Siding retry notes')).toBeInTheDocument()
  })

  it('builds a copyable starter command for a siding', () => {
    expect(starterCommand('vendor-kit')).toContain('flapboard file --siding vendor-kit')
  })

  it('offers a copyable file --siding command in the empty state, not adopt', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    render(
      <MemoryRouter>
        <SidingsContent
          view={SIDINGS_VIEW_EMPTY}
          live="LIVE"
          filters={{ q: '', source: '', status: '' }}
          onFiltersChange={() => {}}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText('No sidings yet')).toBeInTheDocument()
    expect(screen.getByText(/creates it, and it then appears here/)).toBeInTheDocument()
    expect(screen.queryByText(/flapboard adopt/)).not.toBeInTheDocument()
    expect(EMPTY_STATE_COMMAND).toBe(
      'flapboard file --siding SIDING --kind idea --title "<what you need>"',
    )
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
    })
    expect(writeText).toHaveBeenCalledWith(EMPTY_STATE_COMMAND)
  })

  it('offers a copyable projects update --repo command for a siding missing its repo', () => {
    render(
      <MemoryRouter>
        <SidingsContent
          view={SIDINGS_VIEW}
          live="LIVE"
          filters={{ q: '', source: '', status: '' }}
          onFiltersChange={() => {}}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText(/Missing a repo: partner-api/)).toBeInTheDocument()
    expect(screen.getByText(repoCommand('partner-api'))).toBeInTheDocument()
    expect(screen.getByText('Target GitHub repo needed for 1 siding(s)')).toBeInTheDocument()
    expect(repoCommand('partner-api')).toBe(
      'flapboard projects update partner-api --repo OWNER/NAME',
    )
  })

  it('renders inside the themed AppShell and links each ticket title to its ticket', async () => {
    const { container } = renderAt('/sidings')
    await screen.findByText('Upstream fails on Node 24')
    expect(container.querySelector('.ds-shell[data-theme]')).not.toBeNull()
    const link = screen.getByRole('link', { name: 'Upstream fails on Node 24' })
    expect(link).toHaveAttribute('href', `/tickets/${SIDINGS_VIEW.Tickets?.[0].DisplayID}`)
  })

  it('renders DispatchTable with SIDING and FRICTION & REPRO for the unfiltered queue and hides SIDING when scoped', async () => {
    const { unmount } = renderAt('/sidings')
    await screen.findByText('Upstream fails on Node 24')
    const headers = within(screen.getByRole('table', { name: 'Siding tickets' }))
      .getAllByRole('columnheader')
      .map((th) => th.textContent)
    expect(headers).toEqual(['ID', 'SIDING', 'STATE', 'FRICTION & REPRO', 'UPDATED', 'REPORTER'])
    unmount()

    renderAt('/sidings?source=partner-api')
    await screen.findByText('Webhook retry window too short')
    const scoped = within(screen.getByRole('table', { name: 'Siding tickets' }))
      .getAllByRole('columnheader')
      .map((th) => th.textContent)
    expect(scoped).toEqual(['ID', 'STATE', 'FRICTION & REPRO', 'UPDATED', 'REPORTER'])
  })

  it('clicking a LINE chip toggles the siding filter while keeping q and status', async () => {
    renderAt('/sidings?q=node&status=triaged')
    await screen.findByText('Upstream fails on Node 24')
    fetchMock.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'Filter project: vendor-kit' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    const url = new URL(fetchMock.mock.calls.at(-1)?.[0] as string, 'http://x')
    expect(url.searchParams.get('source')).toBe('vendor-kit')
    expect(url.searchParams.get('q')).toBe('node')
    expect(url.searchParams.get('status')).toBe('triaged')
  })

  it('segmented status filters show counts and own the status param', async () => {
    renderAt('/sidings')
    await screen.findByText('Upstream fails on Node 24')
    const open = screen.getByRole('button', { name: /^Open/ })
    const all = screen.getByRole('button', { name: /^All/ })
    // With no status in the URL or view, the effective status is 'open' (the server default).
    expect(open).toHaveAttribute('aria-pressed', 'true')
    expect(all).toHaveAttribute('aria-pressed', 'false')
    expect(open).toHaveTextContent('2')
    expect(all).toHaveTextContent('6')
    fetchMock.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'resolved' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    expect(fetchMock.mock.calls.at(-1)?.[0]).toBe('/v1/ui/sidings?status=resolved')
  })

  it("'All' requests status=all and marks itself pressed from the effective status", async () => {
    renderAt('/sidings')
    await screen.findByText('Upstream fails on Node 24')
    fetchMock.mockClear()
    fireEvent.click(screen.getByRole('button', { name: /^All/ }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    expect(fetchMock.mock.calls.at(-1)?.[0]).toBe('/v1/ui/sidings?status=all')
    await waitFor(() =>
      expect(screen.getByRole('button', { name: /^All/ })).toHaveAttribute('aria-pressed', 'true'),
    )
    expect(screen.getByRole('button', { name: /^Open/ })).toHaveAttribute('aria-pressed', 'false')
  })

  it('Clear appears for active filters and resets them', async () => {
    renderAt('/sidings?q=node&source=vendor-kit')
    await screen.findByText('Upstream fails on Node 24')
    fetchMock.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    expect(fetchMock.mock.calls.at(-1)?.[0]).toBe('/v1/ui/sidings')
  })

  it('keeps the source directory collapsed and reports unavailable sources honestly', () => {
    const { container, rerender } = render(
      <MemoryRouter>
        <SidingsContent
          view={SIDINGS_VIEW}
          live="LIVE"
          filters={{ q: '', source: '', status: '' }}
          onFiltersChange={() => {}}
        />
      </MemoryRouter>,
    )
    const dir = screen.getByText('Sidings directory (2)').closest('details')
    expect(dir).not.toHaveAttribute('open')
    expect(container).toContainElement(dir as HTMLElement)

    rerender(
      <MemoryRouter>
        <SidingsContent
          view={{ ...SIDINGS_VIEW, SourcesUnavailable: true }}
          live="LIVE"
          filters={{ q: '', source: '', status: '' }}
          onFiltersChange={() => {}}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText('The siding directory could not be loaded.')).toBeInTheDocument()
    expect(screen.queryByText('Sidings directory (2)')).not.toBeInTheDocument()
  })

  it('keeps the zero-sidings onboarding visible without a collapsed disclosure', () => {
    render(
      <MemoryRouter>
        <SidingsContent
          view={SIDINGS_VIEW_EMPTY}
          live="LIVE"
          filters={{ q: '', source: '', status: '' }}
          onFiltersChange={() => {}}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText('No sidings yet')).toBeVisible()
    expect(screen.getByText(EMPTY_STATE_COMMAND)).toBeVisible()
  })

  it('shows summary no data and the comment-count notice honestly', () => {
    render(
      <MemoryRouter>
        <SidingsContent
          view={
            {
              ...SIDINGS_VIEW,
              SummaryUnavailable: true,
              CommentCountsUnavailable: true,
            } as SidingsWireView
          }
          live="LIVE"
          filters={{ q: '', source: '', status: '' }}
          onFiltersChange={() => {}}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText('Siding summary could not be loaded.')).toBeInTheDocument()
    expect(screen.getByText(/Reply counts are unavailable/)).toBeInTheDocument()
  })

  describe('GitHub upstream disclosure', () => {
    const filters = { q: '', source: '', status: '' }
    function upstream(view: SidingsWireView) {
      render(
        <MemoryRouter>
          <SidingsContent view={view} live="LIVE" filters={filters} onFiltersChange={() => {}} />
        </MemoryRouter>,
      )
      const summaries = Array.from(document.querySelectorAll('details.ds-disclosure > summary'))
      const found = summaries.find((el) => /GitHub/i.test(el.textContent ?? ''))
      return found?.closest('details') as HTMLDetailsElement
    }

    it('starts collapsed and shows the fallback link once expanded in the ready and read-only state', () => {
      const details = upstream({
        ...SIDINGS_VIEW,
        MissingRepoSidings: [],
        ReadOnly: true,
        GitHubStatus: {
          gh_installed: true,
          gh_authenticated: true,
          upstream_enabled: true,
          ready: true,
          read_only: true,
        },
      } as SidingsWireView)
      expect(details).not.toHaveAttribute('open')
      const link = within(details).getByRole('link', { name: 'Open pre-filled issue in GitHub' })
      expect(link).toHaveAttribute('href', SIDINGS_VIEW.FallbackIssueURL)
      expect(
        within(details).getByText(/Read-only: upstream filing is host-only/),
      ).toBeInTheDocument()
    })

    it('shows host CLI rungs when upstream is not enabled and when a repo is missing', () => {
      const details = upstream({
        ...SIDINGS_VIEW,
        GitHubStatus: {
          gh_installed: true,
          gh_authenticated: true,
          upstream_enabled: false,
          ready: false,
          read_only: true,
        },
      } as SidingsWireView)
      expect(screen.getByText('GitHub Upstream is off')).toBeInTheDocument()
      expect(within(details).getByText('flapboard github enable')).toBeInTheDocument()
      expect(within(details).getByText(repoCommand('partner-api'))).toBeInTheDocument()
    })

    it('shows an honest no data when there is no fallback URL', () => {
      const details = upstream({ ...SIDINGS_VIEW, FallbackIssueURL: '' } as SidingsWireView)
      expect(within(details).getByText('no data')).toBeInTheDocument()
      expect(within(details).queryByRole('link')).not.toBeInTheDocument()
    })
  })
})
