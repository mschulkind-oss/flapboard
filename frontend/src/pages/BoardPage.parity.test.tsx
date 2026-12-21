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
 * assertions. Every contract is a plain `it` that must pass against the SPA. Field-mutation
 * positive controls (`describe('field-mutation positive controls')`) render a populated fixture,
 * then mutate or clear one rich field and assert the rendered output changes, so a silent drop
 * of that field cannot pass.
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
  it('single-project filtered board: ID/STATE/DISPATCH headers, no Kind/Priority, no LINE, CLEARED, legend', async () => {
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
  })

  it('unfiltered all-lines board renders the LINE column and no middle-dot metadata in dispatch rows', async () => {
    renderAt('/')
    const table = await screen.findByRole('table', { name: 'Dispatch tickets' })
    expect(headers(table)).toContain('LINE')
    expect(table.textContent ?? '').not.toContain(' · ')
  })

  it('rows with severity render inline dispatch flags; plain rows render no empty flag container or reply pill', async () => {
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
  })

  it('rows with CommentCount > 0 render an inline reply count inside the DISPATCH cell', async () => {
    renderAt('/')
    await screen.findByText('Sparkline hover misaligned')
    const pill = document.querySelector('.reply-pill') as HTMLElement
    expect(pill).not.toBeNull()
    expect(pill).toHaveTextContent('3')
    expect(pill.closest('td')).toHaveClass('ds-dp-dispatch')
  })

  it('visible ID cell shows canonical Ticket.id while the link targets /tickets/<DisplayID>', async () => {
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
  })

  it('Solari departure display renders a view.TickerTickets ticket with Next and Pause controls', async () => {
    renderAt('/')
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    const ticker = document.querySelector('.solari-cells') as HTMLElement
    expect(ticker.getAttribute('aria-label') ?? '').toContain('ALPHA-1')
    expect(screen.getByRole('button', { name: /next/i })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /pause/i })).toBeInTheDocument()
  })

  it('Flow Health renders Waiting, In Transit, Friction, Cleared; Waiting on Other Lines chips target #outgoing', async () => {
    renderAt('/')
    const health = await screen.findByRole('table', { name: /Flow health/ })
    for (const state of ['Waiting', 'In Transit', 'Friction', 'Cleared']) {
      expect(within(health).getByRole('rowheader', { name: state })).toBeInTheDocument()
    }
    expect(screen.getByRole('link', { name: /beta/ })).toHaveAttribute(
      'href',
      '/?project=beta#outgoing',
    )
  })

  it('sidebar renders distinct incoming (↓) and outgoing (↑) counts when outgoing work is nonzero', async () => {
    renderAt('/', SIDEBAR_VIEW)
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    const nav = screen.getByRole('navigation', { name: 'primary' })
    const line = within(nav).getByRole('link', { name: /alpha/ })
    expect(line).toHaveTextContent(/↓\s*3/)
    expect(line).toHaveTextContent(/↑\s*2/)
  })
})

function renderWith(view: BoardView, path = '/') {
  cleanup()
  return renderAt(path, view)
}

function withRow(
  over: Parameters<typeof row>[1],
  t = ticket({ id: 'ALPHA-5', title: 'Rich row' }),
) {
  return { ...BOARD_VIEW, Tickets: [row(t, over)] } as BoardView
}

describe('Board Layer 1 semantic parity (rich BoardRow fields)', () => {
  it('Snippet renders beneath the title inside the DISPATCH cell', async () => {
    renderWith(withRow({ Snippet: 'Search hit: reconnect loop in SSE' }))
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    const snippet = document.querySelector('.ds-dp-snippet') as HTMLElement
    expect(snippet).toHaveTextContent('Search hit: reconnect loop in SSE')
    expect(snippet.closest('td')).toHaveClass('ds-dp-dispatch')
  })

  it('SurveyResponded/SurveyTotal render as survey progress inside .dispatch-flags', async () => {
    renderWith(withRow({ SurveyResponded: 1, SurveyTotal: 3 }))
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    const flags = document.querySelector('.dispatch-flags') as HTMLElement
    expect(flags).toHaveTextContent('SURVEY 1/3')
  })

  it('labels and topics render as metadata chips', async () => {
    renderWith(
      withRow(
        {},
        ticket({
          id: 'ALPHA-6',
          title: 'Tagged',
          labels: ['cross-line'],
          topics: ['api-contract'],
        }),
      ),
    )
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    expect(screen.getByRole('button', { name: 'Filter label: cross-line' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Filter topic: api-contract' })).toBeInTheDocument()
  })

  it('severity, ExternalShortRef, and ReporterDisplay render in their cells', async () => {
    renderWith(
      withRow(
        { ExternalShortRef: 'GH-42', ReporterDisplay: 'mschulkind' },
        ticket({ id: 'ALPHA-7', title: 'Flagged', severity: 'blocker' }),
      ),
    )
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    expect(document.querySelector('.ds-dp-severity')).toHaveTextContent('blocker')
    expect(document.querySelector('.ds-dp-external')).toHaveTextContent('GH-42')
    expect(document.querySelector('tbody .ds-dp-reporter')).toHaveTextContent('mschulkind')
  })

  it('non-normal priority renders; normal priority is omitted', async () => {
    renderWith(withRow({}, ticket({ id: 'ALPHA-8', title: 'Urgent one', priority: 'urgent' })))
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    expect(document.querySelector('.ds-dp-prio')).toHaveTextContent('urgent')
    cleanup()
    renderWith(withRow({}, ticket({ id: 'ALPHA-9', title: 'Normal one', priority: 'normal' })))
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    expect(document.querySelector('.ds-dp-prio')).toBeNull()
  })

  it('Flow Health shows In Transit and Friction values with proportional bar meters', async () => {
    renderAt('/')
    const health = await screen.findByRole('table', { name: /Flow health/ })
    const transit = within(health).getByRole('rowheader', { name: 'In Transit' }).closest('tr')!
    expect(transit).toHaveTextContent('2')
    expect(transit.querySelector('.bar-inline')).toHaveAttribute(
      'aria-label',
      expect.stringContaining('50%'),
    )
    const friction = within(health).getByRole('rowheader', { name: 'Friction' }).closest('tr')!
    expect(friction.querySelector('.bar-inline')).toHaveAttribute(
      'aria-label',
      expect.stringContaining('0%'),
    )
  })

  it('Waiting and Cleared rows each render a sparkline trend', async () => {
    renderAt('/')
    const health = await screen.findByRole('table', { name: /Flow health/ })
    for (const state of ['Waiting', 'Cleared']) {
      const tr = within(health).getByRole('rowheader', { name: state }).closest('tr')!
      expect(tr.querySelector('svg')).not.toBeNull()
    }
  })

  it('single-project outgoing view labels the outgoing band TARGET LINE', async () => {
    renderAt('/?project=alpha')
    const out = await screen.findByRole('table', { name: 'Outgoing dispatches' })
    expect(headers(out)).toContain('TARGET LINE')
  })

  it('clickable chip filter updates the /v1/ui/board query', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(BOARD_VIEW), { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    render(
      <SidebarProvider>
        <MemoryRouter initialEntries={['/']}>
          <Routes>
            <Route path="/" element={<BoardPage />} />
          </Routes>
        </MemoryRouter>
      </SidebarProvider>,
    )
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    screen.getAllByRole('button', { name: 'Filter kind: task' })[0]!.click()
    await vi.waitFor(() => {
      const urls = fetchMock.mock.calls.map((c) => String((c as unknown[])[0]))
      expect(urls.some((u) => u.includes('kind=task'))).toBe(true)
    })
  })

  it('Solari ticker Next moves selection, and an SSE refresh keeps the canonical ID', async () => {
    renderAt('/')
    await screen.findByRole('table', { name: 'Dispatch tickets' })
    screen.getByRole('button', { name: /next/i }).click()
    const label = () =>
      (document.querySelector('.solari-cells') as HTMLElement).getAttribute('aria-label') ?? ''
    await vi.waitFor(() => expect(label()).toContain('ALPHA-2'))
    FakeES.instances.at(0)?.onmessage?.({ data: '{}' } as MessageEvent)
    await vi.waitFor(() => expect(label()).toContain('ALPHA-2'))
  })
})

describe('Board field-mutation positive controls', () => {
  /** Renders the board and returns its dispatch-table text, so a mutated field changes the output. */
  async function dispatchText(
    over: Parameters<typeof row>[1],
    t = ticket({ id: 'ALPHA-5', title: 'Rich row' }),
  ) {
    renderWith(withRow(over, t))
    const table = await screen.findByRole('table', { name: 'Dispatch tickets' })
    return table.textContent ?? ''
  }

  it('dropping Snippet changes the rendered row', async () => {
    expect(await dispatchText({ Snippet: 'Rich snippet text' })).not.toBe(await dispatchText({}))
  })

  it('dropping survey progress changes the rendered row', async () => {
    expect(await dispatchText({ SurveyResponded: 2, SurveyTotal: 4 })).not.toBe(
      await dispatchText({}),
    )
  })

  it('dropping CommentCount changes the rendered row', async () => {
    expect(await dispatchText({ CommentCount: 2 })).not.toBe(await dispatchText({}))
  })

  it('dropping ExternalShortRef changes the rendered row', async () => {
    expect(await dispatchText({ ExternalShortRef: 'GH-9' })).not.toBe(await dispatchText({}))
  })

  it('dropping ReporterDisplay changes the rendered row', async () => {
    expect(await dispatchText({ ReporterDisplay: 'someone-else' })).not.toBe(await dispatchText({}))
  })

  it('dropping labels, topics, and severity changes the rendered row', async () => {
    const rich = ticket({
      id: 'ALPHA-5',
      title: 'Rich row',
      labels: ['l1'],
      topics: ['t1'],
      severity: 'major',
    })
    const plain = ticket({ id: 'ALPHA-5', title: 'Rich row' })
    expect(await dispatchText({}, rich)).not.toBe(await dispatchText({}, plain))
  })

  it('dropping a non-normal priority changes the rendered row', async () => {
    const urgent = ticket({ id: 'ALPHA-5', title: 'Rich row', priority: 'urgent' })
    expect(await dispatchText({}, urgent)).not.toBe(await dispatchText({}))
  })
})
