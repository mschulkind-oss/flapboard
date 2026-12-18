import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { render, screen, waitFor } from '@testing-library/react'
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
