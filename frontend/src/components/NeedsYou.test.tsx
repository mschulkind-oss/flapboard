import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { NEEDS_YOU_ROWS } from '../pages/needsYouFixtures'
import type { BoardRow } from '../api/types'
import { NeedsYouStrip } from './NeedsYou'

function renderStrip(props: Partial<Parameters<typeof NeedsYouStrip>[0]> = {}) {
  return render(
    <MemoryRouter>
      <NeedsYouStrip rows={NEEDS_YOU_ROWS as BoardRow[]} {...props} />
    </MemoryRouter>,
  )
}

function okResponse(): Response {
  return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('NeedsYouStrip', () => {
  it('shows an empty message for an empty queue and an alert when unavailable', () => {
    const { unmount } = renderStrip({ rows: [] })
    expect(screen.getByText('Nothing needs you right now.')).toBeInTheDocument()
    unmount()
    renderStrip({ rows: [], unavailable: true })
    expect(screen.getByRole('alert')).toHaveTextContent('unavailable')
  })

  it('renders rows in the given queue order with the calm self-filed marker', () => {
    renderStrip()
    const rows = screen.getAllByTestId('needs-you-row')
    expect(rows).toHaveLength(NEEDS_YOU_ROWS.length)
    expect(within(rows[0]).getByText('self-filed')).toBeInTheDocument()
    expect(within(rows[1]).queryByText('self-filed')).toBeNull()
    expect(within(rows[0]).getByText('decision')).toBeInTheDocument()
    expect(within(rows[1]).getByText('approval')).toBeInTheDocument()
  })

  it('falls back to filed time for unranked rows and marks redacted requesters', () => {
    renderStrip()
    const rows = screen.getAllByTestId('needs-you-row')
    expect(within(rows[2]).getByText(/unranked/)).toBeInTheDocument()
    expect(within(rows[2]).getByText('requester hidden')).toBeInTheDocument()
  })

  it('sends a priority change through the typed update and refreshes', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(okResponse())
    const onChanged = vi.fn()
    renderStrip({ onChanged })
    fireEvent.change(screen.getByLabelText('Priority for ALPHA-2'), { target: { value: 'urgent' } })
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    const [url, init] = spy.mock.calls.at(-1) as unknown as [string, RequestInit]
    expect(url).toBe('/v1/tickets/ALPHA-2')
    expect(JSON.parse(init.body as string)).toEqual({ priority: 'urgent' })
  })

  it('sets and clears a rank within the bucket', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(okResponse())
    renderStrip()
    const rankInput = screen.getByLabelText('Rank for ALPHA-1')
    fireEvent.change(rankInput, { target: { value: '4' } })
    fireEvent.click(within(rows()[1]).getByRole('button', { name: 'Set rank' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    let [, init] = spy.mock.calls.at(-1) as unknown as [string, RequestInit]
    expect(JSON.parse(init.body as string)).toEqual({ human_rank: 4 })

    fireEvent.click(within(rows()[1]).getByRole('button', { name: 'Clear rank' }))
    await waitFor(() => expect(spy).toHaveBeenCalledTimes(2))
    ;[, init] = spy.mock.calls.at(-1) as unknown as [string, RequestInit]
    expect(JSON.parse(init.body as string)).toEqual({ human_rank: null })
  })

  it('disables every control when the view is read-only', () => {
    renderStrip({ readOnly: true })
    expect(screen.getByLabelText('Priority for ALPHA-2')).toBeDisabled()
    expect(screen.getByLabelText('Rank for ALPHA-2')).toBeDisabled()
    for (const b of screen.getAllByRole('button')) expect(b).toBeDisabled()
  })

  function rows() {
    return screen.getAllByTestId('needs-you-row')
  }
})
