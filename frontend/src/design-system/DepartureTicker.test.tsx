import '@testing-library/jest-dom/vitest'
import { act, cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { row, ticket } from '../pages/boardFixtures'
import { DEPARTURE_PERIOD_MS, DepartureTicker } from './DepartureTicker'

const ITEMS = [
  row(ticket({ id: 'ALPHA-1', title: 'First departure' })),
  row(ticket({ id: 'ALPHA-2', title: 'Second departure' })),
  row(ticket({ id: 'ALPHA-3', title: 'Third departure' })),
]

function renderTicker(items = ITEMS) {
  return render(
    <MemoryRouter>
      <DepartureTicker items={items} />
    </MemoryRouter>,
  )
}

describe('DepartureTicker automatic rotation', () => {
  beforeEach(() => {
    window.localStorage.clear()
    vi.useFakeTimers()
    vi.stubGlobal(
      'matchMedia',
      vi.fn(() => ({ matches: false, addEventListener() {}, removeEventListener() {} })),
    )
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('advances to the next departure after one automatic interval', () => {
    renderTicker()
    expect(screen.getByText('1/3')).toBeInTheDocument()
    expect(screen.getByTestId('departure-link')).toHaveAttribute('href', '/tickets/ALPHA-1')

    act(() => {
      vi.advanceTimersByTime(DEPARTURE_PERIOD_MS)
    })

    expect(screen.getByText('2/3')).toBeInTheDocument()
    expect(screen.getByTestId('departure-link')).toHaveAttribute('href', '/tickets/ALPHA-2')
  })

  it('wraps back to the first departure after the last one', () => {
    renderTicker()
    for (let i = 0; i < 3; i++) {
      act(() => {
        vi.advanceTimersByTime(DEPARTURE_PERIOD_MS)
      })
    }
    expect(screen.getByText('1/3')).toBeInTheDocument()
    expect(screen.getByTestId('departure-link')).toHaveAttribute('href', '/tickets/ALPHA-1')
  })

  it('does not advance while paused', () => {
    renderTicker()
    act(() => {
      screen.getByRole('button', { name: /pause/i }).click()
    })
    act(() => {
      vi.advanceTimersByTime(DEPARTURE_PERIOD_MS * 2)
    })
    expect(screen.getByText('1/3')).toBeInTheDocument()
  })
})
