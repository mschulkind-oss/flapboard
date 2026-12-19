import '@testing-library/jest-dom/vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SidingsPage, {
  EMPTY_STATE_COMMAND,
  SidingsContent,
  repoCommand,
  starterCommand,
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
})
