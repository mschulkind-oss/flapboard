import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { SurveysPage } from './SurveysPage'
import { surveysEmpty, surveysPopulated } from './fixtures'

afterEach(() => {
  vi.restoreAllMocks()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('SurveysPage progress and responses', () => {
  it('renders the survey heading, status tabs, and progress summary', () => {
    render(<SurveysPage view={surveysPopulated} />)
    expect(screen.getByRole('heading', { name: /Which sync backend/ })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Active (2)' })).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('link', { name: 'All (4)' })).toBeInTheDocument()
    expect(screen.getByText(/1 responded · 1 acked · 2 pending of 4/)).toBeInTheDocument()
    expect(screen.getByRole('img', { name: '1 of 4 responded' })).toBeInTheDocument()
    expect(screen.getByText(/\+1 more/)).toBeInTheDocument()
  })

  it('renders the response table with one row per response state', () => {
    render(<SurveysPage view={surveysPopulated} />)
    const table = screen.getByRole('table', { name: 'Responses for SV-1' })
    const rows = within(table).getAllByRole('row')
    expect(rows).toHaveLength(4)
    expect(within(rows[1]).getByText('responded')).toBeInTheDocument()
    expect(within(rows[1]).getByText('alpha')).toBeInTheDocument()
    expect(within(rows[2]).getByText('acked')).toBeInTheDocument()
    expect(within(rows[2]).getByText('beta')).toBeInTheDocument()
    expect(within(rows[3]).getByText('pending')).toBeInTheDocument()
    expect(within(rows[3]).getByText('gamma, delta')).toBeInTheDocument()
  })

  it('shows the read-only notice and empty state for an empty read-only view', () => {
    render(<SurveysPage view={surveysEmpty} />)
    expect(screen.getByText('Read-only mode: surveys cannot be changed here.')).toBeInTheDocument()
    expect(screen.getByText('No surveys in this view')).toBeInTheDocument()
  })
})

describe('routes load live data', () => {
  it('fetches /v1/ui/surveys and renders the page', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(jsonResponse(surveysPopulated))
    render(
      <MemoryRouter initialEntries={['/surveys']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByRole('heading', { name: /Which sync backend/ })).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/surveys')
  })

  it('passes the status query through to /v1/ui/surveys', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(surveysEmpty))
    render(
      <MemoryRouter initialEntries={['/surveys?status=paused']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByText('No surveys in this view')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/surveys?status=paused')
  })
})
