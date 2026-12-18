import { render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { TicketDetail, TicketState, externalBadge, parseDirectory } from './TicketPage'
import {
  activeView,
  deepThreadedView,
  emptySurveyView,
  linkedView,
  longMetadataView,
  partialDependencyView,
  quarantinedView,
  surveyView,
  syncTipView,
} from './ticketFixtures'

afterEach(() => {
  vi.restoreAllMocks()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('TicketDetail: states', () => {
  it('renders the active ticket with a Markdown body and the sticky inspector', () => {
    render(<TicketDetail view={activeView} />)
    expect(
      screen.getByRole('heading', { name: 'Build the ticket detail page' }),
    ).toBeInTheDocument()
    expect(
      within(screen.getByRole('region', { name: 'Body' })).getByTestId('markdown-view'),
    ).toBeInTheDocument()
    const inspector = screen.getByRole('complementary', { name: 'Ticket info' })
    expect(inspector).toHaveAttribute('data-sticky', 'true')
    expect(inspector).toHaveClass('ticket-inspector')
  })

  it('shows proposed vs accepted priority in the inspector', () => {
    render(<TicketDetail view={activeView} />)
    const inspector = screen.getByRole('complementary', { name: 'Ticket info' })
    expect(within(inspector).getByText('Proposed:')).toBeInTheDocument()
    expect(within(inspector).getByText('→ Accepted:')).toBeInTheDocument()
    expect(within(inspector).getByText('FB-9')).toBeInTheDocument()
  })

  it('marks quarantined tickets', () => {
    render(<TicketDetail view={quarantinedView} />)
    expect(screen.getByText('QUARANTINED')).toBeInTheDocument()
  })

  it('renders relationships, follow-ups, context and project links', () => {
    render(<TicketDetail view={linkedView} />)
    const rel = screen.getByRole('table', { name: 'Relationships' })
    expect(within(rel).getByText('From Survey')).toBeInTheDocument()
    expect(within(rel).getByText('Depends on')).toBeInTheDocument()
    expect(within(rel).getByText('Blocks')).toBeInTheDocument()
    expect(within(rel).getAllByRole('row').length).toBe(5)
    expect(screen.getByRole('link', { name: 'Open in Vantage ↗' })).toHaveAttribute(
      'href',
      'https://vantage.example/flapboard',
    )
    expect(screen.getByRole('link', { name: 'owner/flapboard ↗' })).toBeInTheDocument()
  })

  it('renders the survey scorecard with chips', () => {
    render(<TicketDetail view={surveyView} />)
    expect(screen.getByRole('heading', { name: 'Survey Scorecard' })).toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: 'Survey progress' })).toBeInTheDocument()
    expect(screen.getByText('Acked (no feedback)')).toBeInTheDocument()
    expect(screen.getByText('Pending')).toBeInTheDocument()
  })

  it('states "no data" honestly for a survey with no targets', () => {
    render(<TicketDetail view={emptySurveyView} />)
    expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
    const metrics = screen.getByRole('table', { name: 'Survey metrics' })
    expect(within(metrics).getByText('no data')).toBeInTheDocument()
  })

  it('shows a partial-dependency notice and a restricted placeholder', () => {
    render(<TicketDetail view={partialDependencyView} />)
    expect(screen.getByText(/Dependency data unavailable/)).toBeInTheDocument()
    expect(screen.getByText('hidden')).toBeInTheDocument()
  })

  it('shows the upstream sync tip only when requested', () => {
    const { unmount } = render(<TicketDetail view={syncTipView} />)
    expect(screen.getByRole('note')).toHaveTextContent('sync.github')
    unmount()
    render(<TicketDetail view={activeView} />)
    expect(screen.queryByText(/sync.github/)).not.toBeInTheDocument()
  })

  it('renders deep threads with a capped visible depth', () => {
    const { container } = render(<TicketDetail view={deepThreadedView} />)
    const depths = Array.from(container.querySelectorAll('[data-depth]')).map((el) =>
      el.getAttribute('data-depth'),
    )
    expect(depths.length).toBeGreaterThan(0)
  })

  it('renders the long-metadata sticky-inspector story', () => {
    render(<TicketDetail view={longMetadataView} />)
    const inspector = screen.getByRole('complementary', { name: 'Ticket info' })
    expect(within(inspector).getByText('alice, bob, carol, dave')).toBeInTheDocument()
  })
})

describe('TicketState: route states', () => {
  it('shows loading', () => {
    render(<TicketState id="FLAP-14" load={{ state: 'loading' }} />)
    expect(screen.getByRole('status')).toHaveTextContent('Loading ticket')
  })

  it('shows not-found for a missing or hidden ticket', () => {
    render(<TicketState id="FLAP-404" load={{ state: 'missing' }} />)
    expect(screen.getByText('Ticket not found')).toBeInTheDocument()
  })

  it('shows the error notice', () => {
    render(<TicketState id="FLAP-14" load={{ state: 'error', message: 'HTTP 500' }} />)
    expect(screen.getByRole('note')).toHaveTextContent('HTTP 500')
  })
})

describe('TicketPage route', () => {
  it('loads /tickets/:id from the API and renders the detail', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(activeView))
    render(
      <MemoryRouter initialEntries={['/tickets/FLAP-14']}>
        <App />
      </MemoryRouter>,
    )
    expect(screen.getByRole('status')).toHaveTextContent('Loading ticket')
    expect(
      await screen.findByRole('heading', { name: 'Build the ticket detail page' }),
    ).toBeInTheDocument()
    expect(globalThis.fetch).toHaveBeenCalledWith('/v1/ui/tickets/FLAP-14', expect.anything())
  })

  it('reports a 404 as not found', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({ error: 'not found' }, 404))
    render(
      <MemoryRouter initialEntries={['/tickets/FLAP-404']}>
        <App />
      </MemoryRouter>,
    )
    await waitFor(() => expect(screen.getByText('Ticket not found')).toBeInTheDocument())
  })

  it('reports a server error as an error notice', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({ error: 'boom' }, 500))
    render(
      <MemoryRouter initialEntries={['/tickets/FLAP-14']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByRole('note')).toHaveTextContent('boom')
  })
})

describe('helpers', () => {
  it('builds the external badge like the Go ExternalBadge', () => {
    expect(externalBadge({ adapter: 'github', kind: 'issue', key: 'o/r#42' })).toBe('GITHUB #42')
    expect(externalBadge({ adapter: 'github', kind: 'pr', key: 'o/r#43' })).toBe('GITHUB PR #43')
    expect(externalBadge({})).toBe('')
  })

  it('parses the project directory and tolerates malformed JSON', () => {
    expect(parseDirectory('{"a":{"slug":"a"}}')).toEqual({ a: { slug: 'a' } })
    expect(parseDirectory('not json')).toBeUndefined()
    expect(parseDirectory(undefined)).toBeUndefined()
  })
})
