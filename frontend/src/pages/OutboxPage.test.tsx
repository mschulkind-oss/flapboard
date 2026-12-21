import type { ReactElement } from 'react'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { OutboxPage } from './OutboxPage'
import type { JudgmentRequest, OutboxView } from './uiTypes'
import { outboxEmpty, outboxLocked, outboxPopulated } from './fixtures'

afterEach(() => {
  vi.restoreAllMocks()
})

function renderPage(ui: ReactElement) {
  return render(<MemoryRouter>{ui}</MemoryRouter>)
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

/** Returns true when `a` appears before `b` in document order. */
function precedes(a: Element, b: Element) {
  return Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)
}

describe('OutboxPage: unlocked and writable', () => {
  it('shows the six gate rows with explicit px column widths', () => {
    renderPage(<OutboxPage view={outboxPopulated} />)
    const table = screen.getByRole('table', { name: 'Gate summary' })
    expect(within(table).getAllByRole('row')).toHaveLength(8)
    const cols = Array.from(table.querySelectorAll('col'))
    expect(cols.map((c) => c.style.width)).toEqual(['260px', '90px', '90px'])
  })

  it('enables gate actions and calls onAction with the gate path', () => {
    const onAction = vi.fn(() => Promise.resolve())
    renderPage(<OutboxPage view={outboxPopulated} onAction={onAction} />)
    const admit = screen.getByRole('button', { name: 'Admit to Triage' })
    expect(admit).toBeEnabled()
    fireEvent.click(admit)
    expect(onAction).toHaveBeenCalledWith('/v1/ui/outbox/tickets/FB-20/admit')
  })

  it('Edit & Post sends the edited body and the close_issue field', async () => {
    const onAction = vi.fn(() => Promise.resolve())
    renderPage(<OutboxPage view={outboxPopulated} onAction={onAction} />)
    const draft = screen.getByRole('textbox', { name: 'Draft body for FB-12' })
    expect(draft).toHaveValue('Thanks — fixed in the next release.')
    fireEvent.change(draft, { target: { value: 'Shipped in 0.9.1.' } })
    const close = screen.getByRole('checkbox', { name: /Close GH-42 when posted/ })
    expect(close).toBeChecked()
    fireEvent.click(close)
    fireEvent.click(screen.getByRole('button', { name: 'Edit & Post' }))
    await waitFor(() =>
      expect(onAction).toHaveBeenCalledWith('/v1/ui/outbox/FB-12/c3/approve', {
        body: 'Shipped in 0.9.1.',
        close_issue_present: '1',
        close_issue: '0',
      }),
    )
  })

  it('refuses an empty Edit & Post draft without posting', () => {
    const onAction = vi.fn(() => Promise.resolve())
    renderPage(<OutboxPage view={outboxPopulated} onAction={onAction} />)
    fireEvent.change(screen.getByRole('textbox', { name: 'Draft body for FB-12' }), {
      target: { value: '   ' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Edit & Post' }))
    expect(onAction).not.toHaveBeenCalled()
    expect(screen.getByText('Draft body cannot be empty.')).toBeInTheDocument()
  })

  it('collapses Session & Safety to one strip when unlocked and writable', () => {
    renderPage(<OutboxPage view={outboxPopulated} />)
    expect(screen.queryByRole('table', { name: 'Session and safety state' })).toBeNull()
    const strip = screen.getByLabelText('Session and safety strip')
    expect(within(strip).getByText('Unlocked')).toBeInTheDocument()
    expect(within(strip).getByText('Writable')).toBeInTheDocument()
  })

  it('places pending gate bands above Session & Safety and the 6-Gate Summary', () => {
    const { container } = renderPage(<OutboxPage view={outboxPopulated} />)
    const pending = container.querySelector('#gate-1') as HTMLElement
    const strip = screen.getByLabelText('Session and safety strip')
    const summary = screen.getByRole('table', { name: 'Gate summary' })
    expect(precedes(pending, strip)).toBe(true)
    expect(precedes(pending, summary)).toBe(true)
  })

  it('collapses an empty gate to a single line with no list', () => {
    const { container } = renderPage(<OutboxPage view={outboxPopulated} />)
    const prGate = container.querySelector('#gate-pr') as HTMLElement
    expect(prGate).toHaveClass('outbox-gate-empty')
    expect(within(prGate).getByText('No PR actions waiting')).toBeInTheDocument()
    expect(prGate.querySelector('ul')).toBeNull()
  })

  it('links each pending DisplayID to its ticket and keeps the approve controls', () => {
    renderPage(<OutboxPage view={outboxPopulated} onAction={vi.fn(() => Promise.resolve())} />)
    expect(screen.getByRole('link', { name: 'FB-20' })).toHaveAttribute('href', '/tickets/FB-20')
    expect(screen.getByRole('link', { name: 'FB-31' })).toHaveAttribute('href', '/tickets/FB-31')
    expect(screen.getByRole('link', { name: 'FB-12' })).toHaveAttribute('href', '/tickets/FB-12')
    expect(screen.getByRole('button', { name: 'Admit to Triage' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Approve Build' })).toBeEnabled()
  })

  it('uses one reject label per gate and explains every populated reject/decline effect', () => {
    const allGates: OutboxView = {
      ...outboxPopulated,
      PRActions: [
        {
          ID: 'pr-1',
          Type: 'comment',
          Status: 'pending',
          Body: 'LGTM',
          Actor: 'project:flapboard/agent',
          Project: 'flapboard',
          TicketID: 'FB-50',
          DisplayID: 'FB-50',
          TicketTitle: 'PR action ticket',
          ExternalKey: 'org/repo#50',
          ExternalURL: 'https://github.com/org/repo/pull/50',
          Direction: 'outbound',
          HeadSHAShort: 'abc1234',
        },
      ],
      BridgeOutboxItems: [
        {
          Item: { id: 'br-1', bridge: 'peer-hub', direction: 'export', status: 'pending' },
          TicketCount: 2,
          LocalProjects: ['flapboard'],
        },
      ],
      PolicyProposals: [
        {
          Proposal: {
            id: 'prop-1',
            title: 'Allow peer read',
            proposed_by: 'project:tillr/agent',
            status: 'pending',
          },
          ChangesJSON: '{}',
        },
      ],
    }
    const { container } = renderPage(<OutboxPage view={allGates} />)

    const gatePR = container.querySelector('#gate-pr') as HTMLElement
    expect(within(gatePR).getByRole('button', { name: 'Reject' })).toBeInTheDocument()
    expect(
      within(gatePR).getByText('Reject cancels the staged PR action; nothing is sent to GitHub.'),
    ).toBeInTheDocument()

    const gate1 = container.querySelector('#gate-1') as HTMLElement
    expect(within(gate1).getByRole('button', { name: 'Decline' })).toBeInTheDocument()
    expect(
      within(gate1).getByText(
        'Decline marks the quarantined ticket declined without admitting it to triage.',
      ),
    ).toBeInTheDocument()

    const gate3 = container.querySelector('#gate-3') as HTMLElement
    expect(within(gate3).getByRole('button', { name: 'Decline' })).toBeInTheDocument()
    expect(
      within(gate3).getByText('Decline marks the ticket declined without authorizing build work.'),
    ).toBeInTheDocument()

    const gate5 = container.querySelector('#gate-5') as HTMLElement
    expect(within(gate5).getByRole('button', { name: 'Reject' })).toBeInTheDocument()
    expect(
      within(gate5).getByText('Reject converts the reply to an internal note; nothing is posted.'),
    ).toBeInTheDocument()

    const gateBridge = container.querySelector('#gate-bridge') as HTMLElement
    expect(within(gateBridge).getByRole('button', { name: 'Reject' })).toBeInTheDocument()
    expect(
      within(gateBridge).getByText('Reject discards the staged bridge payload; nothing is synced.'),
    ).toBeInTheDocument()

    const gatePolicy = container.querySelector('#gate-policy') as HTMLElement
    expect(within(gatePolicy).getByRole('button', { name: 'Reject' })).toBeInTheDocument()
    expect(
      within(gatePolicy).getByText('Reject closes the proposal without changing active policy.'),
    ).toBeInTheDocument()

    expect(screen.queryByRole('button', { name: /Convert to Internal/ })).toBeNull()
  })

  it('shows no reply reject explanation for a skip-only Gate 5/6 queue', () => {
    const build = outboxPopulated.BuildApprovalItems ?? []
    const skipOnly: OutboxView = {
      ...outboxEmpty,
      SkipOutboxItems: [
        {
          ...build[0],
          Ticket: { ...build[0].Ticket, id: 'FB-40', title: 'Skip this ticket' },
          DisplayID: 'FB-40',
        },
      ],
    }
    const { container } = renderPage(<OutboxPage view={skipOnly} onAction={vi.fn()} />)
    const gate5 = container.querySelector('#gate-5') as HTMLElement
    expect(within(gate5).getByRole('link', { name: 'FB-40' })).toHaveAttribute(
      'href',
      '/tickets/FB-40',
    )
    expect(within(gate5).getByRole('button', { name: 'Skip Outbox' })).toBeEnabled()
    expect(within(gate5).queryByText(/Reject converts the reply/)).toBeNull()
    expect(within(gate5).queryByRole('button', { name: 'Reject' })).toBeNull()
  })

  it('pairs the Session & Safety strip with the 6-Gate Summary and aligns pending rows', () => {
    const { container } = renderPage(<OutboxPage view={outboxPopulated} />)
    const pair = container.querySelector('.outbox-pair') as HTMLElement
    expect(pair).not.toBeNull()
    expect(within(pair).getByRole('table', { name: 'Gate summary' })).toBeInTheDocument()
    expect(within(pair).getByLabelText('Session and safety strip')).toBeInTheDocument()
    const row = screen.getByRole('button', { name: 'Admit to Triage' }).closest('li')
    expect(row).toHaveClass('outbox-row')
    expect(row?.querySelector('.outbox-row-target')).not.toBeNull()
    expect(row?.querySelector('.ds-actions')).not.toBeNull()
  })

  it('flags a stale pending PR action and offers only dismissal', () => {
    const view: OutboxView = {
      ...outboxPopulated,
      PRActions: [
        {
          ID: 'pra-stale',
          Type: 'reply',
          Status: 'pending',
          Body: '',
          Actor: 'bot',
          Project: 'flap',
          TicketID: 't-1',
          DisplayID: 'FLAP-1',
          TicketTitle: 'Stale head',
          ExternalKey: 'PR#9',
          ExternalURL: '',
          Direction: 'outbound',
          HeadSHAShort: 'abc1234',
          Stale: true,
          Pending: true,
        },
      ],
    }
    const { container } = renderPage(<OutboxPage view={view} />)
    const row = container.querySelector('li.outbox-row-stale') as HTMLElement
    expect(row).not.toBeNull()
    expect(within(row).getByRole('status')).toHaveTextContent(/re-propose against the current head/)
    expect(within(row).queryByRole('button', { name: 'Approve PR Action' })).toBeNull()
    expect(within(row).getByRole('button', { name: 'Dismiss Stale Action' })).toBeInTheDocument()
  })

  it('renders no nested main landmark', () => {
    const { container } = renderPage(<OutboxPage view={outboxPopulated} />)
    expect(container.querySelector('main')).toBeNull()
    expect(container.querySelector('.ds-page')).not.toBeNull()
  })
})

describe('OutboxPage: locked human auth', () => {
  it('keeps every action disabled even when onAction is present', () => {
    const onAction = vi.fn(() => Promise.resolve())
    renderPage(<OutboxPage view={outboxLocked} onAction={onAction} />)
    const safety = screen.getByRole('table', { name: 'Session and safety state' })
    expect(within(safety).getByText('Locked')).toBeInTheDocument()
    expect(within(safety).getByText('flapboard auth browser')).toBeInTheDocument()
    const buttons = screen.getAllByRole('button').filter((b) => b.textContent !== 'Copy')
    expect(buttons.length).toBeGreaterThan(0)
    for (const btn of buttons) {
      expect(btn).toBeDisabled()
    }
    expect(screen.getByRole('textbox', { name: 'Draft body for FB-12' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Admit to Triage' }))
    expect(onAction).not.toHaveBeenCalled()
  })

  it('puts the copyable auth command inside the locked Notice', async () => {
    const writeText = vi.fn(() => Promise.resolve())
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    renderPage(<OutboxPage view={outboxLocked} />)
    const notice = screen.getByText('Human approval locked:').parentElement as HTMLElement
    expect(within(notice).getByText('flapboard auth browser')).toBeInTheDocument()
    fireEvent.click(within(notice).getByRole('button', { name: 'Copy' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('flapboard auth browser'))
  })

  it('surfaces a local disabled reason on a pending row approve control', () => {
    renderPage(<OutboxPage view={outboxLocked} onAction={vi.fn()} />)
    const approve = screen.getByRole('button', { name: 'Admit to Triage' })
    const row = approve.closest('.ds-actions') as HTMLElement
    expect(within(row).getByText(/Locked: run flapboard auth browser/)).toBeInTheDocument()
    expect(approve).toHaveAttribute('title', expect.stringContaining('Locked:'))
  })

  it('places pending gate bands above Session & Safety and the 6-Gate Summary', () => {
    const { container } = renderPage(<OutboxPage view={outboxLocked} />)
    const pending = container.querySelector('#gate-1') as HTMLElement
    const safety = screen.getByRole('table', { name: 'Session and safety state' })
    const summary = screen.getByRole('table', { name: 'Gate summary' })
    expect(precedes(pending, safety)).toBe(true)
    expect(precedes(pending, summary)).toBe(true)
  })
})

describe('OutboxPage: read-only session', () => {
  it('keeps every action disabled with onAction present and names read-only mode', () => {
    const onAction = vi.fn(() => Promise.resolve())
    renderPage(<OutboxPage view={{ ...outboxPopulated, ReadOnly: true }} onAction={onAction} />)
    const safety = screen.getByRole('table', { name: 'Session and safety state' })
    expect(within(safety).getByText('Read-only')).toBeInTheDocument()
    expect(screen.getByText(/Read-only mode:/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Admit to Triage' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Edit & Post' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Admit to Triage' }))
    expect(onAction).not.toHaveBeenCalled()
  })

  it('gives the read-only reason locally on the approve control', () => {
    renderPage(<OutboxPage view={{ ...outboxPopulated, ReadOnly: true }} onAction={vi.fn()} />)
    const row = screen.getByRole('button', { name: 'Admit to Triage' }).closest('.ds-actions')
    expect(within(row as HTMLElement).getByText(/Read-only: the hub/)).toBeInTheDocument()
  })
})

describe('OutboxPage: empty state', () => {
  it('shows empty notices for every gate', () => {
    renderPage(<OutboxPage view={outboxEmpty} />)
    expect(screen.getByText('Nothing awaiting admit')).toBeInTheDocument()
    expect(screen.getByText('No outbound replies waiting')).toBeInTheDocument()
    expect(screen.getByText('No policy proposals')).toBeInTheDocument()
  })
})

describe('Outbox route', () => {
  it('loads live data from /v1/ui/outbox and renders the page', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(outboxPopulated))
    render(
      <MemoryRouter initialEntries={['/outbox']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByText(/Add dark mode toggle to sidings/)).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/outbox')
    expect(document.querySelector('main main')).toBeNull()
  })

  it('reports an unavailable outbox when the route fails', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResponse({ error: { message: 'store offline' } }, 503),
    )
    render(
      <MemoryRouter initialEntries={['/outbox']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByText('Outbox unavailable: store offline')).toBeInTheDocument()
  })
})

describe('OutboxPage: judgment requests', () => {
  const buildTicket = outboxPopulated.BuildApprovalItems?.[0]
  const buildRequest: JudgmentRequest = {
    id: 'JR-3',
    action: 'build',
    status: 'pending',
    requester: 'participant:worker',
    summary: 'Implement the dark mode toggle',
    recommendation: 'Approve after design review',
    requested_at: '2026-12-21T12:00:00Z',
  }
  const designRequest: JudgmentRequest = {
    ...buildRequest,
    id: 'JR-4',
    action: 'design',
    summary: 'Pick the sync backend shape',
  }

  it('attaches a pending build request to its Gate 3 card and posts judgment actions, not approve-build', async () => {
    const onAction = vi.fn(() => Promise.resolve())
    const view: OutboxView = {
      ...outboxPopulated,
      BuildApprovalItems: [{ ...buildTicket!, PendingBuildRequest: buildRequest }],
    }
    const { container } = renderPage(<OutboxPage view={view} onAction={onAction} />)
    const gate3 = container.querySelector('#gate-3') as HTMLElement
    expect(within(gate3).getByText('Implement the dark mode toggle')).toBeInTheDocument()
    expect(
      within(gate3).getByText(/Recommendation: Approve after design review/),
    ).toBeInTheDocument()
    fireEvent.click(within(gate3).getByRole('button', { name: 'Approve Build' }))
    await waitFor(() =>
      expect(onAction).toHaveBeenLastCalledWith(
        '/v1/ui/outbox/tickets/FB-31/judgment/JR-3/approve',
      ),
    )
    fireEvent.click(within(gate3).getByRole('button', { name: 'Defer' }))
    await waitFor(() =>
      expect(onAction).toHaveBeenLastCalledWith('/v1/ui/outbox/tickets/FB-31/judgment/JR-3/defer'),
    )
    fireEvent.click(within(gate3).getByRole('button', { name: 'Decline' }))
    await waitFor(() =>
      expect(onAction).toHaveBeenLastCalledWith(
        '/v1/ui/outbox/tickets/FB-31/judgment/JR-3/decline',
      ),
    )
    for (const call of onAction.mock.calls as unknown[][]) {
      expect(String(call[0])).not.toMatch(/approve-build/)
    }
  })

  it('renders standalone design requests with Approve Design and never approve-build', () => {
    const onAction = vi.fn(() => Promise.resolve())
    const view: OutboxView = {
      ...outboxEmpty,
      DesignJudgmentItems: [
        { Ticket: buildTicket!.Ticket, DisplayID: 'FB-31', Request: designRequest },
      ],
    }
    const { container } = renderPage(<OutboxPage view={view} onAction={onAction} />)
    const gateDesign = container.querySelector('#gate-design') as HTMLElement
    expect(within(gateDesign).getByText(/never grants build/i)).toBeInTheDocument()
    fireEvent.click(within(gateDesign).getByRole('button', { name: 'Approve Design' }))
    expect(onAction).toHaveBeenLastCalledWith('/v1/ui/outbox/tickets/FB-31/judgment/JR-4/approve')
    expect(
      (onAction.mock.calls as unknown[][]).every(
        (call) => !String(call[0]).includes('approve-build'),
      ),
    ).toBe(true)
  })

  it('disables judgment actions when locked', () => {
    const view: OutboxView = {
      ...outboxEmpty,
      HumanAuthenticated: false,
      DesignJudgmentItems: [
        { Ticket: buildTicket!.Ticket, DisplayID: 'FB-31', Request: designRequest },
      ],
    }
    const { container } = renderPage(<OutboxPage view={view} onAction={vi.fn()} />)
    const gateDesign = container.querySelector('#gate-design') as HTMLElement
    expect(within(gateDesign).getByRole('button', { name: 'Approve Design' })).toBeDisabled()
    expect(within(gateDesign).getByRole('button', { name: 'Defer' })).toBeDisabled()
  })
})
