import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import App from './App'
import { BOARD_VIEW, SIDINGS_VIEW } from './pages/boardFixtures'
import {
  feedbackReady,
  outboxPopulated,
  roadmapPopulated,
  surveysPopulated,
} from './pages/fixtures'
import { activeView } from './pages/ticketFixtures'

describe('App smoke test', () => {
  it('renders the placeholder for unknown routes', () => {
    render(
      <MemoryRouter initialEntries={['/no-such-page']}>
        <App />
      </MemoryRouter>,
    )
    expect(screen.getByRole('heading', { name: 'Flapboard' })).toBeInTheDocument()
    expect(screen.getByText('Not found is not built yet.')).toBeInTheDocument()
  })

  it('serves the legacy /projects/:slug/roadmap URL with the project filter', async () => {
    const fetchMock = vi.fn<(url: string) => Promise<Response>>(
      async () => new Response('{}', { status: 200 }),
    )
    vi.stubGlobal('fetch', fetchMock)
    try {
      render(
        <MemoryRouter initialEntries={['/projects/alpha/roadmap']}>
          <App />
        </MemoryRouter>,
      )
      await waitFor(() => expect(fetchMock).toHaveBeenCalled())
      expect(fetchMock.mock.calls[0]?.[0]).toBe('/v1/ui/roadmap?project=alpha')
      expect(screen.queryByText('Not found is not built yet.')).not.toBeInTheDocument()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('imports the design-system tokens into the app bundle', () => {
    const main = readFileSync(resolve(__dirname, 'main.tsx'), 'utf8')
    expect(main).toMatch(/import\s+['"]\.\/design-system\/tokens\.css['"]/)
  })
})

describe('loading states', () => {
  beforeEach(() => {
    vi.stubGlobal(
      'EventSource',
      class {
        close() {}
        addEventListener() {}
      },
    )
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  const routes = [
    '/',
    '/sidings',
    '/surveys',
    '/outbox',
    '/roadmap',
    '/feedback',
    '/tickets/FLAP-1',
  ]

  it.each(routes)('marks only the pending state of %s as aria-busy', async (path) => {
    vi.stubGlobal(
      'fetch',
      vi.fn(() => new Promise<Response>(() => {})),
    )
    const { container, unmount } = render(
      <MemoryRouter initialEntries={[path]}>
        <App />
      </MemoryRouter>,
    )
    expect(container.querySelector('.ds-shell[data-theme] [aria-busy="true"]')).not.toBeNull()
    unmount()
  })

  it.each(routes)('clears aria-busy on %s once the fetch has failed', async (path) => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response('boom', { status: 500 })),
    )
    const { container } = render(
      <MemoryRouter initialEntries={[path]}>
        <App />
      </MemoryRouter>,
    )
    await waitFor(() => expect(container.querySelector('[aria-busy="true"]')).toBeNull())
    expect(container.querySelector('.ds-shell[data-theme]')).not.toBeNull()
  })

  it.each([
    ['/', '/v1/ui/board', BOARD_VIEW],
    ['/sidings', '/v1/ui/sidings', SIDINGS_VIEW],
    ['/surveys', '/v1/ui/surveys', surveysPopulated],
    ['/outbox', '/v1/ui/outbox', outboxPopulated],
    ['/roadmap', '/v1/ui/roadmap', roadmapPopulated],
    ['/feedback', '/v1/ui/feedback', feedbackReady],
    ['/tickets/FLAP-1', '/v1/ui/tickets/FLAP-1', activeView],
  ])('clears aria-busy on %s once the view loads', async (path, prefix, body) => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string) => {
        if (!url.startsWith(prefix)) return new Response('{}', { status: 404 })
        return new Response(JSON.stringify(body), { status: 200 })
      }),
    )
    const { container } = render(
      <MemoryRouter initialEntries={[path]}>
        <App />
      </MemoryRouter>,
    )
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull()
    await waitFor(() => expect(container.querySelector('[aria-busy="true"]')).toBeNull())
    expect(container.querySelector('.ds-shell[data-theme]')).not.toBeNull()
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })
})

describe('router-root live stream', () => {
  interface FakeSource {
    url: string
    onmessage: ((ev: MessageEvent) => void) | null
    close: () => void
  }
  let sources: FakeSource[]

  let closeCalls = 0

  beforeEach(() => {
    window.localStorage.clear()
    sources = []
    closeCalls = 0
    vi.stubGlobal(
      'EventSource',
      class {
        url: string
        onmessage: ((ev: MessageEvent) => void) | null = null
        onopen: (() => void) | null = null
        onerror: (() => void) | null = null
        constructor(url: string) {
          this.url = url
          sources.push(this)
        }
        close() {
          closeCalls += 1
        }
        addEventListener() {}
        removeEventListener() {}
      },
    )
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('keeps one /v1/events connection from Concourse to Surveys without closing and refreshes counts on events', async () => {
    let outboxPending = 2
    const fetchMock = vi.fn(async (url: string) => {
      if (url.startsWith('/v1/ui/board'))
        return new Response(
          JSON.stringify({
            ...BOARD_VIEW,
            OutboxCount: outboxPending,
            Sidebar: { OutboxCount: outboxPending },
          }),
          { status: 200 },
        )
      if (url.startsWith('/v1/ui/surveys'))
        return new Response(
          JSON.stringify({ ...surveysPopulated, Sidebar: { OutboxCount: outboxPending } }),
          {
            status: 200,
          },
        )
      return new Response('{}', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <MemoryRouter initialEntries={['/']}>
        <App />
      </MemoryRouter>,
    )
    const outboxCount = () => screen.getByRole('link', { name: 'Outbox' }).parentElement
    await waitFor(() => expect(outboxCount()).toHaveTextContent('2'))

    fireEvent.click(screen.getByRole('link', { name: 'Surveys' }))
    await waitFor(() =>
      expect(fetchMock.mock.calls.some(([u]) => String(u).startsWith('/v1/ui/surveys'))).toBe(true),
    )
    expect(screen.getByRole('link', { name: 'Surveys' })).toHaveAttribute('aria-current', 'page')

    // Navigation keeps the one router-root connection; original EventSource.close() was never called.
    expect(sources).toHaveLength(1)
    expect(sources[0]?.url).toBe('/v1/events')
    expect(closeCalls).toBe(0)

    outboxPending = 5
    act(() => {
      sources[0]?.onmessage?.({ data: JSON.stringify({ type: 'ticket.updated' }) } as MessageEvent)
    })
    await waitFor(() => expect(outboxCount()).toHaveTextContent('5'))
    expect(sources).toHaveLength(1)
    expect(closeCalls).toBe(0)
  })

  it('keeps one /v1/events connection across sidebar navigation and refreshes counts on events', async () => {
    let outboxPending = 1
    const sidebar = () => ({ ...outboxPopulated, Sidebar: { OutboxCount: outboxPending } })
    const fetchMock = vi.fn(async (url: string) => {
      if (url.startsWith('/v1/ui/outbox'))
        return new Response(JSON.stringify(sidebar()), { status: 200 })
      if (url.startsWith('/v1/ui/surveys'))
        return new Response(
          JSON.stringify({ ...surveysPopulated, Sidebar: { OutboxCount: outboxPending } }),
          {
            status: 200,
          },
        )
      return new Response('{}', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <MemoryRouter initialEntries={['/outbox']}>
        <App />
      </MemoryRouter>,
    )
    const outboxCount = () => screen.getByRole('link', { name: 'Outbox' }).parentElement
    await waitFor(() => expect(outboxCount()).toHaveTextContent('1'))

    fireEvent.click(screen.getByRole('link', { name: 'Surveys' }))
    await waitFor(() =>
      expect(fetchMock.mock.calls.some(([u]) => String(u).startsWith('/v1/ui/surveys'))).toBe(true),
    )
    expect(screen.getByRole('link', { name: 'Surveys' })).toHaveAttribute('aria-current', 'page')

    // Navigation keeps the one router-root connection; no per-route source was opened.
    expect(sources).toHaveLength(1)
    expect(sources[0]?.url).toBe('/v1/events')

    outboxPending = 5
    act(() => {
      sources[0]?.onmessage?.({ data: JSON.stringify({ type: 'ticket.updated' }) } as MessageEvent)
    })
    await waitFor(() => expect(outboxCount()).toHaveTextContent('5'))
    expect(sources).toHaveLength(1)
  })
})
