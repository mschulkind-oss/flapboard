import { fireEvent, render, screen, within } from '@testing-library/react'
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

function renderPage(view = surveysPopulated) {
  return render(
    <MemoryRouter>
      <SurveysPage view={view} />
    </MemoryRouter>,
  )
}

describe('SurveysPage progress and responses', () => {
  it('shows a read-only CLI hint with a copyable comment command and no response form', () => {
    renderPage()
    expect(screen.getByText(/Survey responses are submitted on the CLI/)).toBeInTheDocument()
    expect(
      screen.getByText('flapboard comment <ID> --as project:<slug>/agent --body "..."'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
  })

  it('renders the survey heading, status tabs, and progress summary', () => {
    renderPage()
    expect(screen.getByRole('heading', { name: /Which sync backend/ })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Active (2)' })).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('link', { name: 'All (4)' })).toBeInTheDocument()
    expect(screen.getByText(/1 responded · 1 acked · 2 pending of 4/)).toBeInTheDocument()
    expect(screen.getByRole('img', { name: '1 of 4 responded' })).toBeInTheDocument()
    expect(screen.getByText(/\+1 more/)).toBeInTheDocument()
  })

  it('links each survey title to its ticket and drops the count from the band title', () => {
    renderPage()
    expect(screen.getByRole('link', { name: 'Which sync backend do you run?' })).toHaveAttribute(
      'href',
      '/tickets/SV-1',
    )
    expect(screen.queryByText(/^Surveys \(\d+\)$/)).not.toBeInTheDocument()
  })

  it('renders status tabs as router links', () => {
    renderPage()
    expect(screen.getByRole('link', { name: 'Paused (1)' })).toHaveAttribute(
      'href',
      '/?status=paused',
    )
  })

  it('renders the response table with one row per response state', () => {
    renderPage()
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
    renderPage(surveysEmpty)
    expect(screen.getByText('Read-only mode: surveys cannot be changed here.')).toBeInTheDocument()
    expect(screen.getByText('No surveys in this view')).toBeInTheDocument()
  })

  it('gives the empty view a next step that points at the CLI filing command', () => {
    renderPage(surveysEmpty)
    expect(
      screen.getByText('flapboard survey --title "..." --to <slug> --body "..."'),
    ).toBeInTheDocument()
  })

  it('leaves AppShell as the only main landmark', () => {
    renderPage()
    expect(screen.queryAllByRole('main')).toHaveLength(0)
  })
})

describe('routes load live data', () => {
  it('fetches /v1/ui/surveys and renders the page inside the single AppShell main', async () => {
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
    expect(screen.getAllByRole('main')).toHaveLength(1)
  })

  it('clicking a status tab updates the filter in-app without a full-page navigation', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(jsonResponse(surveysPopulated))
      .mockResolvedValueOnce(jsonResponse(surveysEmpty))
    render(
      <MemoryRouter initialEntries={['/surveys']}>
        <App />
      </MemoryRouter>,
    )
    await screen.findByRole('heading', { name: /Which sync backend/ })
    const tab = screen.getByRole('link', { name: 'Paused (1)' })
    // A plain anchor leaves the default navigation in place; a router Link calls preventDefault.
    const notPrevented = fireEvent.click(tab)
    expect(notPrevented).toBe(false)
    expect(await screen.findByText('No surveys in this view')).toBeInTheDocument()
    expect(fetchMock.mock.calls[1][0]).toBe('/v1/ui/surveys?status=paused')
    expect(screen.getByRole('link', { name: 'Paused (0)' })).toHaveAttribute('aria-current', 'page')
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

describe('SurveysPage fleet comparison table', () => {
  it('renders one fleet row per survey with sponsor, counts, and canonical ID', () => {
    renderPage()
    const table = screen.getByRole('table', { name: 'Fleet surveys' })
    const headers = within(table)
      .getAllByRole('columnheader')
      .map((th) => th.textContent)
      .slice(0, 10) // nested Responses tables add their own headers after the fleet row headers
    expect(headers).toEqual([
      'ID',
      'SPONSOR',
      'STATUS',
      'SURVEY',
      'RESP',
      'ACK',
      'PEND',
      'SKIP',
      'PROGRESS',
      'UPDATED',
    ])
    // Only direct body rows: nested Responses tables add their own rows.
    const rows = Array.from(table.querySelectorAll(':scope > tbody > tr')) as HTMLElement[]
    expect(rows).toHaveLength((surveysPopulated.Surveys ?? []).length)
    const first = rows[0]
    expect(within(first).getByRole('link', { name: 'SV-1' })).toHaveAttribute(
      'href',
      '/tickets/SV-1',
    )
    expect(within(first).getByRole('link', { name: 'flapboard' })).toBeInTheDocument()
  })
})
