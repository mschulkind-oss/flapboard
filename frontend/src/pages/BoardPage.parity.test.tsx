import '@testing-library/jest-dom/vitest'
import { cleanup, render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BoardPage from './BoardPage'
import { BOARD_VIEW, row, ticket } from './boardFixtures'
import type { BoardView } from '../api/types'
import { SidebarProvider } from '../design-system/SidebarContext'

/*
 * Recovered Concourse board parity contracts.
 *
 * Source: the deleted `TestBoardDenseLayoutAndDeletionPass` (b5846ed^:internal/web/embed_test.go,
 * lines 1591-1655) plus the docs/audits/web-ui-parity-recovery-audit.md §8 Layer 1 board
 * assertions. Each is `it.fails`: it must fail against the current SPA (the cutover regression
 * the audit describes), so `vitest run` stays green. When Delivery 2 satisfies a contract the
 * assertion passes, `it.fails` turns red, and the owner of that change must promote it to `it`.
 */

class FakeES {
  static instances: FakeES[] = []
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  constructor(public url: string) {
    FakeES.instances.push(this)
  }
  addEventListener() {}
  close() {}
}

const SIDEBAR_VIEW = {
  ...BOARD_VIEW,
  Sidebar: {
    TopProjects: [
      {
        Slug: 'alpha',
        DisplayName: 'alpha',
        OpenCount: 3,
        TotalCount: 4,
        OutgoingOpenCount: 2,
        OutgoingTotalCount: 2,
      },
    ],
  },
} as unknown as BoardView

function stubBoard(view: BoardView) {
  const fetchMock = vi.fn(async () => new Response(JSON.stringify(view), { status: 200 }))
  vi.stubGlobal('fetch', fetchMock)
}

function renderAt(path: string, view: BoardView = BOARD_VIEW) {
  stubBoard(view)
  return render(
    <SidebarProvider>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/" element={<BoardPage />} />
        </Routes>
      </MemoryRouter>
    </SidebarProvider>,
  )
}

function headers(table: HTMLElement): string[] {
  return within(table)
    .getAllByRole('columnheader')
    .map((h) => (h.textContent ?? '').trim())
}

beforeEach(() => {
  FakeES.instances = []
  vi.stubGlobal('EventSource', FakeES)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Concourse board parity contract (recovered TestBoardDenseLayoutAndDeletionPass)', () => {
  it.fails(
    'single-project filtered board: ID/STATE/DISPATCH headers, no Kind/Priority, no LINE, CLEARED, legend',
    async () => {
      renderAt('/?project=alpha')
      const table = await screen.findByRole('table', { name: 'Dispatch tickets' })
      const h = headers(table)
      expect(h).toEqual(expect.arrayContaining(['ID', 'STATE', 'DISPATCH']))
      expect(h).not.toContain('Kind')
      expect(h).not.toContain('Priority')
      expect(h).not.toContain('LINE')
      const cleared = screen.getByRole('table', { name: 'Recently cleared tickets' })
      expect(headers(cleared)).toContain('CLEARED')
      expect(document.querySelector('.table-legend')).not.toBeNull()
    },
  )

  it.fails(
    'unfiltered all-lines board renders the LINE column and no middle-dot metadata in dispatch rows',
    async () => {
      renderAt('/')
      const table = await screen.findByRole('table', { name: 'Dispatch tickets' })
      expect(headers(table)).toContain('LINE')
      expect(table.textContent ?? '').not.toContain(' · ')
    },
  )

  it.fails(
    'rows with severity render inline dispatch flags; plain rows render no empty flag container or reply pill',
    async () => {
      const severe = {
        ...BOARD_VIEW,
        Tickets: [row(ticket({ id: 'ALPHA-9', title: 'Severe crash', severity: 'major' }))],
      } as BoardView
      renderAt('/', severe)
      await screen.findByRole('table', { name: 'Dispatch tickets' })
      expect(document.querySelector('.dispatch-flags')).toHaveTextContent('major')

      const plain = {
        ...BOARD_VIEW,
        Tickets: [row(ticket({ id: 'ALPHA-10', title: 'Plain ticket' }))],
      } as BoardView
      cleanup()
      renderAt('/', plain)
      await screen.findAllByText('Plain ticket')
      expect(document.querySelector('.dispatch-flags')).toBeNull()
      expect(document.querySelector('.reply-pill')).toBeNull()
    },
  )

  it.fails(
    'rows with CommentCount > 0 render an inline reply count inside the DISPATCH cell',
    async () => {
      renderAt('/')
      await screen.findByText('Sparkline hover misaligned')
      const pill = screen.getByText('3 replies')
      expect(pill.closest('td')).not.toBeNull()
    },
  )

  it.fails(
    'visible ID cell shows canonical Ticket.id while the link targets /tickets/<DisplayID>',
    async () => {
      const slugged = {
        ...BOARD_VIEW,
        Tickets: [
          row(ticket({ id: 'ALPHA-1', title: 'Board refresh stalls after reconnect' }), {
            DisplayID: 'alpha-1-board-refresh-stalls-after-reconnect',
          }),
        ],
      } as BoardView
      renderAt('/', slugged)
      await screen.findByRole('table', { name: 'Dispatch tickets' })
      expect(screen.getByRole('cell', { name: 'ALPHA-1' })).toBeInTheDocument()
      const link = screen.getByRole('link', { name: 'Board refresh stalls after reconnect' })
      expect(link).toHaveAttribute('href', '/tickets/alpha-1-board-refresh-stalls-after-reconnect')
    },
  )

  it.fails(
    'Solari departure display renders a view.TickerTickets ticket with Next and Pause controls',
    async () => {
      renderAt('/')
      await screen.findByRole('table', { name: 'Dispatch tickets' })
      const ticker = document.querySelector('.ds-ticker') as HTMLElement
      expect(ticker.getAttribute('aria-label') ?? '').toContain('ALPHA-1')
      expect(screen.getByRole('button', { name: 'Next' })).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Pause' })).toBeInTheDocument()
    },
  )

  it.fails(
    'Flow Health renders Waiting, In Transit, Friction, Cleared; Waiting on Other Lines chips target #outgoing',
    async () => {
      renderAt('/')
      const health = await screen.findByRole('table', { name: /Flow health/ })
      for (const state of ['Waiting', 'In Transit', 'Friction', 'Cleared']) {
        expect(within(health).getByRole('rowheader', { name: state })).toBeInTheDocument()
      }
      expect(screen.getByRole('link', { name: /beta/ })).toHaveAttribute(
        'href',
        '/?project=beta#outgoing',
      )
    },
  )

  it.fails(
    'sidebar renders distinct incoming (↓) and outgoing (↑) counts when outgoing work is nonzero',
    async () => {
      renderAt('/', SIDEBAR_VIEW)
      await screen.findByRole('table', { name: 'Dispatch tickets' })
      const nav = screen.getByRole('navigation', { name: 'primary' })
      const line = within(nav).getByRole('link', { name: /alpha/ })
      expect(line).toHaveTextContent(/↓\s*3/)
      expect(line).toHaveTextContent(/↑\s*2/)
    },
  )
})
