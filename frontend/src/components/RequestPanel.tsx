import { useState } from 'react'
import { addComment, recordResponse } from '../api/client'
import './RequestPanel.css'

/** One response control: the outcome it records and the one-click default body it submits. */
export interface ResponseAction {
  label: string
  outcome: string
  body: string
  primary?: boolean
}

/** Type-specific response matrix. Primary actions submit their default body without a typed note. */
export const RESPONSE_ACTIONS: Record<string, ResponseAction[]> = {
  decision: [{ label: 'Answer & Resolve', outcome: 'answered', body: 'Answered', primary: true }],
  approval: [
    { label: 'Approve', outcome: 'granted', body: 'Approved', primary: true },
    { label: 'Request Changes', outcome: 'changes_requested', body: 'Changes requested' },
    { label: 'Refuse', outcome: 'refused', body: 'Refused' },
  ],
  action: [
    { label: 'Mark Done', outcome: 'completed', body: 'Done', primary: true },
    { label: "Won't Do", outcome: 'declined', body: "Won't do" },
  ],
}

export interface RequestPanelProps {
  ticketID: string
  requestType: string
  readOnly: boolean
  onChanged?: () => void
}

/**
 * Response controls and a plain Comment for a request ticket. Responses go through recordResponse;
 * Comment posts a plain comment through addComment, which leaves the ticket open with no sidecar.
 */
export function RequestPanel({ ticketID, requestType, readOnly, onChanged }: RequestPanelProps) {
  const actions = RESPONSE_ACTIONS[requestType] ?? []
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  async function submit(action: () => Promise<unknown>, after?: () => void) {
    setBusy(true)
    setError(null)
    try {
      await action()
      after?.()
      onChanged?.()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'request failed')
    } finally {
      setBusy(false)
    }
  }

  function respond(a: ResponseAction) {
    void submit(() =>
      recordResponse(ticketID, { body: a.body, outcome: a.outcome, respondent: 'human' }),
    )
  }

  function postComment() {
    const body = note.trim()
    if (body === '') return
    void submit(
      () => addComment(ticketID, body),
      () => setNote(''),
    )
  }

  return (
    <section className="request-panel" aria-label="Request response">
      <h2 className="request-panel-title">Respond</h2>
      {readOnly ? (
        <p className="muted">Responses need an authenticated, writable hub session.</p>
      ) : (
        <>
          <div className="request-panel-actions">
            {actions.map((a) => (
              <button
                key={a.outcome}
                type="button"
                className={
                  a.primary
                    ? 'request-action btn btn-primary primary'
                    : 'request-action btn btn-muted'
                }
                disabled={busy}
                onClick={() => respond(a)}
              >
                {a.label}
              </button>
            ))}
          </div>
          <form
            className="request-comment"
            onSubmit={(e) => {
              e.preventDefault()
              postComment()
            }}
          >
            <label>
              <span className="request-comment-label">Comment</span>
              <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} />
            </label>
            <button type="submit" className="btn btn-muted" disabled={busy || note.trim() === ''}>
              Comment
            </button>
          </form>
        </>
      )}
      {error && (
        <p role="alert" className="request-error">
          {error}
        </p>
      )}
    </section>
  )
}
