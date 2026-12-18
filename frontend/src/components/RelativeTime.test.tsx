import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { RelativeTime, formatExactUTC, formatRelativeTime } from './RelativeTime'

const NOW = Date.parse('2026-12-18T12:00:00Z')
const ago = (ms: number) => new Date(NOW - ms).toISOString()
const S = 1000
const M = 60 * S
const H = 60 * M
const D = 24 * H

describe('formatRelativeTime thresholds', () => {
  it.each([
    ['just now at 0s', 0, 'just now'],
    ['just now at 9s', 9 * S, 'just now'],
    ['10s ago at 10s', 10 * S, '10s ago'],
    ['59s ago at 59.9s', 59 * S + 900, '59s ago'],
    ['1m ago at 60s', M, '1m ago'],
    ['59m ago at 59m59s', 59 * M + 59 * S, '59m ago'],
    ['1h ago at 60m', H, '1h ago'],
    ['23h ago at 23h59m', 23 * H + 59 * M, '23h ago'],
    ['1d ago at 24h', D, '1d ago'],
    ['13d ago at 13d23h', 13 * D + 23 * H, '13d ago'],
  ])('%s', (_name, delta, expected) => {
    expect(formatRelativeTime(ago(delta), NOW)).toBe(expected)
  })

  it('switches to a UTC Mon D label at 14 days', () => {
    expect(formatRelativeTime(ago(14 * D), NOW)).toBe('Dec 4')
    expect(formatRelativeTime('2026-01-05T23:30:00Z', NOW)).toBe('Jan 5')
  })

  it('clamps future skew to just now', () => {
    expect(formatRelativeTime(new Date(NOW + 5 * M).toISOString(), NOW)).toBe('just now')
  })

  it('returns an empty string for missing or invalid input', () => {
    expect(formatRelativeTime('', NOW)).toBe('')
    expect(formatRelativeTime(undefined, NOW)).toBe('')
    expect(formatRelativeTime(null, NOW)).toBe('')
    expect(formatRelativeTime('not a date', NOW)).toBe('')
  })
})

describe('formatExactUTC', () => {
  it('formats YYYY-MM-DD HH:MM UTC', () => {
    expect(formatExactUTC('2026-03-04T05:06:59+02:00')).toBe('2026-03-04 03:06 UTC')
    expect(formatExactUTC('2026-12-18T09:30:00Z')).toBe('2026-12-18 09:30 UTC')
  })

  it('returns an empty string for missing or invalid input', () => {
    expect(formatExactUTC('')).toBe('')
    expect(formatExactUTC(undefined)).toBe('')
    expect(formatExactUTC('garbage')).toBe('')
  })
})

describe('RelativeTime component', () => {
  it('renders a rel-time element with an exact UTC title', () => {
    render(<RelativeTime value="2026-12-18T09:30:00Z" />)
    const el = screen.getByTitle('2026-12-18 09:30 UTC')
    expect(el.tagName).toBe('TIME')
    expect(el).toHaveClass('rel-time')
    expect(el).toHaveAttribute('dateTime', '2026-12-18T09:30:00.000Z')
    expect(el.textContent).not.toBe('')
  })

  it('renders honest no-data for missing or invalid timestamps', () => {
    const { container, rerender } = render(<RelativeTime value={undefined} />)
    expect(container.querySelector('time')).toBeNull()
    expect(container).toHaveTextContent('no data')
    rerender(<RelativeTime value="nonsense" />)
    expect(container.querySelector('time')).toBeNull()
    expect(container.textContent).not.toMatch(/Invalid Date|NaN/)
  })
})
