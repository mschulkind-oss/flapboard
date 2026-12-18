import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { OutboxPage } from './OutboxPage'
import { outboxEmpty, outboxLocked, outboxPopulated } from './fixtures'

afterEach(() => {
  vi.restoreAllMocks()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('OutboxPage: unlocked and writable', () => {
  it('shows the six gate rows with explicit px column widths', () => {
    render(<OutboxPage view={outboxPopulated} />)
    const table = screen.getByRole('table', { name: 'Gate summary' })
    expect(within(table).getAllByRole('row')).toHaveLength(7)
    const cols = Array.from(table.querySelectorAll('col'))
    expect(cols.map((c) => c.style.width)).toEqual(['260px', '90px', '90px'])
  })

  it('enables gate actions and calls onAction with the gate path', () => {
    const onAction = vi.fn(() => Promise.resolve())
    render(<OutboxPage view={outboxPopulated} onAction={onAction} />)
    const admit = screen.getByRole('button', { name: 'Admit to Triage' })
    expect(admit).toBeEnabled()
    fireEvent.click(admit)
    expect(onAction).toHaveBeenCalledWith('/v1/ui/outbox/tickets/FB-20/admit')
  })

  it('Edit & Post sends the edited body and the close_issue field', async () => {
    const onAction = vi.fn(() => Promise.resolve())
    render(<OutboxPage view={outboxPopulated} onAction={onAction} />)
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
    render(<OutboxPage view={outboxPopulated} onAction={onAction} />)
    fireEvent.change(screen.getByRole('textbox', { name: 'Draft body for FB-12' }), {
      target: { value: '   ' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Edit & Post' }))
    expect(onAction).not.toHaveBeenCalled()
    expect(screen.getByText('Draft body cannot be empty.')).toBeInTheDocument()
  })

  it('shows Session & Safety with a copyable flapboard auth browser command', async () => {
    const writeText = vi.fn(() => Promise.resolve())
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    })
    render(<OutboxPage view={outboxPopulated} />)
    const safety = screen.getByRole('table', { name: 'Session and safety state' })
    expect(within(safety).getByText('Unlocked')).toBeInTheDocument()
    expect(within(safety).getByText('Writable')).toBeInTheDocument()
    fireEvent.click(within(safety).getByRole('button', { name: 'Copy' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('flapboard auth browser'))
  })
})

describe('OutboxPage: locked human auth', () => {
  it('keeps every action disabled even when onAction is present', () => {
    const onAction = vi.fn(() => Promise.resolve())
    render(<OutboxPage view={outboxLocked} onAction={onAction} />)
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
})

describe('OutboxPage: read-only session', () => {
  it('keeps every action disabled with onAction present and names read-only mode', () => {
    const onAction = vi.fn(() => Promise.resolve())
    render(<OutboxPage view={{ ...outboxPopulated, ReadOnly: true }} onAction={onAction} />)
    const safety = screen.getByRole('table', { name: 'Session and safety state' })
    expect(within(safety).getByText('Read-only')).toBeInTheDocument()
    expect(screen.getByText(/Read-only mode:/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Admit to Triage' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Edit & Post' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Admit to Triage' }))
    expect(onAction).not.toHaveBeenCalled()
  })
})

describe('OutboxPage: empty state', () => {
  it('shows empty notices for every gate', () => {
    render(<OutboxPage view={outboxEmpty} />)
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
