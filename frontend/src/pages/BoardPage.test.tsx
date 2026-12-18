import '@testing-library/jest-dom/vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BoardPage from './BoardPage'
import { BOARD_VIEW, row, ticket } from './boardFixtures'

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
  fetchMock = vi.fn(async () => new Response(JSON.stringify(BOARD_VIEW), { status: 200 }))
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/" element={<BoardPage />} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('BoardPage', () => {
  it('loads /v1/ui/board and renders dispatch rows and the live status', async () => {
    renderAt('/')
    expect(await screen.findByText('Board refresh stalls after reconnect')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/board')
    expect(screen.getByText('CONNECTING')).toBeInTheDocument()
  })

  it('filters instantly by search text', async () => {
    // Mock the server's q handling: it filters titles, not the page.
    fetchMock.mockImplementation(async (url: string) => {
      const q = (new URL(url, 'http://x').searchParams.get('q') ?? '').toLowerCase()
      const keep = (r: { Ticket: { title: string } }) => r.Ticket.title.toLowerCase().includes(q)
      const body = {
        ...BOARD_VIEW,
        Tickets: (BOARD_VIEW.Tickets ?? []).filter(keep),
        RecentlyCleared: (BOARD_VIEW.RecentlyCleared ?? []).filter(keep),
      }
      return new Response(JSON.stringify(body), { status: 200 })
    })
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search' }), {
      target: { value: 'csv' },
    })
    expect(await screen.findByText('Export CSV of dispatch table')).toBeInTheDocument()
    await waitFor(() =>
      expect(screen.queryByText('Board refresh stalls after reconnect')).not.toBeInTheDocument(),
    )
  })

  it('syncs project filter to the server query string', async () => {
    renderAt('/?project=beta')
    await screen.findByText('Export CSV of dispatch table')
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/board?project=beta')
  })

  it('forwards the activity window to /v1/ui/board and offers 6h, 24h, and 7d', async () => {
    renderAt('/?window=7d')
    await screen.findByText('Export CSV of dispatch table')
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/board?window=7d')
    const select = screen.getByRole('combobox', { name: 'Window' }) as HTMLSelectElement
    expect(select.value).toBe('7d')
    expect(Array.from(select.options).map((o) => o.value)).toEqual(['6h', '24h', '7d'])
    fireEvent.change(select, { target: { value: '6h' } })
    await waitFor(() => expect(fetchMock.mock.calls.at(-1)?.[0]).toBe('/v1/ui/board?window=6h'))
  })

  it('refreshes automatically when an SSE message arrives', async () => {
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    const es = FakeES.instances[0]
    expect(es.url).toBe('/v1/events')
    act(() => es.onopen?.(new Event('open')))
    expect(screen.getByText('LIVE')).toBeInTheDocument()
    // The first open reconciles the snapshot (it may predate the subscription).
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    act(() => es.named('ticket.updated', { type: 'ticket.updated' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3))
  })

  it('sends the search to the server so matches outside the unsearched rows still appear', async () => {
    const outside = {
      ...BOARD_VIEW,
      Tickets: [
        ...(BOARD_VIEW.Tickets ?? []),
        row(ticket({ id: 'FLAP-999', title: 'Old ticket outside initial window' })),
      ],
    }
    fetchMock.mockImplementation(async (url: string) => {
      const body = url.includes('q=outside')
        ? { ...BOARD_VIEW, Tickets: (outside.Tickets ?? []).slice(-1) }
        : BOARD_VIEW
      return new Response(JSON.stringify(body), { status: 200 })
    })
    renderAt('/?q=outside')
    expect(await screen.findByText('Old ticket outside initial window')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/board?q=outside')
  })

  it('renders server matches whose text the local row fields do not contain', async () => {
    // The server matched this ticket on a comment body; the page must not re-filter it.
    const hit = row(ticket({ id: 'FLAP-500', title: 'Retry backoff notes' }))
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify({ ...BOARD_VIEW, Tickets: [hit] }), { status: 200 }),
    )
    renderAt('/?q=comment-only-term')
    expect(await screen.findByText('Retry backoff notes')).toBeInTheDocument()
  })

  it('keeps refreshing while SSE events keep arriving faster than the refresh window', async () => {
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    const es = FakeES.instances[0]
    act(() => es.onopen?.(new Event('open')))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    // One event every 40 ms for well over the 150 ms window: a debounce would never fire.
    for (let i = 0; i < 12; i++) {
      act(() => es.named('ticket.updated', { type: 'ticket.updated' }))
      await act(() => new Promise((r) => setTimeout(r, 40)))
    }
    await waitFor(() => expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(4))
  })

  it('keeps the snapshot but surfaces a failed refresh with a retry that recovers', async () => {
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    const es = FakeES.instances[0]
    fetchMock.mockImplementation(async () => new Response('boom', { status: 500 }))
    act(() => es.named('ticket.updated', { type: 'ticket.updated' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/refresh failed/)
    expect(screen.getByText('Board refresh stalls after reconnect')).toBeInTheDocument()
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify(BOARD_VIEW), { status: 200 }),
    )
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
  })

  it('renders inside the themed AppShell and links each title to its ticket', async () => {
    const { container } = renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    expect(container.querySelector('.ds-shell[data-theme]')).not.toBeNull()
    const link = screen.getByRole('link', { name: 'Board refresh stalls after reconnect' })
    expect(link).toHaveAttribute('href', `/tickets/${BOARD_VIEW.Tickets?.[0].DisplayID}`)
  })
})
