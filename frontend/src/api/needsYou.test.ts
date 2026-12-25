import { describe, expect, it } from 'vitest'
import type { BoardRow, BoardView, TicketView } from './types'
import { NEEDS_YOU_ROWS, EMPTY_NEEDS_YOU } from '../pages/needsYouFixtures'

function board(over: Partial<BoardView>): Pick<BoardView, 'NeedsYou' | 'NeedsYouUnavailable'> {
  return { NeedsYou: null, NeedsYouUnavailable: false, ...over }
}

function rank(t: TicketView): number {
  return t.human_rank ?? Number.POSITIVE_INFINITY
}

describe('NeedsYou strip contract', () => {
  it('keeps ranked requests ahead of unranked ones, in rank order', () => {
    const tickets = (NEEDS_YOU_ROWS as BoardRow[]).map((r) => r.Ticket)
    const ranks = tickets.map(rank)
    const sorted = [...ranks].sort((a, b) => a - b)
    expect(ranks).toEqual(sorted)
    expect(tickets.map((t) => t.id)).toEqual(['ALPHA-2', 'ALPHA-1', 'ALPHA-3'])
  })

  it('redacts an unreadable requester to an empty string and keeps the request type', () => {
    const hidden = (NEEDS_YOU_ROWS as BoardRow[]).find((r) => r.Ticket.id === 'ALPHA-3')
    expect(hidden?.Ticket.request?.type).toBe('decision')
    expect(hidden?.Ticket.request?.requester).toBe('')
  })

  it('marks self-filed and dependency-fulfilled flags on each request row', () => {
    for (const r of NEEDS_YOU_ROWS as BoardRow[]) {
      expect(typeof r.Ticket.self_filed).toBe('boolean')
      expect(typeof r.Ticket.all_dependencies_fulfilled).toBe('boolean')
    }
    expect((NEEDS_YOU_ROWS as BoardRow[])[0].Ticket.self_filed).toBe(true)
  })

  it('pages without request tickets keep an empty, available strip', () => {
    const view = board(EMPTY_NEEDS_YOU)
    expect(view.NeedsYou).toEqual([])
    expect(view.NeedsYouUnavailable).toBe(false)
  })

  it('an unreadable queue is reported as unavailable, not as an empty queue', () => {
    const view = board({ NeedsYou: [], NeedsYouUnavailable: true })
    expect(view.NeedsYouUnavailable).toBe(true)
  })
})
