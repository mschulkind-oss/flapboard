import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Link, MemoryRouter, Route, Routes, useNavigate } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { composeUpstreamBody } from '../components/upstreamFormat'
import TicketPage, {
  type TicketView,
  TicketDetail,
  TicketState,
  externalBadge,
  formatTicketTitle,
  parseDirectory,
} from './TicketPage'
import {
  activeView,
  populatedSidebar,
  actorCommentView,
  actorWatchersView,
  githubSyncedView,
  humanReporterView,
  localContextAuthorView,
  projectActorView,
  unknownProjectActorView,
  baseView,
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
    const rel = screen.getByRole('list', { name: 'Relationships' })
    expect(within(rel).getByText('From Survey')).toBeInTheDocument()
    expect(within(rel).getByText('Depends on')).toBeInTheDocument()
    expect(within(rel).getByText('Blocks')).toBeInTheDocument()
    expect(within(rel).getAllByRole('listitem').length).toBe(4)
    expect(rel.querySelectorAll('.inspector-rel-title[title]').length).toBe(4)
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

  it('shows the self-filed marker in the header only for self-filed request tickets', () => {
    const filed = {
      ...activeView,
      Ticket: {
        ...activeView.Ticket,
        request: {
          type: 'decision',
          requester: 'participant:rep',
          filed_at: '2026-12-01T10:00:00Z',
        },
        self_filed: true,
      },
    }
    const { unmount } = render(<TicketDetail view={filed} />)
    expect(screen.getByText('self-filed')).toHaveClass('needs-you-self')
    unmount()
    render(<TicketDetail view={activeView} />)
    expect(screen.queryByText('self-filed')).toBeNull()
  })

  it('copies the upstream sync snippet from the tip', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    render(<TicketDetail view={syncTipView} />)
    const note = screen.getByRole('note')
    fireEvent.click(within(note).getByRole('button', { name: 'Copy' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('sync: {github: {issues: true}}'))
  })

  it('shows trust and sensitivity in the header, keeps GitHub state in the rail', () => {
    const view = {
      ...sidingView,
      Ticket: { ...sidingView.Ticket, sensitivity: 'internal' },
    }
    const { container } = render(<TicketDetail view={view} />)
    const header = container.querySelector('.ticket-header') as HTMLElement
    expect(within(header).getByText(view.DisplayID)).toBeVisible()
    expect(within(header).getByText(view.Ticket.kind)).toHaveClass('ds-badge')
    expect(within(header).getByText(view.Ticket.status)).toHaveClass('ds-badge')
    expect(within(header).getByText('trust trusted')).toHaveClass('ds-badge')
    expect(within(header).getByText('sensitivity internal')).toHaveClass('ds-badge')
    expect(header).not.toHaveTextContent(/GitHub open/)
    const inspector = screen.getByRole('complementary', { name: 'Ticket info' })
    expect(within(inspector).getByText('trust trusted')).toHaveClass('ds-badge')
    expect(within(inspector).getByText('sensitivity internal')).toHaveClass('ds-badge')
    expect(within(inspector).getByText('provenance human')).toHaveClass('ds-badge')
    expect(within(inspector).getByText('GitHub open')).toHaveClass('ds-badge')
  })

  it('places Dependencies above Discussion', () => {
    render(<TicketDetail view={activeView} />)
    const deps = screen.getByRole('heading', { name: 'Dependencies' })
    const discussion = screen.getByRole('heading', { name: /^Discussion/ })
    expect(deps.compareDocumentPosition(discussion) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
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
    const watchers = Array.from(inspector.querySelectorAll('span.label')).map(
      (el) => el.textContent,
    )
    expect(watchers).toEqual(['alice', 'bob', 'carol', 'dave'])
  })
})

describe('Inspector actor parity', () => {
  function reporterDd(container: HTMLElement) {
    const dt = within(container).getByText('Reporter')
    return dt.nextElementSibling as HTMLElement
  }

  it('links a directory-known project reporter to its board with a hover card', () => {
    const { container } = render(<TicketDetail view={projectActorView} />)
    const dd = reporterDd(container)
    expect(dd).toHaveAttribute('title', 'project:flapboard/agent')
    const link = within(dd).getByRole('link', { name: 'flapboard' })
    expect(link).toHaveClass('inspector-actor', 'project-ref')
    expect(link).toHaveAttribute('href', '/?project=flapboard')
    expect(link).toHaveAttribute('data-project-slug', 'flapboard')
    expect(link).toHaveAttribute('data-actor', 'project:flapboard/agent')
    fireEvent.mouseEnter(link)
    expect(screen.getByTestId('project-card')).toHaveTextContent('Flapboard')
  })

  it('renders an unknown project reporter as a titled span with no link', () => {
    const { container } = render(<TicketDetail view={unknownProjectActorView} />)
    const dd = reporterDd(container)
    expect(within(dd).queryByRole('link')).toBeNull()
    const span = within(dd).getByText('ghost')
    expect(span.tagName).toBe('SPAN')
    expect(span).toHaveClass('inspector-actor')
    expect(span).toHaveAttribute('title', 'project:ghost/agent')
  })

  it('renders a human reporter as a titled span with no link', () => {
    const { container } = render(<TicketDetail view={humanReporterView} />)
    const dd = reporterDd(container)
    expect(within(dd).queryByRole('link')).toBeNull()
    expect(dd).toHaveAttribute('title', 'human:matt')
    expect(within(dd).getByText('human:matt')).toHaveAttribute('title', 'human:matt')
  })

  it('links a GitHub-synced author profile with target and attribution', () => {
    const { container } = render(<TicketDetail view={githubSyncedView} />)
    const dd = reporterDd(container)
    const link = within(dd).getByRole('link', { name: '@octocat' })
    expect(link).toHaveAttribute('href', 'https://github.com/octocat')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(link).toHaveClass('inspector-actor')
    expect(within(dd).getByText('(via GitHub sync)')).toHaveClass('muted')
    expect(dd).toHaveAttribute('title', 'github:bridge')
  })

  it('ignores context.author on non-GitHub tickets', () => {
    const { container } = render(<TicketDetail view={localContextAuthorView} />)
    const dd = reporterDd(container)
    expect(within(dd).queryByText('(via GitHub sync)')).toBeNull()
    expect(within(dd).queryByRole('link')).toBeNull()
    expect(within(dd).getByText('human:matt')).toBeInTheDocument()
  })

  it('shows honest absence for an empty reporter with an empty title', () => {
    const { container } = render(
      <TicketDetail view={{ ...baseView, Ticket: { ...baseView.Ticket, reporter: '' } }} />,
    )
    const dd = reporterDd(container)
    expect(dd).toHaveAttribute('title', '')
    expect(within(dd).queryByRole('link')).toBeNull()
    expect(dd.querySelector('.inspector-actor')).toBeNull()
  })

  it('renders directory-known watchers as project links and others as titled spans', () => {
    render(<TicketDetail view={actorWatchersView} />)
    const inspector = screen.getByRole('complementary', { name: 'Ticket info' })
    const link = within(inspector).getByRole('link', { name: 'flapboard' })
    expect(link).toHaveAttribute('data-actor', 'project:flapboard/agent')
    const ghost = within(inspector).getByText('ghost')
    expect(ghost.tagName).toBe('SPAN')
    expect(ghost).toHaveAttribute('title', 'project:ghost/agent')
    expect(within(inspector).getByText('human:matt')).toHaveAttribute('title', 'human:matt')
  })

  it('renders comment authors through the actor link', () => {
    const { container } = render(<TicketDetail view={actorCommentView} />)
    const authors = Array.from(container.querySelectorAll('.comment-author'))
    expect(authors).toHaveLength(2)
    const agent = authors[0] as HTMLElement
    expect(agent.tagName).toBe('A')
    expect(agent).toHaveAttribute('data-actor', 'project:flapboard/agent')
    expect(agent).toHaveTextContent('project:flapboard/agent')
    const human = authors[1] as HTMLElement
    expect(human.tagName).toBe('SPAN')
    expect(human).toHaveAttribute('title', 'human:matt')
    expect(human).toHaveTextContent('human:matt')
  })
})

describe('TicketState: route states', () => {
  it('shows loading', () => {
    render(
      <MemoryRouter>
        <TicketState id="FLAP-14" load={{ state: 'loading' }} />
      </MemoryRouter>,
    )
    expect(screen.getByRole('status')).toHaveTextContent('Loading ticket')
  })

  it('shows not-found for a missing or hidden ticket', () => {
    render(
      <MemoryRouter>
        <TicketState id="FLAP-404" load={{ state: 'missing' }} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Ticket not found')).toBeInTheDocument()
  })

  it('shows the error notice', () => {
    render(
      <MemoryRouter>
        <TicketState id="FLAP-14" load={{ state: 'error', message: 'HTTP 500' }} />
      </MemoryRouter>,
    )
    expect(screen.getByRole('note')).toHaveTextContent('HTTP 500')
  })
})

describe('TicketState: unified AppShell', () => {
  const ready = (view: TicketView, path = '/tickets/FLAP-14') =>
    render(
      <MemoryRouter initialEntries={[path]}>
        <TicketState id="FLAP-14" load={{ state: 'ready', view }} />
      </MemoryRouter>,
    )

  it('renders the ticket inside one AppShell main landmark with breadcrumbs', () => {
    const { container } = ready(activeView)
    expect(container.querySelectorAll('main')).toHaveLength(1)
    expect(container.querySelector('main')).toHaveClass('ds-main')
    const crumbs = screen.getByRole('navigation', { name: 'Breadcrumb' })
    expect(within(crumbs).getByText('FLAP-14')).toBeInTheDocument()
    expect(within(crumbs).getByRole('link', { name: 'concourse' })).toHaveAttribute('href', '/')
  })

  it('shows DEV and READ-ONLY station badges from the view', () => {
    ready({ ...activeView, DevMode: true, ReadOnly: true })
    expect(screen.getByText('DEV')).toBeInTheDocument()
    expect(screen.getByText('READ-ONLY')).toBeInTheDocument()
  })

  it('shows Certified Human without an unlock disclosure when verified', () => {
    ready({ ...activeView, Sidebar: { ...activeView.Sidebar, HumanAuthenticated: true } })
    expect(screen.getByText('Certified Human')).toBeInTheDocument()
    expect(screen.queryByText('Allegedly a Bot (unverified)')).not.toBeInTheDocument()
  })

  it('marks the ticket line current and shows live project counts from the sidebar', () => {
    ready({ ...activeView, Sidebar: populatedSidebar }, '/?project=flapboard')
    const line = screen.getByRole('link', { name: 'Flapboard' })
    expect(line).toHaveAttribute('aria-current', 'page')
    expect(line.parentElement).toHaveTextContent('4')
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
    render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    const open = screen.getByRole('link', { name: /Open pre-filled in GitHub/ })
    expect(open.getAttribute('href')).toContain('https://github.com/owner/repo/issues/new?')
    expect(open.getAttribute('href')).toContain('title=Build+the+ticket+detail+page')

    const internal = screen.getByRole('checkbox', { name: /c3/ }) as HTMLInputElement
    expect(internal.checked).toBe(false)
    const body = document.getElementById('fog-body') as HTMLTextAreaElement
    expect(body.value).toContain('Comment (c1 · alice)')
    fireEvent.click(screen.getByRole('checkbox', { name: /c1/ }))
    expect(body.value).not.toContain('Comment (c1 · alice)')
    fireEvent.click(internal)
    expect(body.value).toContain('Internal triage note.')
  })

  it('normalizes the repo, disables the link when invalid, and guides on a bad repo', async () => {
    render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    const repo = screen.getByLabelText('Target repo')
    fireEvent.change(repo, { target: { value: '' } })
    fireEvent.change(repo, { target: { value: 'https://github.com/acme/widgets.git/' } })
    expect(screen.getByRole('link', { name: /Open pre-filled/ }).getAttribute('href')).toContain(
      'github.com/acme/widgets/issues/new',
    )
    fireEvent.change(repo, { target: { value: '' } })
    fireEvent.change(repo, { target: { value: 'not a repo' } })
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
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText('octocat')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Create via gh' }))
    await waitFor(() => expect(screen.getByText('Filed on GitHub.')).toBeInTheDocument())
    const call = fetchMock.mock.calls[0]
    expect(call[0]).toBe('/v1/tickets/FLAP-14/upstream')
    expect(JSON.parse((call[1] as RequestInit).body as string)).toMatchObject({
      repo: 'owner/repo',
      approved_by: 'human',
    })
  })

  it('shows install guidance when gh is missing and re-checks readiness', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResponse({
        ...sidingNotInstalledView.GitHubStatus,
        gh_installed: true,
        gh_authenticated: true,
        ready: true,
      }),
    )
    render(<TicketDetail view={sidingNotInstalledView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText('brew install gh')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Re-check' }))
    await waitFor(() => expect(screen.getByText('Ready for direct filing.')).toBeInTheDocument())
  })

  it('shows gh auth and enable guidance for the other host states', async () => {
    const { unmount } = render(<TicketDetail view={sidingNotAuthenticatedView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    expect(screen.getByText('gh auth login')).toBeInTheDocument()
    unmount()
    render(<TicketDetail view={sidingNotEnabledView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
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
    const onChanged = vi.fn()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={prActionsView} onChanged={onChanged} />)
    const card = cardFor('pra-1')
    fireEvent.click(within(card).getByRole('button', { name: 'Approve PR Action' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalled())
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/outbox/pr-actions/pra-1/approve')
  })

  it('approves an edited body through the edit form', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={prActionsView} />)
    const card = cardFor('pra-1')
    fireEvent.click(within(card).getByText('Edit & Approve'))
    const edited = within(card).getByLabelText('Edited body')
    fireEvent.change(edited, { target: { value: '' } })
    fireEvent.change(edited, { target: { value: 'Reworded reply.' } })
    fireEvent.click(within(card).getByRole('button', { name: 'Approve edited body' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    const [path, init] = fetchMock.mock.calls[0]
    expect(path).toBe('/v1/ui/outbox/pr-actions/pra-1/approve')
    expect(String((init as RequestInit).body)).toContain('body=Reworded+reply.')
  })

  it('rejects a pending action', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={prActionsView} />)
    const card = cardFor('pra-1')
    fireEvent.click(within(card).getByRole('button', { name: 'Reject PR Action' }))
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

/** FakeEventSource records subscriptions so tests can drive named /v1/events frames. */
class FakeEventSource {
  static instances: FakeEventSource[] = []
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  closed = false
  private listeners = new Map<string, (ev: MessageEvent) => void>()
  constructor(public url: string) {
    FakeEventSource.instances.push(this)
  }
  addEventListener(type: string, fn: (ev: MessageEvent) => void) {
    this.listeners.set(type, fn)
  }
  close() {
    this.closed = true
  }
  open() {
    this.onopen?.(new Event('open'))
  }
  fail() {
    this.onerror?.(new Event('error'))
  }
  named(type: string, data: unknown) {
    this.listeners.get(type)?.(new MessageEvent(type, { data: JSON.stringify(data) }))
  }
}

/** routeFetch answers every /v1/ui/tickets request from a handler and records the calls. */
function routeFetch(handler: (url: string) => Promise<Response> | Response) {
  const fetchMock = vi.fn(async (url: string) => handler(url))
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function titled(title: string) {
  return { ...activeView, Ticket: { ...activeView.Ticket, title } }
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function sleep(ms: number) {
  return new Promise((r) => setTimeout(r, ms))
}

function renderTicket(path = '/tickets/FLAP-14') {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route
          path="/tickets/:id"
          element={
            <>
              <button type="button">Nav</button>
              <TicketPage />
            </>
          }
        />
      </Routes>
    </MemoryRouter>,
  )
}

describe('TicketPage live updates', () => {
  beforeEach(() => {
    FakeEventSource.instances = []
    vi.stubGlobal('EventSource', FakeEventSource)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('shows CONNECTING, then LIVE on open, and RECONNECTING after a drop', async () => {
    routeFetch(() => jsonResponse(activeView))
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    const status = screen.getByRole('status', { name: 'Live connection' })
    expect(status).toHaveTextContent('CONNECTING')
    act(() => FakeEventSource.instances[0].open())
    expect(status).toHaveTextContent('LIVE')
    act(() => FakeEventSource.instances[0].fail())
    expect(status).toHaveTextContent('RECONNECTING')
  })

  it('refreshes for an external actor ticket update without flashing the loading state', async () => {
    const pending = deferred<Response>()
    const fetchMock = routeFetch(() => {
      if (fetchMock.mock.calls.length === 1) return jsonResponse(activeView)
      return pending.promise
    })
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    act(() =>
      FakeEventSource.instances[0].named('ticket.updated', {
        type: 'ticket.updated',
        ticket_id: 'FLAP-14',
      }),
    )
    // While the refresh is in flight the loaded ticket stays on screen and no loading state shows.
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    expect(
      screen.getByRole('heading', { name: 'Build the ticket detail page' }),
    ).toBeInTheDocument()
    expect(screen.queryByText('Loading ticket…')).not.toBeInTheDocument()
    await act(async () => pending.resolve(jsonResponse(titled('Changed by another actor'))))
    expect(
      await screen.findByRole('heading', { name: 'Changed by another actor' }),
    ).toBeInTheDocument()
  })

  it('refreshes for comment, dependency, and resync events and ignores unrelated tickets', async () => {
    const fetchMock = routeFetch(() => jsonResponse(linkedView))
    const uiReads = () =>
      fetchMock.mock.calls.filter(
        (c) => String(c[0]).startsWith('/v1/ui/tickets/') && !String(c[0]).includes('/graph'),
      ).length
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    const es = FakeEventSource.instances[0]

    act(() => es.named('ticket.updated', { type: 'ticket.updated', ticket_id: 'FLAP-99' }))
    act(() => es.named('comment.created', { type: 'comment.created', ticket_id: 'FLAP-99' }))
    await sleep(300)
    expect(uiReads()).toBe(1)

    act(() => es.named('comment.created', { type: 'comment.created', ticket_id: 'FLAP-14' }))
    await waitFor(() => expect(uiReads()).toBe(2))

    // A dependency edge to the viewed ticket refreshes the graph's status.
    act(() =>
      es.named('ticket.dependency_resolved', {
        type: 'ticket.dependency_resolved',
        ticket_id: 'FLAP-3',
      }),
    )
    await waitFor(() => expect(uiReads()).toBe(3))

    act(() => es.named('resync_required', { epoch: 'e', head_seq: 3 }))
    await waitFor(() => expect(uiReads()).toBe(4))

    act(() => es.named('store.reindexed', { type: 'store.reindexed' }))
    await waitFor(() => expect(uiReads()).toBe(5))
  })

  it('keeps one tabbable graph stop when a live refresh drops the focused dependency', async () => {
    // Two flapboard dependencies and one docs blocker. Focus the later flapboard dependency; the
    // refresh removes it, so the focused stop disappears and a sibling must take the tab stop.
    const pair = [
      {
        id: 'FLAP-3',
        display_id: 'FLAP-3-api',
        project: 'flapboard',
        status: 'done',
        title: 'API',
      },
      { id: 'FLAP-5', display_id: 'FLAP-5-ui', project: 'flapboard', status: 'open', title: 'UI' },
    ]
    const initial = {
      ...linkedView,
      DependsOnRefs: pair,
      BlocksRefs: [
        { id: 'DOCS-2', display_id: 'DOCS-2-docs', project: 'docs', status: 'open', title: 'Docs' },
      ],
    }
    const fetchMock = routeFetch(() => jsonResponse(initial))
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    const dependency = screen.getByRole('button', { name: /Depends on FLAP-5-ui/ })
    dependency.focus()
    expect(document.activeElement).toBe(dependency)

    // The refreshed ticket no longer depends on FLAP-5.
    fetchMock.mockImplementation(async () => jsonResponse({ ...initial, DependsOnRefs: [pair[0]] }))
    act(() =>
      FakeEventSource.instances[0].named('ticket.updated', {
        type: 'ticket.updated',
        ticket_id: 'FLAP-14',
      }),
    )
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: /Depends on FLAP-5-ui/ })).toBeNull(),
    )

    const graph = screen.getByRole('group', { name: 'Dependencies by project' })
    const stops = Array.from(graph.querySelectorAll<HTMLElement>('[data-graph-stop]'))
    expect(stops.length).toBeGreaterThan(0)
    const tabbable = stops.filter((el) => el.tabIndex === 0)
    expect(tabbable).toHaveLength(1)
    expect(document.activeElement).toBe(tabbable[0])
  })

  it('reconciles on reconnect so changes made while disconnected appear', async () => {
    const fetchMock = routeFetch(() => jsonResponse(activeView))
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    act(() => FakeEventSource.instances[0].open())
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    act(() => FakeEventSource.instances[0].fail())
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(2), { timeout: 2000 })
    act(() => FakeEventSource.instances[1].open())
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3))
    expect(screen.getByRole('status', { name: 'Live connection' })).toHaveTextContent('LIVE')
  })

  it('keeps the view and offers a retryable stale banner when a background refresh fails', async () => {
    const fetchMock = routeFetch(() => {
      if (fetchMock.mock.calls.length === 1) return jsonResponse(activeView)
      if (fetchMock.mock.calls.length === 2) return jsonResponse({ error: 'boom' }, 500)
      return jsonResponse(titled('Recovered'))
    })
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    act(() => FakeEventSource.instances[0].named('resync_required', { epoch: 'e', head_seq: 1 }))
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('refresh failed: boom')
    expect(
      screen.getByRole('heading', { name: 'Build the ticket detail page' }),
    ).toBeInTheDocument()
    fireEvent.click(within(banner).getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('heading', { name: 'Recovered' })).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('transitions to not found when a background refresh returns 404', async () => {
    const fetchMock = routeFetch(() => {
      if (fetchMock.mock.calls.length === 1) return jsonResponse(activeView)
      return jsonResponse({ error: 'not found' }, 404)
    })
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    act(() => FakeEventSource.instances[0].named('ticket.updated', { ticket_id: 'FLAP-14' }))
    expect(await screen.findByText('Ticket not found')).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', { name: 'Build the ticket detail page' }),
    ).not.toBeInTheDocument()
  })

  it('coalesces a burst into one follow-up refresh that starts after the in-flight one settles', async () => {
    const pending = deferred<Response>()
    const fetchMock = routeFetch(() => {
      if (fetchMock.mock.calls.length === 1) return jsonResponse(activeView)
      return pending.promise
    })
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    const es = FakeEventSource.instances[0]
    act(() => {
      for (let i = 0; i < 5; i++) es.named('ticket.updated', { ticket_id: 'FLAP-14' })
    })
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    act(() => {
      for (let i = 0; i < 5; i++) es.named('comment.created', { ticket_id: 'FLAP-14' })
    })
    await sleep(400)
    // Single-flight: no second request while the first is pending.
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await act(async () => pending.resolve(jsonResponse(activeView)))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3))
    await sleep(300)
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('closes the stream and stops refreshing on unmount', async () => {
    const fetchMock = routeFetch(() => jsonResponse(activeView))
    const { unmount } = renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    const es = FakeEventSource.instances[0]
    unmount()
    expect(es.closed).toBe(true)
    act(() => es.named('ticket.updated', { ticket_id: 'FLAP-14' }))
    await sleep(300)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('closes the old stream and reloads cleanly when navigating to another :id', async () => {
    const fetchMock = routeFetch((url) =>
      url.endsWith('FLAP-20') ? jsonResponse(titled('Other ticket')) : jsonResponse(activeView),
    )
    function GoButton() {
      const navigate = useNavigate()
      return (
        <button type="button" onClick={() => navigate('/tickets/FLAP-20')}>
          Go to FLAP-20
        </button>
      )
    }
    render(
      <MemoryRouter initialEntries={['/tickets/FLAP-14']}>
        <Routes>
          <Route
            path="/tickets/:id"
            element={
              <>
                <GoButton />
                <TicketPage />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    )
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    fireEvent.click(screen.getByRole('button', { name: 'Go to FLAP-20' }))
    expect(await screen.findByRole('heading', { name: 'Other ticket' })).toBeInTheDocument()
    expect(FakeEventSource.instances[0].closed).toBe(true)
    expect(FakeEventSource.instances).toHaveLength(2)
    expect(fetchMock.mock.calls[1][0]).toBe('/v1/ui/tickets/FLAP-20')
  })
})

describe('TicketPage Go-view parity details', () => {
  const withRef = (ref: Record<string, unknown>) =>
    ({
      ...activeView,
      Ticket: { ...activeView.Ticket, external_ref: ref },
    }) as typeof activeView

  it('renders a URL-less external badge as a non-link span with the key as title', () => {
    const { container } = render(
      <TicketDetail view={withRef({ adapter: 'github', kind: 'issue', key: 'owner/repo#7' })} />,
    )
    const badge = container.querySelector('.external-badge') as HTMLElement
    expect(badge).not.toBeNull()
    expect(badge.tagName).toBe('SPAN')
    expect(badge).toHaveAttribute('title', 'owner/repo#7')
    expect(badge).toHaveTextContent('GITHUB #7')
  })

  it('renders a URL-backed external badge as an external link', () => {
    const { container } = render(
      <TicketDetail
        view={withRef({
          adapter: 'github',
          kind: 'issue',
          key: 'owner/repo#7',
          url: 'https://github.com/owner/repo/issues/7',
        })}
      />,
    )
    const badge = container.querySelector('.external-badge') as HTMLAnchorElement
    expect(badge.tagName).toBe('A')
    expect(badge).toHaveAttribute('href', 'https://github.com/owner/repo/issues/7')
    expect(badge).toHaveAttribute('target', '_blank')
  })

  it('shows the Outbox visibility note on GitHub-linked discussions only', () => {
    const { unmount } = render(
      <TicketDetail view={withRef({ adapter: 'github', kind: 'issue', key: 'owner/repo#7' })} />,
    )
    const note = screen.getByText(/Internal notes stay local; public replies wait in/)
    expect(note).toHaveTextContent('Internal notes stay local; public replies wait in Outbox.')
    expect(within(note).getByRole('link', { name: 'Outbox' })).toHaveAttribute('href', '/outbox')
    unmount()
    render(<TicketDetail view={activeView} />)
    expect(screen.queryByText(/Internal notes stay local/)).not.toBeInTheDocument()
  })

  it('exposes comment permalink anchors and resolved_by', () => {
    const view = {
      ...activeView,
      CommentCount: 1,
      CommentTree: [
        {
          Comment: {
            id: 'c4',
            author: 'alice',
            body: 'Looks good.',
            created_at: '2026-12-18T00:00:00Z',
            visibility: 'internal',
            resolved: true,
            resolved_by: 'bob',
          },
          Children: null,
          Depth: 0,
          IsAuthor: false,
          IsOwner: false,
        },
      ],
    } as unknown as typeof activeView
    const { container } = render(<TicketDetail view={view} />)
    const li = container.querySelector('#comment-c4') as HTMLElement
    expect(li).not.toBeNull()
    const anchor = within(li).getByRole('link', { name: 'c4' })
    expect(anchor).toHaveAttribute('href', '#comment-c4')
    expect(anchor).toHaveAttribute('id', 'c4')
    expect(within(li).getByText('resolved by bob')).toBeInTheDocument()
  })

  it('links PR action cards to their external item', () => {
    render(<TicketDetail view={prActionsView} />)
    const link = within(cardFor('pra-1')).getByRole('link', { name: /owner\/repo#7/ })
    expect(link).toHaveAttribute('href', 'https://github.com/owner/repo/pull/7')
  })

  it('notifies the parent after direct gh filing', async () => {
    const onChanged = vi.fn()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    render(<TicketDetail view={sidingView} onChanged={onChanged} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    fireEvent.click(screen.getByRole('button', { name: 'Create via gh' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
  })
})

describe('TicketPage browser title', () => {
  beforeEach(() => {
    FakeEventSource.instances = []
    vi.stubGlobal('EventSource', FakeEventSource)
    document.title = 'Flapboard'
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    document.title = 'Flapboard'
  })

  it('formats the title with the DEV, RO, and plain prefixes and DEV precedence', () => {
    const plain = { ...activeView, DevMode: false, ReadOnly: false }
    expect(formatTicketTitle(plain)).toBe(`FLAP-14: ${activeView.Ticket.title} · Flapboard`)
    expect(formatTicketTitle({ ...plain, ReadOnly: true })).toBe(
      `[RO] FLAP-14: ${activeView.Ticket.title} · Flapboard`,
    )
    expect(formatTicketTitle({ ...plain, DevMode: true })).toBe(
      `[DEV] FLAP-14: ${activeView.Ticket.title} · Flapboard`,
    )
    expect(formatTicketTitle({ ...plain, DevMode: true, ReadOnly: true })).toBe(
      `[DEV] FLAP-14: ${activeView.Ticket.title} · Flapboard`,
    )
  })

  it('sets document.title from the loaded ticket', async () => {
    routeFetch(() => jsonResponse(activeView))
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() =>
      expect(document.title).toBe(`FLAP-14: ${activeView.Ticket.title} · Flapboard`),
    )
  })

  it('uses the [RO] and [DEV] prefixes from the view', async () => {
    routeFetch(() => jsonResponse({ ...activeView, ReadOnly: true }))
    const first = renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(document.title).toMatch(/^\[RO\] FLAP-14: /))
    first.unmount()
    routeFetch(() => jsonResponse({ ...activeView, ReadOnly: true, DevMode: true }))
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(document.title).toMatch(/^\[DEV\] FLAP-14: /))
  })

  it('follows a live SSE title change', async () => {
    const fetchMock = routeFetch(() => {
      if (fetchMock.mock.calls.length === 1) return jsonResponse(activeView)
      return jsonResponse(titled('Retitled live'))
    })
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    act(() =>
      FakeEventSource.instances[0].named('ticket.updated', {
        type: 'ticket.updated',
        ticket_id: 'FLAP-14',
      }),
    )
    await waitFor(() => expect(document.title).toBe('FLAP-14: Retitled live · Flapboard'))
  })

  it('resets to Flapboard on not-found and on error', async () => {
    routeFetch(() => jsonResponse({ error: 'not found' }, 404))
    const missing = renderTicket('/tickets/FLAP-404')
    await screen.findByText('Ticket not found')
    expect(document.title).toBe('Flapboard')
    missing.unmount()

    routeFetch(() => jsonResponse({ error: 'boom' }, 500))
    renderTicket()
    await screen.findByRole('note')
    expect(document.title).toBe('Flapboard')
  })

  it('resets to Flapboard when the route unmounts', async () => {
    routeFetch(() => jsonResponse(activeView))
    const view = renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(document.title).not.toBe('Flapboard'))
    view.unmount()
    expect(document.title).toBe('Flapboard')
  })

  it('updates the title on in-app navigation to another :id', async () => {
    routeFetch((url) =>
      url.endsWith('FLAP-15')
        ? jsonResponse({ ...titled('Second ticket'), DisplayID: 'FLAP-15' })
        : jsonResponse(activeView),
    )
    function Nav() {
      const navigate = useNavigate()
      return (
        <button type="button" onClick={() => navigate('/tickets/FLAP-15')}>
          Go to 15
        </button>
      )
    }
    render(
      <MemoryRouter initialEntries={['/tickets/FLAP-14']}>
        <Routes>
          <Route
            path="/tickets/:id"
            element={
              <>
                <Nav />
                <TicketPage />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    )
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    fireEvent.click(screen.getByRole('button', { name: 'Go to 15' }))
    await waitFor(() => expect(document.title).toBe('FLAP-14: Second ticket · Flapboard'))
  })

  it('keeps TicketDetail pure and leaves the title alone', () => {
    document.title = 'Unchanged'
    render(<TicketDetail view={activeView} />)
    expect(document.title).toBe('Unchanged')
  })
})

describe('TicketPage relative timestamps and topic links', () => {
  it('renders Created and Updated as rel-time with exact UTC hover labels', () => {
    render(<TicketDetail view={activeView} />)
    const updated = screen.getByTitle('2026-12-18 09:30 UTC')
    expect(updated.tagName).toBe('TIME')
    expect(updated).toHaveClass('rel-time')
    expect(updated).toHaveAttribute('dateTime', '2026-12-18T09:30:00.000Z')
    expect(updated.textContent).not.toMatch(/T09:30/)
    const created = screen.getByTitle('2026-12-17 10:00 UTC')
    expect(created).toHaveClass('rel-time')
    expect(created).toHaveAttribute('dateTime', '2026-12-17T10:00:00.000Z')
  })

  it('links each topic chip to the board topic filter', () => {
    render(<TicketDetail view={activeView} />)
    const link = screen.getByRole('link', { name: '#board' })
    expect(link).toHaveAttribute('href', '/?topic=board')
    expect(link).toHaveClass('topic-chip')
  })
})

describe('SurveyScorecard project detail cards', () => {
  const directory = JSON.stringify({
    alpha: {
      slug: 'alpha',
      display_name: 'Alpha Platform',
      type: 'Concourse',
      description: 'Shared ingestion services.',
      repo: 'owner/alpha',
      topics: ['ingest', 'scheduling'],
      open_count: 4,
      total_count: 12,
      board_url: '/?project=alpha',
    },
    beta: {
      slug: 'beta',
      display_name: 'Beta Siding',
      type: 'Siding',
      open_count: 2,
      total_count: 5,
      board_url: '/?project=beta',
    },
    gamma: {
      slug: 'gamma',
      display_name: 'gamma',
      type: 'Concourse',
      open_count: 0,
      total_count: 1,
      board_url: '/?project=gamma',
    },
  })

  const withChips = (
    chips: { Project: string; CommentID: string }[],
    ProjectDirectoryJSON: string,
    status = { responded: ['alpha'], acked: ['beta'], pending: ['gamma'], skipped: [] },
  ) => ({
    ...surveyView,
    SurveyStatus: status,
    SurveyRespondedChips: chips,
    ProjectDirectoryJSON,
  })

  const chip = (slug: string) => {
    const el = document.querySelector<HTMLAnchorElement>(`a[data-project-slug="${slug}"]`)
    if (!el) throw new Error(`no chip for ${slug}`)
    return el
  }

  it('opens a Go-parity card on hover for responded, acked, and pending chips', () => {
    render(<TicketDetail view={surveyView} />)
    for (const slug of ['alpha', 'beta', 'gamma']) {
      const a = chip(slug)
      expect(a).not.toHaveAttribute('aria-describedby')
      fireEvent.mouseEnter(a)
      const card = screen.getByRole('tooltip')
      expect(card).toHaveClass('project-card')
      expect(a).toHaveAttribute('aria-describedby', card.id)
      fireEvent.mouseLeave(a)
      expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
      expect(a).not.toHaveAttribute('aria-describedby')
    }
  })

  it('opens the card on keyboard focus and closes on blur', () => {
    render(<TicketDetail view={surveyView} />)
    const a = chip('beta')
    fireEvent.focus(a)
    expect(screen.getByRole('tooltip')).toHaveTextContent('Beta Siding')
    expect(a).toHaveAttribute('aria-describedby')
    fireEvent.blur(a)
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
  })

  it('renders display name, @slug, type, description, counts, repo, and topics', () => {
    render(<TicketDetail view={surveyView} />)
    fireEvent.mouseEnter(chip('alpha'))
    const card = screen.getByRole('tooltip')
    expect(within(card).getByText('Alpha Platform')).toHaveClass('pc-name')
    expect(within(card).getByText('@alpha')).toHaveClass('pc-slug')
    expect(within(card).getByText('Concourse')).toHaveClass('pc-type')
    expect(within(card).getByText('Shared ingestion and scheduling services.')).toHaveClass(
      'pc-desc',
    )
    expect(within(card).getByText('4 open · 12 total')).toHaveClass('pc-counts')
    expect(within(card).getByText('owner/alpha')).toHaveClass('pc-repo')
    expect(within(card).getByText('ingest')).toHaveClass('pc-topic')
    expect(within(card).getByText('scheduling')).toHaveClass('pc-topic')
  })

  it('omits optional fields and falls back to slug when display_name is empty', () => {
    render(<TicketDetail view={surveyView} />)
    fireEvent.mouseEnter(chip('gamma'))
    const card = screen.getByRole('tooltip')
    expect(within(card).getByText('gamma', { selector: '.pc-name' })).toBeInTheDocument()
    expect(card.querySelector('.pc-desc')).toBeNull()
    expect(card.querySelector('.pc-repo')).toBeNull()
    expect(card.querySelector('.pc-topics')).toBeNull()
    expect(within(card).getByText('0 open · 1 total')).toBeInTheDocument()
  })

  it('dismisses on Escape for hovered and focused cards', () => {
    render(<TicketDetail view={surveyView} />)
    fireEvent.mouseEnter(chip('alpha'))
    expect(screen.getByRole('tooltip')).toBeInTheDocument()
    fireEvent.keyDown(chip('alpha'), { key: 'Escape' })
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()

    fireEvent.focus(chip('beta'))
    expect(screen.getByRole('tooltip')).toBeInTheDocument()
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
  })

  it('looks up slugs case-insensitively', () => {
    const view = withChips([], directory, {
      responded: [],
      acked: ['BETA'],
      pending: [],
      skipped: [],
    })
    render(<TicketDetail view={view} />)
    fireEvent.focus(chip('BETA'))
    expect(screen.getByRole('tooltip')).toHaveTextContent('Beta Siding')
  })

  it('renders no card for unknown slugs, prototype keys, or malformed directories', () => {
    const cases: [string, string][] = [
      ['unknown slug', directory],
      ['prototype key', directory],
      ['empty directory', ''],
      ['malformed JSON', '{not json'],
    ]
    for (const [label, json] of cases) {
      const slug =
        label === 'prototype key' ? 'constructor' : label === 'unknown slug' ? 'zeta' : 'alpha'
      const view = withChips([], json, { responded: [], acked: [slug], pending: [], skipped: [] })
      const { unmount } = render(<TicketDetail view={view} />)
      const a = chip(slug)
      expect(a).toHaveAttribute('href', `/?project=${slug}`)
      fireEvent.mouseEnter(a)
      fireEvent.focus(a)
      expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
      expect(a).not.toHaveAttribute('aria-describedby')
      unmount()
    }
  })

  it('sets a #CommentID jump link href and title on responded chips', () => {
    render(<TicketDetail view={surveyView} />)
    const a = chip('alpha')
    expect(a).toHaveAttribute('href', '#c2')
    expect(a).toHaveAttribute('title', "Jump to alpha's response (#c2)")
    expect(chip('beta')).not.toHaveAttribute('title')
  })
})

describe('UpstreamFilingPanel live refresh', () => {
  beforeEach(() => {
    FakeEventSource.instances = []
    vi.stubGlobal('EventSource', FakeEventSource)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  const newComment = {
    ID: 'c4',
    Author: 'dave',
    Visibility: 'public',
    Body: 'New note.',
    Selected: true,
  }

  function withView(over: Partial<typeof sidingView>): typeof sidingView {
    return { ...sidingView, ...over }
  }

  function titleInput() {
    return document.getElementById('fog-title') as HTMLInputElement
  }

  function bodyInput() {
    return document.getElementById('fog-body') as HTMLTextAreaElement
  }

  function issueLink() {
    return screen.getByRole('link', { name: /Open pre-filled in GitHub/ })
  }

  it('refreshes untouched title and body defaults on rerender', () => {
    const { rerender } = render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    rerender(
      <TicketDetail
        view={withView({ UpstreamTitle: 'Fresh title', UpstreamBody: 'Fresh body text.' })}
      />,
    )
    expect(titleInput().value).toBe('Fresh title')
    expect(bodyInput().value).toBe('Fresh body text.')
    expect(issueLink().getAttribute('href')).toContain('title=Fresh+title')
    expect(issueLink().getAttribute('href')).toContain('body=Fresh+body+text.')
  })

  it('adds a new comment option with its default selection and recomposes the body', () => {
    const { rerender } = render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    const view = withView({
      UpstreamComments: [...sidingView.UpstreamComments!, newComment],
      UpstreamBody: 'Ticket body.\n\n---\n\nComment (c4 · dave):\nNew note.',
    })
    rerender(<TicketDetail view={view} />)
    expect((screen.getByRole('checkbox', { name: /c4/ }) as HTMLInputElement).checked).toBe(true)
    expect(bodyInput().value).toContain('Comment (c4 · dave)')
  })

  it('updates the repo and GitHub readiness guidance on refresh', () => {
    const { rerender } = render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    rerender(
      <TicketDetail
        view={withView({
          SidingRepo: 'acme/widgets',
          CanReviewUpstream: false,
          GitHubStatus: sidingNotAuthenticatedView.GitHubStatus,
        })}
      />,
    )
    expect(issueLink().getAttribute('href')).toContain('github.com/acme/widgets/issues/new')
    expect(screen.getByText('gh auth login')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Create via gh' })).not.toBeInTheDocument()
  })

  it('keeps user-edited title, body, and repo while untouched fields update', () => {
    const { rerender } = render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    fireEvent.change(titleInput(), { target: { value: 'My title' } })
    fireEvent.change(bodyInput(), { target: { value: 'My body' } })
    fireEvent.change(screen.getByLabelText('Target repo'), { target: { value: 'me/mine' } })
    rerender(
      <TicketDetail
        view={withView({
          UpstreamTitle: 'Server title',
          UpstreamBody: 'Server body',
          SidingRepo: 'other/repo',
          UpstreamComments: [...sidingView.UpstreamComments!, newComment],
        })}
      />,
    )
    expect(titleInput().value).toBe('My title')
    expect(bodyInput().value).toBe('My body')
    expect(screen.getByLabelText('Target repo')).toHaveValue('me/mine')
    expect(issueLink().getAttribute('href')).toContain('github.com/me/mine/issues/new')
    expect(issueLink().getAttribute('href')).toContain('title=My+title')
  })

  it('recomposes an unedited body from the fresh ticket body after a comment toggle', () => {
    const { rerender } = render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    fireEvent.click(screen.getByRole('checkbox', { name: /c1/ }))
    rerender(
      <TicketDetail
        view={withView({
          Ticket: { ...sidingView.Ticket, body: 'Fresh ticket body.' },
          UpstreamComments: [
            { ...sidingView.UpstreamComments![0], Selected: true },
            sidingView.UpstreamComments![1],
            newComment,
          ],
        })}
      />,
    )
    // c1 stays off (user's toggle); c2 keeps its default; c4 is newly added and selected by default.
    expect(bodyInput().value).toBe(
      composeUpstreamBody('Fresh ticket body.', [
        { id: 'c2', author: 'bob', body: 'Also on macOS.' },
        { id: 'c4', author: 'dave', body: 'New note.' },
      ]),
    )
  })

  it('posts the refreshed values on direct filing', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    const { rerender } = render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    rerender(
      <TicketDetail
        view={withView({
          SidingRepo: 'acme/widgets',
          UpstreamTitle: 'Fresh title',
          UpstreamBody: 'Fresh body.',
        })}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Create via gh' }))
    await waitFor(() => expect(screen.getByText('Filed on GitHub.')).toBeInTheDocument())
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/tickets/FLAP-14/upstream')
    expect(JSON.parse((fetchMock.mock.calls[0][1] as RequestInit).body as string)).toMatchObject({
      repo: 'acme/widgets',
      title: 'Fresh title',
      body: 'Fresh body.',
      approved_by: 'human',
    })
  })

  it('keeps the disclosure open across a refresh', () => {
    const { rerender } = render(<TicketDetail view={sidingView} />)
    fireEvent.click(screen.getByText('File on GitHub…'))
    const details = document.getElementById('file-on-github') as HTMLDetailsElement
    expect(details.open).toBe(true)
    rerender(<TicketDetail view={withView({ UpstreamTitle: 'Again' })} />)
    expect(details.open).toBe(true)
    expect(document.getElementById('file-on-github')).toBe(details)
  })

  it('reflects a live ticket refresh in the untouched filing form and issue link', async () => {
    const fetchMock = routeFetch(() =>
      jsonResponse(
        fetchMock.mock.calls.length === 1
          ? sidingView
          : { ...sidingView, UpstreamTitle: 'Renamed over SSE' },
      ),
    )
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    fireEvent.click(screen.getByText('File on GitHub…'))
    const es = FakeEventSource.instances[0]
    act(() => es.named('ticket.updated', { type: 'ticket.updated', ticket_id: 'FLAP-14' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    await waitFor(() =>
      expect(document.getElementById('fog-title')).toHaveValue('Renamed over SSE'),
    )
    expect(
      screen.getByRole('link', { name: /Open pre-filled in GitHub/ }).getAttribute('href'),
    ).toContain('title=Renamed+over+SSE')
  })
})

/** In-memory BroadcastChannel bus so two ticket tabs in one test share a profile. */
class LoopbackChannel {
  static bus = new Map<string, Set<LoopbackChannel>>()
  onmessage: ((ev: MessageEvent) => void) | null = null
  constructor(public name: string) {
    if (!LoopbackChannel.bus.has(name)) LoopbackChannel.bus.set(name, new Set())
    LoopbackChannel.bus.get(name)!.add(this)
  }
  postMessage(data: unknown) {
    for (const other of LoopbackChannel.bus.get(this.name) ?? []) {
      if (other !== this) other.onmessage?.(new MessageEvent('message', { data }))
    }
  }
  close() {
    LoopbackChannel.bus.get(this.name)?.delete(this)
  }
}

describe('TicketPage shared /v1/events connection', () => {
  beforeEach(() => {
    FakeEventSource.instances = []
    LoopbackChannel.bus = new Map()
    localStorage.clear()
    vi.stubGlobal('EventSource', FakeEventSource)
    vi.stubGlobal('BroadcastChannel', LoopbackChannel)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('opens one EventSource for two ticket routes and mirrors LIVE to both', async () => {
    routeFetch(() => jsonResponse(activeView))
    const first = renderTicket('/tickets/FLAP-14')
    const second = renderTicket('/tickets/FLAP-14')
    await within(first.container).findByRole('heading', { name: 'Build the ticket detail page' })
    await within(second.container).findByRole('heading', { name: 'Build the ticket detail page' })
    expect(FakeEventSource.instances).toHaveLength(1)
    act(() => FakeEventSource.instances[0].open())
    expect(
      within(first.container).getByRole('status', { name: 'Live connection' }),
    ).toHaveTextContent('LIVE')
    expect(
      within(second.container).getByRole('status', { name: 'Live connection' }),
    ).toHaveTextContent('LIVE')
  })
})

describe('TicketPage fragment arrival', () => {
  let scrolled: string[]
  let originalScroll: typeof Element.prototype.scrollIntoView | undefined

  beforeEach(() => {
    FakeEventSource.instances = []
    vi.stubGlobal('EventSource', FakeEventSource)
    scrolled = []
    originalScroll = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
      scrolled.push(this.id)
    })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    if (originalScroll) Element.prototype.scrollIntoView = originalScroll
    else delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
  })

  function commentNode(id: string) {
    return {
      Comment: {
        id,
        author: 'alice',
        body: `Body ${id}`,
        created_at: '2026-12-18T00:00:00Z',
        visibility: 'internal',
        resolved: false,
      },
      Children: null,
      Depth: 0,
      IsAuthor: false,
      IsOwner: false,
    }
  }
  const commentView = {
    ...activeView,
    CommentCount: 2,
    CommentTree: [commentNode('c2'), commentNode('c4')],
  } as unknown as typeof activeView

  function renderAt(path: string, withLink = false) {
    return render(
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route
            path="/tickets/:id"
            element={
              <>
                <button type="button">Nav</button>
                {withLink && <Link to="#comment-c2">Jump to c2</Link>}
                <TicketPage />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    )
  }

  it('arrives at the comment from a fresh load with a delayed ticket response', async () => {
    const pending = deferred<Response>()
    routeFetch(() => pending.promise)
    renderAt('/tickets/FLAP-14#comment-c4')
    expect(screen.getByText('Loading ticket…')).toBeInTheDocument()
    expect(scrolled).toEqual([])
    await act(async () => pending.resolve(jsonResponse(commentView)))
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(scrolled).toEqual(['comment-c4']))
    expect(scrolled).toHaveLength(1)
  })

  it('handles the #<cid> short form and focuses the permalink anchor', async () => {
    routeFetch(() => jsonResponse(commentView))
    renderAt('/tickets/FLAP-14#c4')
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(scrolled).toEqual(['comment-c4']))
    expect(document.activeElement).toHaveAttribute('id', 'c4')
  })

  it('decodes a percent-encoded fragment', async () => {
    routeFetch(() => jsonResponse(commentView))
    renderAt('/tickets/FLAP-14#comment%2Dc4')
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(scrolled).toEqual(['comment-c4']))
  })

  it('treats an unknown or malformed fragment as a silent no-op', async () => {
    routeFetch(() => jsonResponse(commentView))
    renderAt('/tickets/FLAP-14#nope')
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await sleep(20)
    expect(scrolled).toEqual([])
    expect(document.activeElement).toBe(document.body)
  })

  it('does not throw on a malformed percent-encoding', async () => {
    routeFetch(() => jsonResponse(commentView))
    renderAt('/tickets/FLAP-14#%E0%A4%A')
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    expect(scrolled).toEqual([])
  })

  it('does not re-scroll or steal focus after a live refresh of the same ticket', async () => {
    const fetchMock = routeFetch(() => jsonResponse(commentView))
    renderAt('/tickets/FLAP-14#comment-c4')
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(scrolled).toEqual(['comment-c4']))
    const nav = screen.getByRole('button', { name: 'Nav' })
    nav.focus()
    act(() =>
      FakeEventSource.instances[0].named('comment.created', {
        type: 'comment.created',
        ticket_id: 'FLAP-14',
      }),
    )
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    await sleep(20)
    expect(scrolled).toEqual(['comment-c4'])
    expect(document.activeElement).toBe(nav)
  })

  it('arrives at a new fragment when the hash changes on the ready view', async () => {
    routeFetch(() => jsonResponse(commentView))
    renderAt('/tickets/FLAP-14#comment-c4', true)
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    await waitFor(() => expect(scrolled).toEqual(['comment-c4']))
    fireEvent.click(screen.getByRole('link', { name: 'Jump to c2' }))
    await waitFor(() => expect(scrolled).toEqual(['comment-c4', 'comment-c2']))
  })

  it('does not scroll on a 404 missing state', async () => {
    routeFetch(() => jsonResponse({ error: 'not found' }, 404))
    renderAt('/tickets/FLAP-404#comment-c4')
    await waitFor(() => expect(screen.getByText('Ticket not found')).toBeInTheDocument())
    await sleep(20)
    expect(scrolled).toEqual([])
  })
})

describe('TicketDetail Delivery 3a layout (§10.2)', () => {
  const longBody = Array.from(
    { length: 8 },
    (_, i) => `Paragraph ${i + 1}. ${'Lorem ipsum dolor sit amet, consectetur. '.repeat(8)}`,
  ).join('\n\n')

  function positions(container: HTMLElement) {
    const graph = screen.getByTestId('dependency-graph')
    const head = container.querySelector('.detail-head') as HTMLElement
    const body = container.querySelector('.detail-body') as HTMLElement
    return { graph, head, body }
  }

  it('renders dependencies in .ticket-main directly under the header, above PR panels and body', () => {
    const view: TicketView = {
      ...prActionsView,
      Ticket: { ...prActionsView.Ticket, body: longBody },
      DependsOnRefs: linkedView.DependsOnRefs,
      BlocksRefs: linkedView.BlocksRefs,
    }
    const { container } = render(<TicketDetail view={view} />)
    const { graph, head, body } = positions(container)
    expect(graph.closest('.ticket-main')).not.toBeNull()
    expect(graph.closest('.ticket-inspector')).toBeNull()
    expect(head.compareDocumentPosition(graph) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(graph.compareDocumentPosition(body) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const pr = container.querySelector(
      '.ticket-main .pr-actions, .ticket-main [data-testid="pr-actions"]',
    )
    if (pr) {
      expect(graph.compareDocumentPosition(pr) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    }
    expect(body).toHaveClass('detail-body')
    expect(body.querySelector('.markdown-body')).not.toBeNull()
  })

  it('places unavailable dependencies above the body too', () => {
    const view: TicketView = {
      ...baseView,
      Ticket: { ...baseView.Ticket, body: longBody },
      DependenciesUnavailable: true,
    }
    const { container } = render(<TicketDetail view={view} />)
    const { graph, body } = positions(container)
    expect(graph.compareDocumentPosition(body) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('keeps the body first when a ticket has no dependencies', () => {
    const view: TicketView = {
      ...baseView,
      Ticket: { ...baseView.Ticket, body: longBody },
      DependsOnRefs: [],
      BlocksRefs: [],
      DependenciesUnavailable: false,
    }
    const { container } = render(<TicketDetail view={view} />)
    const { graph, body } = positions(container)
    expect(body.compareDocumentPosition(graph) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('omits inapplicable optional inspector rows instead of rendering empty values', () => {
    const view: TicketView = {
      ...baseView,
      Ticket: {
        ...baseView.Ticket,
        trust: undefined,
        provenance: undefined,
        sensitivity: undefined,
        aliases: [],
        topics: [],
        labels: [],
        watchers: [],
        external_ref: null,
      },
    }
    render(<TicketDetail view={view} />)
    const inspector = screen.getByRole('complementary', { name: 'Ticket info' })
    for (const label of [
      'Trust',
      'Provenance',
      'Sensitivity',
      'Formerly',
      'Topics',
      'Labels',
      'Watchers',
      'External',
    ]) {
      expect(within(inspector).queryByText(label)).toBeNull()
    }
    for (const label of ['Project', 'Status', 'Kind', 'Priority', 'Created', 'Updated']) {
      expect(within(inspector).getByText(label)).toBeInTheDocument()
    }
  })

  it('keeps the UpstreamFilingPanel collapsed by default', () => {
    render(<TicketDetail view={sidingView} />)
    expect(screen.getByText('File on GitHub…')).toBeInTheDocument()
    expect(screen.getByText('File on GitHub…').closest('details')).not.toHaveAttribute('open')
  })
})

describe('ticket header mobile containment', () => {
  const css = readFileSync(join(__dirname, 'TicketPage.css'), 'utf8')
  const ruleFor = (selector: string) =>
    css.match(new RegExp(`(^|\\n)${selector.replace('.', '\\.')}\\s*\\{([^}]*)\\}`))?.[2] ?? ''

  it('wraps long slugs and header text inside the detail header', () => {
    for (const selector of ['.detail-head', '.detail-id-row', '.detail-slug']) {
      const rule = ruleFor(selector)
      expect(rule, selector).toMatch(/min-width:\s*0/)
      expect(rule, selector).toMatch(/max-width:\s*100%/)
      expect(rule, selector).toMatch(/overflow-wrap:\s*anywhere/)
    }
  })

  it('uses compact ticket page padding on mobile', () => {
    const mobile = css.slice(css.indexOf('@media (max-width: 860px)'))
    expect(mobile).toMatch(/\.ticket-page\s*\{\s*padding:\s*12px/)
  })
})

describe('TicketPage request panel', () => {
  /** A writable, human-authenticated request ticket of the given type. */
  function requestView(type: string, status = 'open'): TicketView {
    return {
      ...activeView,
      ReadOnly: false,
      Sidebar: populatedSidebar,
      Ticket: {
        ...activeView.Ticket,
        kind: 'question',
        status,
        request: { type, requester: 'participant:rep', filed_at: '2026-12-01T10:00:00Z' },
      } as TicketView['Ticket'],
    }
  }

  /** Serve the view for reads; writes succeed unless `write` answers otherwise. */
  function requestFetch(view: TicketView, write?: (url: string) => Response) {
    return vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method && init.method !== 'GET') {
        return write ? write(url) : jsonResponse({})
      }
      return jsonResponse(view)
    })
  }

  function writesTo(fetchMock: ReturnType<typeof vi.fn>, method: string, path: string) {
    return fetchMock.mock.calls.filter(
      (c) => c[0] === path && (c[1] as RequestInit | undefined)?.method === method,
    )
  }

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it.each([
    ['decision', ['Answer & Resolve'], ['Approve', 'Mark Done']],
    ['approval', ['Approve', 'Request Changes', 'Refuse'], ['Answer & Resolve', 'Mark Done']],
    ['action', ['Mark Done', "Won't Do"], ['Approve', 'Answer & Resolve']],
  ])('shows the %s action matrix and marks the primary action', async (type, present, absent) => {
    vi.stubGlobal('fetch', requestFetch(requestView(type)))
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    for (const label of present) {
      expect(screen.getByRole('button', { name: label })).toBeInTheDocument()
    }
    for (const label of absent) {
      expect(screen.queryByRole('button', { name: label })).toBeNull()
    }
  })

  it('records a decision answer through POST /responses with the one-click body', async () => {
    const fetchMock = requestFetch(requestView('decision'))
    vi.stubGlobal('fetch', fetchMock)
    renderTicket()
    fireEvent.click(await screen.findByRole('button', { name: 'Answer & Resolve' }))
    await waitFor(() =>
      expect(writesTo(fetchMock, 'POST', '/v1/tickets/FLAP-14/responses')).toHaveLength(1),
    )
    const init = writesTo(fetchMock, 'POST', '/v1/tickets/FLAP-14/responses')[0][1] as RequestInit
    expect(JSON.parse(String(init.body))).toEqual({
      body: 'Answered',
      outcome: 'answered',
      respondent: 'human',
    })
  })

  it('posts a plain comment without a response sidecar and keeps the ticket open', async () => {
    const fetchMock = requestFetch(requestView('approval'))
    vi.stubGlobal('fetch', fetchMock)
    renderTicket()
    const box = await screen.findByLabelText('Comment')
    fireEvent.change(box, { target: { value: 'need more detail' } })
    fireEvent.click(screen.getByRole('button', { name: 'Comment' }))
    await waitFor(() =>
      expect(writesTo(fetchMock, 'POST', '/v1/tickets/FLAP-14/comments')).toHaveLength(1),
    )
    const init = writesTo(fetchMock, 'POST', '/v1/tickets/FLAP-14/comments')[0][1] as RequestInit
    expect(JSON.parse(String(init.body))).toEqual({ body: 'need more detail' })
    expect(writesTo(fetchMock, 'POST', '/v1/tickets/FLAP-14/responses')).toHaveLength(0)
    // The ticket view is refreshed after the comment, and the box is cleared.
    await waitFor(() => expect(screen.getByLabelText('Comment')).toHaveValue(''))
  })

  it('shows an honest error and no success when a response write fails', async () => {
    vi.stubGlobal(
      'fetch',
      requestFetch(requestView('action'), () => jsonResponse({ error: 'ticket is locked' }, 409)),
    )
    renderTicket()
    fireEvent.click(await screen.findByRole('button', { name: 'Mark Done' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('ticket is locked')
  })

  it.each([
    ['read-only', { ReadOnly: true }],
    ['unauthenticated', { Sidebar: { ...populatedSidebar, HumanAuthenticated: false } }],
  ])('hides response controls on a %s view', async (_label, override) => {
    vi.stubGlobal('fetch', requestFetch({ ...requestView('decision'), ...override } as TicketView))
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    expect(
      screen.getByText('Responses need an authenticated, writable hub session.'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Answer & Resolve' })).toBeNull()
    expect(screen.queryByLabelText('Comment')).toBeNull()
  })

  it('reloads the ticket when ticket.response_recorded arrives on the live stream', async () => {
    FakeEventSource.instances = []
    vi.stubGlobal('EventSource', FakeEventSource)
    const fetchMock = requestFetch(requestView('decision'))
    vi.stubGlobal('fetch', fetchMock)
    renderTicket()
    await screen.findByRole('heading', { name: 'Build the ticket detail page' })
    const reads = () => fetchMock.mock.calls.length
    const before = reads()
    const es = FakeEventSource.instances[FakeEventSource.instances.length - 1]
    act(() => es.named('ticket.response_recorded', { type: 'ticket.response_recorded' }))
    await waitFor(() => expect(reads()).toBeGreaterThan(before))
  })
})
