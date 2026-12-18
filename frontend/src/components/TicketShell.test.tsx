import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { THEME_STORAGE_KEY } from '../design-system'
import { TicketState, type TicketLoad } from '../pages/TicketPage'
import {
  activeView,
  shellActiveView,
  shellCollapsedView,
  shellReadOnlyView,
  shellUnavailableView,
  unverifiedSidebar,
} from '../pages/ticketFixtures'
import { TicketShell } from './TicketShell'

beforeEach(() => {
  window.localStorage.clear()
})

afterEach(() => {
  window.localStorage.clear()
})

function ready(view: typeof activeView): TicketLoad {
  return { state: 'ready', view }
}

function renderState(load: TicketLoad, extra: Partial<Parameters<typeof TicketState>[0]> = {}) {
  return render(
    <MemoryRouter>
      <TicketState id="FLAP-14" load={load} {...extra} />
    </MemoryRouter>,
  )
}

function station() {
  return screen.getByRole('navigation', { name: 'Station Lines' })
}

describe('TicketShell: topbar', () => {
  it('renders the brand, concourse breadcrumb, mode badges, and back link for a ready ticket', () => {
    const { container } = renderState(ready(shellActiveView))
    const topbar = container.querySelector('header.ticket-topbar') as HTMLElement
    expect(within(topbar).getByRole('link', { name: 'Flapboard' })).toHaveAttribute('href', '/')
    expect(within(topbar).getByRole('link', { name: 'concourse' })).toHaveAttribute('href', '/')
    expect(within(topbar).getByRole('link', { name: 'flapboard' })).toHaveAttribute(
      'href',
      '/?project=flapboard',
    )
    expect(topbar.querySelector('.ticket-crumbs strong')).toHaveTextContent('FLAP-14')
    expect(within(topbar).getByText('DEV')).toBeInTheDocument()
    expect(within(topbar).queryByText('READ-ONLY')).not.toBeInTheDocument()
    expect(within(topbar).getByRole('link', { name: '← flapboard' })).toHaveAttribute(
      'href',
      '/?project=flapboard',
    )
    expect(within(topbar).getByRole('link', { name: 'Send Feedback' })).toHaveAttribute(
      'href',
      '/feedback',
    )
  })

  it('shows READ-ONLY and the Docs: Vantage badge from the view', () => {
    renderState(ready(shellReadOnlyView))
    expect(screen.getByText('READ-ONLY')).toBeInTheDocument()
    expect(screen.getByText('Docs: Vantage')).toBeInTheDocument()
  })

  it('shows Docs: GitHub when Vantage is not active', () => {
    renderState(ready(shellActiveView))
    expect(screen.getByText('Docs: GitHub')).toHaveAttribute('title', 'Document link target')
  })
})

describe('TicketShell: human auth', () => {
  it('shows Certified Human without an unlock disclosure when the session is verified', () => {
    renderState(ready(shellActiveView))
    expect(screen.getByText('Certified Human')).toBeInTheDocument()
    expect(screen.queryByText('Allegedly a Bot (unverified)')).not.toBeInTheDocument()
  })

  it('discloses the unlock command with the origin when unverified', () => {
    const { container } = renderState(ready(shellReadOnlyView))
    expect(screen.queryByText('Certified Human')).not.toBeInTheDocument()
    const disclosure = container.querySelector('details.human-unverified') as HTMLDetailsElement
    expect(disclosure).not.toBeNull()
    expect(disclosure.open).toBe(false)
    expect(within(disclosure).getByText('Allegedly a Bot (unverified)')).toBeInTheDocument()
    expect(
      within(disclosure).getByText(
        `flapboard auth browser --url ${unverifiedSidebar.HumanAuthOrigin}`,
      ),
    ).toBeInTheDocument()
    expect(within(disclosure).getByRole('button', { name: 'Copy' })).toBeInTheDocument()
  })

  it('shows the bare unlock command when no origin is known', () => {
    renderState(
      ready({
        ...shellActiveView,
        Sidebar: { ...shellActiveView.Sidebar, HumanAuthenticated: false },
      }),
    )
    expect(screen.getByText('flapboard auth browser')).toBeInTheDocument()
  })

  it('treats a missing sidebar as unverified, not certified', () => {
    renderState({ state: 'loading' })
    expect(screen.getByText('Allegedly a Bot (unverified)')).toBeInTheDocument()
    expect(screen.queryByText('Certified Human')).not.toBeInTheDocument()
  })
})

describe('TicketShell: theme toggle', () => {
  it('toggles Dark/Light on the shell, persists the choice, and leaves the document root alone', () => {
    const { container } = renderState(ready(shellActiveView))
    const shell = container.querySelector('.ds-shell') as HTMLElement
    expect(shell).toHaveAttribute('data-theme', 'dark')
    const toggle = screen.getByRole('button', { name: 'Light theme' })
    expect(toggle).toHaveAttribute('aria-pressed', 'false')

    fireEvent.click(toggle)
    expect(shell).toHaveAttribute('data-theme', 'light')
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('light')
    expect(screen.getByRole('button', { name: 'Dark theme' })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
    expect(document.documentElement).not.toHaveAttribute('data-theme')
  })

  it('restores the persisted theme on the next mount', () => {
    window.localStorage.setItem(THEME_STORAGE_KEY, 'light')
    const { container } = renderState(ready(shellActiveView))
    expect(container.querySelector('.ds-shell')).toHaveAttribute('data-theme', 'light')
  })

  it('applies an explicit initialTheme over the stored one', () => {
    window.localStorage.setItem(THEME_STORAGE_KEY, 'light')
    const { container } = render(
      <MemoryRouter>
        <TicketShell initialTheme="dark">
          <p>body</p>
        </TicketShell>
      </MemoryRouter>,
    )
    expect(container.querySelector('.ds-shell')).toHaveAttribute('data-theme', 'dark')
  })
})

describe('TicketShell: Station Lines sidebar', () => {
  it('links the Concourse pages with their counts and the Inbox line when present', () => {
    renderState(ready(shellActiveView))
    const nav = station()
    expect(within(nav).getByRole('link', { name: /All Lines/ })).toHaveAttribute('href', '/')
    expect(within(nav).getByRole('link', { name: /All Lines/ })).toHaveTextContent('7 open')
    expect(within(nav).getByRole('link', { name: /Surveys/ })).toHaveTextContent('2 active')
    expect(within(nav).getByRole('link', { name: /Roadmap/ })).toHaveAttribute('href', '/roadmap')
    expect(within(nav).getByRole('link', { name: /Outbox/ })).toHaveTextContent('1 pending')
    expect(within(nav).getByRole('link', { name: /Sidings/ })).toHaveAttribute('href', '/sidings')
    expect(within(nav).getByRole('link', { name: /Inbox/ })).toHaveAttribute(
      'href',
      '/?project=inbox',
    )
  })

  it('omits the Inbox link when no inbox item is present', () => {
    renderState(ready(shellCollapsedView))
    expect(within(station()).queryByRole('link', { name: /Inbox/ })).not.toBeInTheDocument()
  })

  it('marks the ticket project active and shows incoming and outgoing counts', () => {
    renderState(ready(shellActiveView))
    const nav = station()
    const active = within(nav).getByRole('link', { name: /Flapboard/ })
    expect(active).toHaveAttribute('href', '/?project=flapboard')
    expect(active).toHaveAttribute('aria-current', 'page')
    expect(active).toHaveClass('active')
    expect(active).toHaveTextContent('↓4')
    expect(active).toHaveTextContent('↑1')
    expect(within(nav).getByRole('link', { name: /Beacon CLI/ })).not.toHaveAttribute(
      'aria-current',
    )
    expect(within(nav).getByText('Lines (3)')).toBeInTheDocument()
  })

  it('shows honest "no data" instead of zero when reads are unavailable', () => {
    renderState(ready(shellUnavailableView))
    const nav = station()
    expect(within(nav).getByRole('link', { name: /All Lines/ })).toHaveTextContent('no data')
    expect(within(nav).getByRole('link', { name: /Surveys/ })).toHaveTextContent('no data')
    expect(within(nav).getByRole('link', { name: /Outbox/ })).toHaveTextContent('no data')
    expect(within(nav).getByRole('link', { name: /Flapboard/ })).toHaveTextContent('↓no data')
    expect(within(nav).getByRole('link', { name: /Flapboard/ })).toHaveTextContent('↑no data')
    expect(within(nav).queryByText('0 open')).not.toBeInTheDocument()
  })

  it('collapses OtherProjects under "All lines (+N more)" and keeps them reachable', () => {
    const { container } = renderState(ready(shellCollapsedView))
    const nav = station()
    expect(within(nav).getByText('Lines (5)')).toBeInTheDocument()
    const details = container.querySelector('details.sidebar-all-lines') as HTMLDetailsElement
    expect(details).not.toBeNull()
    expect(details.open).toBe(false)
    expect(within(details).getByText('All lines (+2 more)')).toBeInTheDocument()
    expect(within(details).getByRole('link', { name: /Archive 2025/ })).toHaveAttribute(
      'href',
      '/?project=archive-2025',
    )
    // Top set renders outside the collapsed block.
    expect(within(nav).getByRole('link', { name: /Ops Tools/ })).toBeInTheDocument()
  })

  it('filters top and collapsed lines case-insensitively by name or slug', () => {
    renderState(ready(shellCollapsedView))
    const nav = station()
    const filter = within(nav).getByRole('searchbox', { name: 'Filter lines' })
    fireEvent.change(filter, { target: { value: 'ARCH' } })
    expect(within(nav).getByRole('link', { name: /Archive 2025/ })).toBeInTheDocument()
    expect(within(nav).queryByRole('link', { name: /Flapboard/ })).not.toBeInTheDocument()
    expect(within(nav).queryByRole('link', { name: /Ops Tools/ })).not.toBeInTheDocument()

    fireEvent.change(filter, { target: { value: 'ops-tools' } })
    expect(within(nav).getByRole('link', { name: /Ops Tools/ })).toBeInTheDocument()
    expect(within(nav).queryByRole('link', { name: /Archive 2025/ })).not.toBeInTheDocument()

    fireEvent.change(filter, { target: { value: 'zzz' } })
    expect(within(nav).getByText('No lines match.')).toBeInTheDocument()
  })

  it('auto-expands the collapsed lines while filtering', () => {
    const { container } = renderState(ready(shellCollapsedView))
    const details = container.querySelector('details.sidebar-all-lines') as HTMLDetailsElement
    fireEvent.change(within(station()).getByRole('searchbox', { name: 'Filter lines' }), {
      target: { value: 'playground' },
    })
    expect(details.open).toBe(true)
  })

  it('falls back to NAV_LINES with the line filter when the sidebar is absent', () => {
    renderState({ state: 'loading' })
    const nav = station()
    expect(within(nav).getByRole('link', { name: 'Concourse board' })).toHaveAttribute('href', '/')
    expect(within(nav).getByRole('link', { name: 'Feedback' })).toHaveAttribute('href', '/feedback')
    fireEvent.change(within(nav).getByRole('searchbox', { name: 'Filter lines' }), {
      target: { value: 'road' },
    })
    expect(within(nav).getByRole('link', { name: 'Roadmap' })).toBeInTheDocument()
    expect(within(nav).queryByRole('link', { name: 'Outbox' })).not.toBeInTheDocument()
  })
})

describe('TicketShell: route states', () => {
  const states: [string, TicketLoad][] = [
    ['ready', ready(activeView)],
    ['loading', { state: 'loading' }],
    ['missing', { state: 'missing' }],
    ['error', { state: 'error', message: 'HTTP 500' }],
  ]

  it.each(states)('renders exactly one main landmark and the shell in the %s state', (_, load) => {
    const { container } = renderState(load, { live: 'LIVE' })
    expect(container.querySelectorAll('main')).toHaveLength(1)
    expect(container.querySelector('main')).toHaveClass('ticket-page')
    expect(screen.getByRole('navigation', { name: 'Station Lines' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /theme/ })).toBeInTheDocument()
    // The live indicator is present once the ticket is known, never while loading.
    expect(screen.queryAllByRole('status', { name: 'Live connection' })).toHaveLength(
      load.state === 'loading' ? 0 : 1,
    )
  })

  it('shows the not-found and error copy inside the shell', () => {
    renderState({ state: 'missing' })
    expect(screen.getByText('Ticket not found')).toBeInTheDocument()
    renderState({ state: 'error', message: 'HTTP 500' })
    expect(screen.getByText(/Could not load this ticket/)).toBeInTheDocument()
  })

  it('renders the Live connection indicator once, in the topbar, when streaming', () => {
    const { container } = renderState(ready(activeView), { live: 'RECONNECTING' })
    const live = screen.getByRole('status', { name: 'Live connection' })
    expect(live).toHaveTextContent('RECONNECTING')
    expect(container.querySelector('header.ticket-topbar')).toContainElement(live)
  })
})
