import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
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
  type ChangeListener = (event: { matches: boolean }) => void

  /** Stubs window.matchMedia for the light-scheme query; returns the listener set for live changes. */
  function stubMatchMedia(matches: boolean) {
    const listeners = new Set<ChangeListener>()
    const mql = {
      matches,
      media: '(prefers-color-scheme: light)',
      addEventListener: vi.fn((_: string, l: ChangeListener) => listeners.add(l)),
      removeEventListener: vi.fn((_: string, l: ChangeListener) => listeners.delete(l)),
    }
    window.matchMedia = vi.fn(() => mql) as unknown as typeof window.matchMedia
    return {
      mql,
      listeners,
      emit: (next: boolean) => {
        mql.matches = next
        listeners.forEach((l) => l({ matches: next }))
      },
    }
  }

  function shellOf(container: HTMLElement) {
    return container.querySelector('.ds-shell') as HTMLElement
  }

  afterEach(() => {
    delete (window as { matchMedia?: unknown }).matchMedia
  })

  it('defaults to auto and resolves dark when the OS prefers dark', () => {
    stubMatchMedia(false)
    const { container } = renderState(ready(shellActiveView))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'auto')
    expect(screen.getByTitle('Switch theme (Auto / Light / Dark)')).toHaveTextContent('AUTO')
  })

  it('resolves light in auto when the OS prefers light', () => {
    stubMatchMedia(true)
    const { container } = renderState(ready(shellActiveView))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'light')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'auto')
  })

  it('falls back to dark when matchMedia is absent', () => {
    const { container } = renderState(ready(shellActiveView))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'auto')
  })

  it('live-updates auto on OS change events and unsubscribes on unmount', () => {
    const media = stubMatchMedia(false)
    const { container, unmount } = renderState(ready(shellActiveView))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')
    expect(media.listeners.size).toBe(1)

    act(() => media.emit(true))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'light')
    act(() => media.emit(false))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')

    unmount()
    expect(media.mql.removeEventListener).toHaveBeenCalledTimes(1)
    expect(media.listeners.size).toBe(0)
  })

  it('ignores OS change events when the preference is explicit', () => {
    const media = stubMatchMedia(false)
    window.localStorage.setItem(THEME_STORAGE_KEY, 'dark')
    const { container } = renderState(ready(shellActiveView))
    act(() => media.emit(true))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'dark')
  })

  it('cycles auto -> light -> dark -> auto, persists both keys, and leaves the document root alone', () => {
    stubMatchMedia(false)
    const { container } = renderState(ready(shellActiveView))
    const toggle = screen.getByTitle('Switch theme (Auto / Light / Dark)')

    fireEvent.click(toggle)
    expect(toggle).toHaveTextContent('LIGHT')
    expect(shellOf(container)).toHaveAttribute('data-theme', 'light')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'light')
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('light')
    expect(window.localStorage.getItem('flapboard.theme')).toBe('light')

    fireEvent.click(toggle)
    expect(toggle).toHaveTextContent('DARK')
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'dark')
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('dark')
    expect(window.localStorage.getItem('flapboard.theme')).toBe('dark')

    fireEvent.click(toggle)
    expect(toggle).toHaveTextContent('AUTO')
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'auto')
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('auto')
    expect(window.localStorage.getItem('flapboard.theme')).toBe('auto')

    expect(document.documentElement).not.toHaveAttribute('data-theme')
    expect(document.documentElement).not.toHaveAttribute('data-theme-pref')
  })

  it('restores the persisted preference on the next mount', () => {
    window.localStorage.setItem(THEME_STORAGE_KEY, 'light')
    const { container } = renderState(ready(shellActiveView))
    expect(shellOf(container)).toHaveAttribute('data-theme', 'light')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'light')
  })

  it('falls back to the legacy flapboard.theme key when the current key is absent or invalid', () => {
    window.localStorage.setItem('flapboard.theme', 'light')
    const { container, unmount } = renderState(ready(shellActiveView))
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'light')
    expect(screen.getByTitle('Switch theme (Auto / Light / Dark)')).toHaveTextContent('LIGHT')
    unmount()

    window.localStorage.setItem(THEME_STORAGE_KEY, 'bogus')
    window.localStorage.setItem('flapboard.theme', 'dark')
    const second = renderState(ready(shellActiveView))
    expect(shellOf(second.container)).toHaveAttribute('data-theme-pref', 'dark')
  })

  it('applies an explicit initialTheme over the stored one without clobbering storage', () => {
    window.localStorage.setItem(THEME_STORAGE_KEY, 'light')
    window.localStorage.setItem('flapboard.theme', 'light')
    const { container } = render(
      <MemoryRouter>
        <TicketShell initialTheme="dark">
          <p>body</p>
        </TicketShell>
      </MemoryRouter>,
    )
    expect(shellOf(container)).toHaveAttribute('data-theme', 'dark')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'dark')
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('light')
    expect(window.localStorage.getItem('flapboard.theme')).toBe('light')
  })

  it('accepts auto as an initialTheme through TicketState', () => {
    stubMatchMedia(true)
    const { container } = renderState(ready(shellActiveView), { initialTheme: 'auto' })
    expect(shellOf(container)).toHaveAttribute('data-theme', 'light')
    expect(shellOf(container)).toHaveAttribute('data-theme-pref', 'auto')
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
    expect(screen.getByTitle('Switch theme (Auto / Light / Dark)')).toBeInTheDocument()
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
