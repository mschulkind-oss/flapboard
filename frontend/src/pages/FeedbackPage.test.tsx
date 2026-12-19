import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { FeedbackPage } from './FeedbackPage'
import { feedbackEmpty, feedbackLocked, feedbackReady } from './fixtures'

afterEach(() => {
  vi.restoreAllMocks()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('FeedbackPage delivery status', () => {
  it('shows ready delivery status and badges for a configured hub', () => {
    render(<FeedbackPage view={feedbackReady} />)
    const table = screen.getByRole('table', { name: 'Delivery status' })
    const rows = within(table).getAllByRole('row')
    expect(within(rows[1]).getByText('installed')).toBeInTheDocument()
    expect(within(rows[2]).getByText('authenticated')).toBeInTheDocument()
    expect(within(rows[3]).getByText('ready')).toBeInTheDocument()
    expect(within(rows[4]).getByText('mschulkind-oss/flapboard')).toBeInTheDocument()
    expect(within(rows[5]).getByText('flapboard-feedback')).toBeInTheDocument()
    expect(screen.getByText('ready', { selector: '.ds-badge' })).toHaveAttribute('data-tone', 'ok')
  })

  it('reports an unauthenticated, not-ready upstream in the table', () => {
    render(<FeedbackPage view={feedbackLocked} />)
    const table = screen.getByRole('table', { name: 'Delivery status' })
    expect(within(table).getByText('not authenticated')).toBeInTheDocument()
    expect(within(table).getByText('enabled, not ready')).toBeInTheDocument()
    expect(screen.getByText('not ready')).toBeInTheDocument()
  })

  it('shows no-data placeholders for an empty hub', () => {
    render(<FeedbackPage view={feedbackEmpty} />)
    const table = screen.getByRole('table', { name: 'Delivery status' })
    expect(within(table).getAllByText('no data').length).toBeGreaterThan(0)
    expect(within(table).getByText('not available')).toBeInTheDocument()
  })
})

describe('FeedbackPage composer', () => {
  it('disables the composer and submission in the locked/read-only state', () => {
    render(<FeedbackPage view={feedbackLocked} />)
    expect(screen.getByText('Read-only mode: feedback cannot be sent.')).toBeInTheDocument()
    expect(screen.getByLabelText('Title')).toBeDisabled()
    expect(screen.getByLabelText('Body')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Send feedback' })).toBeDisabled()
  })

  it('submits enabled composer fields and reports the delivery result', async () => {
    const onSubmit = vi.fn(() => Promise.resolve())
    render(<FeedbackPage view={feedbackReady} onSubmit={onSubmit} />)
    const submit = screen.getByRole('button', { name: 'Send feedback' })
    expect(submit).toBeDisabled()
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Dark mode' } })
    expect(submit).toBeEnabled()
    fireEvent.click(submit)
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({ title: 'Dark mode', body: '', kind: 'idea' }),
    )
    expect(await screen.findByText('Feedback sent upstream.')).toBeInTheDocument()
    expect(screen.getByLabelText('Title')).toHaveValue('')
    expect(screen.getByRole('table', { name: 'Delivery status' })).toBeInTheDocument()
  })

  it('shows the server message when submission fails', async () => {
    const onSubmit = vi.fn(() => Promise.reject(new Error('upstream refused')))
    render(<FeedbackPage view={feedbackReady} onSubmit={onSubmit} />)
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Dark mode' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send feedback' }))
    expect(await screen.findByText('upstream refused')).toBeInTheDocument()
    expect(screen.getByLabelText('Title')).toHaveValue('Dark mode')
  })
})

describe('routes load live data', () => {
  it('fetches /v1/ui/feedback and renders the delivery table', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(feedbackReady))
    render(
      <MemoryRouter initialEntries={['/feedback']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByRole('table', { name: 'Delivery status' })).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/feedback')
  })
})

describe('FeedbackPage self-feedback row', () => {
  it('shows enabled when self-feedback is allowed and disabled when it is not', () => {
    const { unmount } = render(<FeedbackPage view={feedbackReady} />)
    let table = screen.getByRole('table', { name: 'Delivery status' })
    expect(
      within(within(table).getByText('Self-feedback').closest('tr') as HTMLElement).getByText(
        'enabled',
      ),
    ).toBeInTheDocument()
    unmount()
    render(<FeedbackPage view={feedbackLocked} />)
    table = screen.getByRole('table', { name: 'Delivery status' })
    expect(
      within(within(table).getByText('Self-feedback').closest('tr') as HTMLElement).getByText(
        'disabled',
      ),
    ).toBeInTheDocument()
  })
})
