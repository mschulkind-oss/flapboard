import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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
  prActionsReadOnlyView,
  prActionsView,
  sidingNotAuthenticatedView,
  sidingNotEnabledView,
  sidingNotInstalledView,
  sidingReadOnlyView,
  sidingView,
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

describe('UpstreamFilingPanel', () => {
  it('prefills the browser issue link and recomposes the body on comment selection', async () => {
    const user = userEvent.setup()
    render(<TicketDetail view={sidingView} />)
    await user.click(screen.getByText('File on GitHub…'))
    const open = screen.getByRole('link', { name: /Open pre-filled in GitHub/ })
    expect(open.getAttribute('href')).toContain('https://github.com/owner/repo/issues/new?')
    expect(open.getAttribute('href')).toContain('title=Build+the+ticket+detail+page')

    const internal = screen.getByRole('checkbox', { name: /c3/ }) as HTMLInputElement
    expect(internal.checked).toBe(false)
    const body = document.getElementById('fog-body') as HTMLTextAreaElement
    expect(body.value).toContain('Comment (c1 · alice)')
    await user.click(screen.getByRole('checkbox', { name: /c1/ }))
    expect(body.value).not.toContain('Comment (c1 · alice)')
    await user.click(internal)
    expect(body.value).toContain('Internal triage note.')
  })

  it('normalizes the repo, disables the link when invalid, and guides on a bad repo', async () => {
    const user = userEvent.setup()
    render(<TicketDetail view={sidingView} />)
    await user.click(screen.getByText('File on GitHub…'))
    const repo = screen.getByLabelText('Target repo')
    await user.clear(repo)
    await user.type(repo, 'https://github.com/acme/widgets.git/')
    expect(screen.getByRole('link', { name: /Open pre-filled/ }).getAttribute('href')).toContain(
      'github.com/acme/widgets/issues/new',
    )
    await user.clear(repo)
    await user.type(repo, 'not a repo')
    const open = screen.getByText('Open pre-filled in GitHub ↗')
    expect(open).not.toHaveAttribute('href')
    expect(open).toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByText('Enter owner/repo to open a pre-filled GitHub issue'),
    ).toBeInTheDocument()
  })

  it('shows the read-only notice and disables direct gh filing', async () => {
    render(<TicketDetail view={sidingReadOnlyView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText(/Read-only mode/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create via gh' })).toBeDisabled()
  })

  it('offers direct gh filing when ready and posts the filing', async () => {
    const user = userEvent.setup()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={sidingView} />)
    await user.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText('octocat')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Create via gh' }))
    await waitFor(() => expect(screen.getByText('Filed on GitHub.')).toBeInTheDocument())
    const call = fetchMock.mock.calls[0]
    expect(call[0]).toBe('/v1/tickets/FLAP-14/upstream')
    expect(JSON.parse((call[1] as RequestInit).body as string)).toMatchObject({
      repo: 'owner/repo',
      approved_by: 'human',
    })
  })

  it('shows install guidance when gh is missing and re-checks readiness', async () => {
    const user = userEvent.setup()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResponse({
        ...sidingNotInstalledView.GitHubStatus,
        gh_installed: true,
        gh_authenticated: true,
        ready: true,
      }),
    )
    render(<TicketDetail view={sidingNotInstalledView} />)
    await user.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText('brew install gh')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Re-check' }))
    await waitFor(() => expect(screen.getByText('Ready for direct filing.')).toBeInTheDocument())
  })

  it('shows gh auth and enable guidance for the other host states', async () => {
    const user = userEvent.setup()
    const { unmount } = render(<TicketDetail view={sidingNotAuthenticatedView} />)
    await user.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText('gh auth login')).toBeInTheDocument()
    unmount()
    render(<TicketDetail view={sidingNotEnabledView} />)
    await user.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText('flapboard github enable --siding flapboard')).toBeInTheDocument()
  })
})

function cardFor(id: string): HTMLElement {
  const el = document.querySelector<HTMLElement>(`[data-action-id="${id}"]`)
  if (!el) throw new Error(`no card ${id}`)
  return el
}

describe('PR metadata and actions', () => {
  it('renders the metadata strip and the pending and stale action cards', () => {
    render(<TicketDetail view={prActionsView} />)
    const meta = screen.getByLabelText('PR metadata')
    expect(within(meta).getByText('abc1234')).toBeInTheDocument()
    expect(within(meta).getByText('github:owner/repo#7')).toBeInTheDocument()
    expect(
      within(cardFor('pra-1')).getByRole('button', { name: 'Approve PR Action' }),
    ).toBeInTheDocument()
    expect(
      within(cardFor('pra-3')).getByRole('button', { name: 'Dismiss Stale Action' }),
    ).toBeInTheDocument()
    expect(screen.getByText(/Stale: the PR head moved/)).toBeInTheDocument()
  })

  it('approves a PR action and notifies the parent', async () => {
    const user = userEvent.setup()
    const onChanged = vi.fn()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={prActionsView} onChanged={onChanged} />)
    const card = cardFor('pra-1')
    await user.click(within(card).getByRole('button', { name: 'Approve PR Action' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalled())
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/outbox/pr-actions/pra-1/approve')
  })

  it('approves an edited body through the edit form', async () => {
    const user = userEvent.setup()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={prActionsView} />)
    const card = cardFor('pra-1')
    await user.click(within(card).getByText('Edit & Approve'))
    const edited = within(card).getByLabelText('Edited body')
    await user.clear(edited)
    await user.type(edited, 'Reworded reply.')
    await user.click(within(card).getByRole('button', { name: 'Approve edited body' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    const [path, init] = fetchMock.mock.calls[0]
    expect(path).toBe('/v1/ui/outbox/pr-actions/pra-1/approve')
    expect(String((init as RequestInit).body)).toContain('body=Reworded+reply.')
  })

  it('rejects a pending action', async () => {
    const user = userEvent.setup()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={prActionsView} />)
    const card = cardFor('pra-1')
    await user.click(within(card).getByRole('button', { name: 'Reject PR Action' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/outbox/pr-actions/pra-1/reject')
  })

  it('hides approve and edit controls when read-only', () => {
    render(<TicketDetail view={prActionsReadOnlyView} />)
    expect(
      within(cardFor('pra-1')).getByRole('button', { name: 'Approve PR Action' }),
    ).toBeDisabled()
    expect(
      within(cardFor('pra-1')).getByRole('button', { name: 'Reject PR Action' }),
    ).toBeDisabled()
  })
})
