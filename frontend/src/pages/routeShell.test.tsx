import { render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { BOARD_VIEW, SIDINGS_VIEW } from './boardFixtures'
import { feedbackReady, outboxPopulated, roadmapPopulated, surveysPopulated } from './fixtures'
import { activeView } from './ticketFixtures'
import type { SidebarData } from './uiTypes'

/** One live sidebar shared by every route: the counts the AppShell must render on each page. */
const liveSidebar: SidebarData = {
  AllOpenCount: 5,
  AllTotalCount: 9,
  ActiveSurveyCount: 2,
  OutboxCount: 7,
  OpenUnavailable: false,
  OutboxUnavailable: false,
  ActiveSurveyUnavailable: false,
  AdoptedProjects: [
    {
      Slug: 'alpha',
      DisplayName: 'Alpha',
      OpenCount: 3,
      TotalCount: 9,
      OutgoingOpenCount: 0,
    },
  ],
  TopProjects: [
    {
      Slug: 'alpha',
      DisplayName: 'Alpha',
      OpenCount: 3,
      TotalCount: 9,
      OutgoingOpenCount: 0,
    },
  ],
  OtherProjects: [],
}

/** Each route's view model, carrying the live sidebar exactly as the server serves it. */
const views: Record<string, unknown> = {
  '/v1/ui/board': { ...BOARD_VIEW, Sidebar: liveSidebar },
  '/v1/ui/sidings': { ...SIDINGS_VIEW, Sidebar: liveSidebar },
  '/v1/ui/surveys': { ...surveysPopulated, Sidebar: liveSidebar },
  '/v1/ui/outbox': { ...outboxPopulated, Sidebar: liveSidebar },
  '/v1/ui/roadmap': { ...roadmapPopulated, Sidebar: liveSidebar },
  '/v1/ui/feedback': { ...feedbackReady, Sidebar: liveSidebar },
  '/v1/ui/tickets/': { ...activeView, Sidebar: liveSidebar },
}

function viewFor(url: string): unknown {
  const key = Object.keys(views).find((k) => url.startsWith(k))
  return key ? views[key] : {}
}

/** Routes and the sidebar destination each one marks current (tickets name no fixed line). */
const routes: { path: string; current: string | null }[] = [
  { path: '/', current: 'Concourse board' },
  { path: '/tickets/FLAP-14', current: null },
  { path: '/sidings', current: 'Sidings' },
  { path: '/surveys', current: 'Surveys' },
  { path: '/outbox', current: 'Outbox' },
  { path: '/roadmap', current: 'Roadmap' },
  { path: '/feedback', current: 'Feedback' },
]

describe('every route renders inside the unified AppShell', () => {
  beforeEach(() => {
    window.localStorage.clear()
    vi.stubGlobal(
      'EventSource',
      class {
        close() {}
        addEventListener() {}
      },
    )
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string) => new Response(JSON.stringify(viewFor(url)), { status: 200 })),
    )
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  for (const { path, current } of routes) {
    it(`${path}: one main landmark, live counts, and the current destination`, async () => {
      const { container } = render(
        <MemoryRouter initialEntries={[path]}>
          <App />
        </MemoryRouter>,
      )
      expect(container.querySelectorAll('main')).toHaveLength(1)
      expect(container.querySelector('main')).toHaveClass('ds-main')

      const nav = screen.getByRole('navigation', { name: 'primary' })
      // The live Outbox and Surveys badges come from the route's published sidebar.
      await waitFor(() =>
        expect(within(nav).getByRole('link', { name: 'Outbox' }).parentElement).toHaveTextContent(
          '7',
        ),
      )
      expect(within(nav).getByRole('link', { name: 'Surveys' }).parentElement).toHaveTextContent(
        '2',
      )
      expect(within(nav).getByRole('link', { name: 'Alpha' }).parentElement).toHaveTextContent(
        '3/9',
      )
      await waitFor(() => expect(container.querySelector('main .ds-page')).not.toBeNull())

      const marked = within(nav)
        .queryAllByRole('link')
        .filter((l) => l.getAttribute('aria-current') === 'page')
      if (current === null) {
        expect(marked).toHaveLength(0)
      } else {
        expect(marked.map((l) => l.textContent?.trim())).toEqual([expect.stringContaining(current)])
      }
    })
  }
})
