import { afterEach, describe, expect, it, vi } from 'vitest'
import { addComment, ApiError, recordResponse, setHumanRank, setTicketPriority } from './client'
import type { BoardView, BoardRow, TicketView } from './types'

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function lastCall(spy: ReturnType<typeof vi.spyOn>): [string, RequestInit] {
  const call = spy.mock.calls.at(-1) as unknown as [string, RequestInit]
  return call
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('needs-you mutation client', () => {
  it('posts a plain comment to the comments route with no response fields', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(201, {}))
    await addComment('ALPHA-2', 'need more detail')
    const [url, init] = lastCall(spy)
    expect(url).toBe('/v1/tickets/ALPHA-2/comments')
    expect(init.method).toBe('POST')
    expect(JSON.parse(init.body as string)).toEqual({ body: 'need more detail' })
  })

  it('records a response as JSON on the existing responses route', async () => {
    const spy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(jsonResponse(201, { ticket: { id: 'ALPHA-2' } }))
    await recordResponse('ALPHA-2', { body: 'yes', outcome: 'approved', respondent: 'alice' })
    const [url, init] = lastCall(spy)
    expect(url).toBe('/v1/tickets/ALPHA-2/responses')
    expect(init.method).toBe('POST')
    expect(init.credentials).toBe('same-origin')
    expect((init.headers as Record<string, string>)['Content-Type']).toBe('application/json')
    expect((init.headers as Record<string, string>).Accept).toBe('application/json')
    expect(JSON.parse(init.body as string)).toEqual({
      body: 'yes',
      outcome: 'approved',
      respondent: 'alice',
    })
  })

  it('encodes the ticket id in the path', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(201, {}))
    await recordResponse('A/B 1', { body: 'x', outcome: 'answered', respondent: 'alice' })
    expect(lastCall(spy)[0]).toBe('/v1/tickets/A%2FB%201/responses')
  })

  it('sets a human rank with PATCH and clears it with null', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse(200, {}))
    await setHumanRank('ALPHA-2', 3)
    let [url, init] = lastCall(spy)
    expect(url).toBe('/v1/tickets/ALPHA-2')
    expect(init.method).toBe('PATCH')
    expect(JSON.parse(init.body as string)).toEqual({ human_rank: 3 })

    await setHumanRank('ALPHA-2', null)
    ;[url, init] = lastCall(spy)
    expect(JSON.parse(init.body as string)).toEqual({ human_rank: null })
  })

  it('sets priority through the same update route', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(200, {}))
    await setTicketPriority('ALPHA-2', 'high')
    const [url, init] = lastCall(spy)
    expect(url).toBe('/v1/tickets/ALPHA-2')
    expect(init.method).toBe('PATCH')
    expect(JSON.parse(init.body as string)).toEqual({ priority: 'high' })
  })

  it('surfaces the server error message as an ApiError', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResponse(403, { code: 'policy_denied', error: 'ticket:update denied' }),
    )
    const err = await setHumanRank('ALPHA-2', 1).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).status).toBe(403)
    expect((err as ApiError).message).toBe('ticket:update denied')
  })
})

describe('needs-you view mirrors', () => {
  it('carries request, rank, and derived flags on board and ticket rows', () => {
    const ticket: TicketView = {
      id: 'ALPHA-2',
      project: 'alpha',
      kind: 'question',
      title: 'Ship it?',
      status: 'open',
      priority: 'normal',
      request: { type: 'decision', requester: 'rep', filed_at: '2026-01-01T00:00:00Z' },
      human_rank: 2,
      self_filed: true,
      all_dependencies_fulfilled: false,
    }
    const row: BoardRow = {
      Ticket: ticket,
      DisplayID: 'ALPHA-2',
      Snippet: '',
      CommentCount: 0,
      SurveyResponded: 0,
      SurveyTotal: 0,
      ReporterDisplay: 'rep',
      ExternalShortRef: '',
    }
    const board: Pick<BoardView, 'NeedsYou' | 'NeedsYouUnavailable'> = {
      NeedsYou: [row],
      NeedsYouUnavailable: false,
    }
    expect(board.NeedsYou?.[0].Ticket.request?.latest_outcome).toBeUndefined()
    expect(board.NeedsYou?.[0].Ticket.human_rank).toBe(2)
  })
})
