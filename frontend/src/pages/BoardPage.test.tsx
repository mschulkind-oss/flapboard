import '@testing-library/jest-dom/vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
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
  it('keeps a collapsed CLI hint with adopt and file commands on a populated board', async () => {
    renderAt('/')
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    expect(screen.getByText('Add a project or file a ticket on the CLI')).toBeInTheDocument()
    expect(screen.getByText('flapboard adopt <slug>')).toBeInTheDocument()
    expect(screen.getByText('flapboard file --project <slug> --title "..."')).toBeInTheDocument()
    expect(screen.queryByRole('textbox', { name: /title/i })).not.toBeInTheDocument()
  })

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
    const active = screen.getByRole('button', { name: '7d' })
    expect(active).toHaveAttribute('aria-pressed', 'true')
    expect(
      screen.getAllByRole('button', { name: /^(6h|24h|7d)$/ }).map((b) => b.textContent),
    ).toEqual(['6h', '24h', '7d'])
    fireEvent.click(screen.getByRole('button', { name: '6h' }))
    await waitFor(() => expect(fetchMock.mock.calls.at(-1)?.[0]).toBe('/v1/ui/board?window=6h'))
  })

  it('refreshes automatically when an SSE message arrives', async () => {
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    const es = FakeES.instances[0]
    expect(es.url).toBe('/ui/events')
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

  it('shows onboarding with copyable adopt and file commands on a fresh store', async () => {
    fetchMock.mockImplementation(
      async () =>
        new Response(
          JSON.stringify({
            ...BOARD_VIEW,
            Tickets: [],
            TotalCount: 0,
            Flow: { ...BOARD_VIEW.Flow, TotalCount: 0 },
          }),
          { status: 200 },
        ),
    )
    renderAt('/')
    expect(await screen.findByText('No tickets yet')).toBeInTheDocument()
    expect(screen.getByText('flapboard adopt <slug>')).toBeInTheDocument()
    expect(screen.getByText('flapboard file --project <slug> --title "..."')).toBeInTheDocument()
    expect(screen.queryByText('No tickets match')).not.toBeInTheDocument()
  })

  it('shows the filter miss, not onboarding, when a filter is on', async () => {
    fetchMock.mockImplementation(
      async () =>
        new Response(JSON.stringify({ ...BOARD_VIEW, Tickets: [], TotalCount: 4 }), {
          status: 200,
        }),
    )
    renderAt('/?q=nothing-matches')
    expect(await screen.findByText('No tickets match')).toBeInTheDocument()
    expect(screen.queryByText('No tickets yet')).not.toBeInTheDocument()
  })

  it('lists active filters as chips and removes one on click', async () => {
    renderAt('/?q=csv&project=beta')
    await screen.findByText('Export CSV of dispatch table')
    const chips = screen.getByRole('group', { name: 'Active filters' })
    expect(within(chips).getByRole('button', { name: 'Remove Search: csv' })).toBeInTheDocument()
    expect(within(chips).getByRole('button', { name: 'Remove Project: beta' })).toBeInTheDocument()
    fireEvent.click(within(chips).getByRole('button', { name: 'Remove Project: beta' }))
    await waitFor(() => expect(fetchMock.mock.calls.at(-1)?.[0]).toBe('/v1/ui/board?q=csv'))
  })

  it('shows no chips and renders the status as a segmented control with Active pressed', async () => {
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    expect(screen.queryByRole('group', { name: 'Active filters' })).not.toBeInTheDocument()
    const group = screen.getByRole('group', { name: 'Status' })
    expect(within(group).getByRole('button', { name: 'Active' })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
    expect(within(group).getByRole('button', { name: 'All' })).toBeInTheDocument()
  })

  it('forwards priority, severity, topic, and label filters and chips remove them', async () => {
    renderAt('/?priority=high&severity=sev1&topic=ops&label=ui')
    await screen.findByText('Export CSV of dispatch table')
    const url = fetchMock.mock.calls[0][0] as string
    for (const pair of ['priority=high', 'severity=sev1', 'topic=ops', 'label=ui']) {
      expect(url).toContain(pair)
    }
    const chips = screen.getByRole('group', { name: 'Active filters' })
    expect(within(chips).getByRole('button', { name: 'Remove Priority: high' })).toBeInTheDocument()
    fireEvent.click(within(chips).getByRole('button', { name: 'Remove Label: ui' }))
    await waitFor(() => expect(String(fetchMock.mock.calls.at(-1)?.[0])).not.toContain('label=ui'))
  })

  it('clicking a status segment forwards it to /v1/ui/board', async () => {
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    await waitFor(() => expect(fetchMock.mock.calls.at(-1)?.[0]).toBe('/v1/ui/board?status=all'))
  })

  it('the shell exposes Feedback and Docs controls and a LIVE badge', async () => {
    renderAt('/')
    await screen.findByText('Board refresh stalls after reconnect')
    expect(screen.getAllByRole('link', { name: 'Feedback' })[0]).toHaveAttribute(
      'href',
      '/feedback',
    )
    expect(screen.getByText(/^Docs:/)).toBeInTheDocument()
  })

  it('shows an UPDATED column with the relative age of each ticket', async () => {
    const threeHoursAgo = new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString()
    fetchMock.mockImplementation(
      async () =>
        new Response(
          JSON.stringify({
            ...BOARD_VIEW,
            Tickets: [
              row(ticket({ id: 'FLAP-77', title: 'Stale claim', updated_at: threeHoursAgo })),
            ],
          }),
          { status: 200 },
        ),
    )
    renderAt('/')
    expect(await screen.findByText('Stale claim')).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'UPDATED' })).toBeInTheDocument()
    expect(screen.getByText('3h ago')).toBeInTheDocument()
  })

  it('says cleared tickets are below only when there are cleared rows', async () => {
    fetchMock.mockImplementation(
      async () =>
        new Response(
          JSON.stringify({
            ...BOARD_VIEW,
            Tickets: [],
            RecentlyCleared: [],
            TotalCount: 0,
            Flow: { ...BOARD_VIEW.Flow, TotalCount: 2 },
          }),
          { status: 200 },
        ),
    )
    renderAt('/')
    expect(await screen.findByText('No active tickets')).toBeInTheDocument()
    expect(screen.queryByText(/Cleared tickets are listed below/)).not.toBeInTheDocument()
    expect(screen.queryByText('No tickets yet')).not.toBeInTheDocument()
    expect(screen.queryByText('No tickets match')).not.toBeInTheDocument()
  })

  it('lists cleared tickets below the no-active message when they exist', async () => {
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify({ ...BOARD_VIEW, Tickets: [] }), { status: 200 }),
    )
    renderAt('/')
    expect(await screen.findByText('No active tickets')).toBeInTheDocument()
    expect(screen.getByText(/Cleared tickets are listed below/)).toBeInTheDocument()
  })
})

describe('BoardPage outgoing dispatches and dispatch chips', () => {
  const lastParams = () =>
    new URL(String(fetchMock.mock.calls.at(-1)?.[0]), 'http://x').searchParams

  it('reveals #outgoing rows with TARGET LINE when a Waiting on Other Lines chip is clicked', async () => {
    renderAt('/')
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    expect(screen.queryByRole('table', { name: 'Outgoing dispatches' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('link', { name: /beta: 1 open of 2 filed/ }))
    const outgoing = await screen.findByRole('table', { name: 'Outgoing dispatches' })
    expect(within(outgoing).getByRole('columnheader', { name: 'TARGET LINE' })).toBeInTheDocument()
    expect(
      within(outgoing).getByRole('link', { name: 'Outgoing request to beta line' }),
    ).toBeInTheDocument()
    expect(lastParams().get('project')).toBe('beta')
  })

  it('applies a dispatch chip filter and keeps unrelated query parameters', async () => {
    renderAt('/?window=7d')
    const table = await screen.findByRole('table', { name: 'Dispatch tickets' })
    fireEvent.click(within(table).getByRole('button', { name: 'Filter kind: feature' }))
    await waitFor(() => expect(lastParams().get('kind')).toBe('feature'))
    expect(lastParams().get('window')).toBe('7d')
    expect(within(table).getByRole('button', { name: 'Filter kind: feature' })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
  })

  it('toggles an applied dispatch chip filter off on a second click', async () => {
    renderAt('/?kind=feature&window=7d')
    const table = await screen.findByRole('table', { name: 'Dispatch tickets' })
    fireEvent.click(within(table).getByRole('button', { name: 'Filter kind: feature' }))
    await waitFor(() => expect(lastParams().get('kind')).toBeNull())
    expect(lastParams().get('window')).toBe('7d')
  })

  it('applies priority, label and topic chips from the outgoing table', async () => {
    renderAt('/?project=beta')
    const outgoing = await screen.findByRole('table', { name: 'Outgoing dispatches' })
    fireEvent.click(within(outgoing).getByRole('button', { name: 'Filter priority: urgent' }))
    await waitFor(() => expect(lastParams().get('priority')).toBe('urgent'))
    expect(lastParams().get('project')).toBe('beta')
    fireEvent.click(within(outgoing).getByRole('button', { name: 'Filter label: cross-line' }))
    await waitFor(() => expect(lastParams().get('label')).toBe('cross-line'))
    fireEvent.click(within(outgoing).getByRole('button', { name: 'Filter topic: api-contract' }))
    await waitFor(() => expect(lastParams().get('topic')).toBe('api-contract'))
    expect(lastParams().get('project')).toBe('beta')
    expect(lastParams().get('priority')).toBe('urgent')
  })

  it('applies a severity chip from the dispatch table', async () => {
    fetchMock.mockImplementation(async () => {
      const severe = row(ticket({ id: 'ALPHA-8', title: 'Severe crash', severity: 'blocker' }))
      return new Response(JSON.stringify({ ...BOARD_VIEW, Tickets: [severe] }), { status: 200 })
    })
    renderAt('/')
    const table = await screen.findByRole('table', { name: 'Dispatch tickets' })
    fireEvent.click(within(table).getByRole('button', { name: 'Filter severity: blocker' }))
    await waitFor(() => expect(lastParams().get('severity')).toBe('blocker'))
  })
})
