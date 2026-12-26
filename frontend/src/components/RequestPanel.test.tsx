import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RequestPanel, RESPONSE_ACTIONS } from './RequestPanel'

function okResponse(): Response {
  return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('RequestPanel', () => {
  it('offers the type-appropriate action matrix', () => {
    expect(RESPONSE_ACTIONS.decision.map((a) => a.label)).toEqual(['Answer & Resolve'])
    expect(RESPONSE_ACTIONS.approval.map((a) => a.label)).toEqual([
      'Approve',
      'Request Changes',
      'Refuse',
    ])
    expect(RESPONSE_ACTIONS.action.map((a) => a.label)).toEqual(['Mark Done', "Won't Do"])
  })

  it('records a primary one-click response with the default body and no typed note', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(okResponse())
    const onChanged = vi.fn()
    render(
      <RequestPanel
        ticketID="ALPHA-1"
        requestType="approval"
        readOnly={false}
        onChanged={onChanged}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    const [url, init] = spy.mock.calls.at(-1) as unknown as [string, RequestInit]
    expect(url).toBe('/v1/tickets/ALPHA-1/responses')
    expect(JSON.parse(init.body as string)).toEqual({
      body: 'Approved',
      outcome: 'granted',
      respondent: 'human',
    })
  })

  it('posts a plain Comment to the comments route, keeps the ticket open, and sends no response', async () => {
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(okResponse())
    const onChanged = vi.fn()
    render(
      <RequestPanel
        ticketID="ALPHA-1"
        requestType="decision"
        readOnly={false}
        onChanged={onChanged}
      />,
    )
    const comment = screen.getByRole('button', { name: 'Comment' })
    expect(comment).toBeDisabled()
    fireEvent.change(screen.getByLabelText('Comment'), { target: { value: 'checking' } })
    fireEvent.click(comment)
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    expect(spy).toHaveBeenCalledTimes(1)
    const [url, init] = spy.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/v1/tickets/ALPHA-1/comments')
    expect(JSON.parse(init.body as string)).toEqual({ body: 'checking' })
    expect(screen.getByLabelText('Comment')).toHaveValue('')
  })

  it('shows the server error instead of presenting the action as successful', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ error: 'forbidden' }), {
        status: 403,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    const onChanged = vi.fn()
    render(
      <RequestPanel
        ticketID="ALPHA-1"
        requestType="action"
        readOnly={false}
        onChanged={onChanged}
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Mark Done' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('forbidden')
    expect(onChanged).not.toHaveBeenCalled()
  })

  it('renders no write controls when read-only', () => {
    render(<RequestPanel ticketID="ALPHA-1" requestType="action" readOnly />)
    expect(screen.queryByRole('button', { name: 'Mark Done' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Comment' })).toBeNull()
  })
})
