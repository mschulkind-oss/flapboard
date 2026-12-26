import type { BoardView, SidingsView } from './types'

/** Body of POST /v1/tickets/{id}/responses. */
export interface RecordResponseInput {
  body: string
  outcome: string
  respondent: string
}

/** Error raised for non-2xx responses; carries the HTTP status and server message. */
export class ApiError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

/** Base path for the API. Empty means same origin (Vite proxies /v1 in dev). */
export const API_BASE = ''

/** GET a JSON view model. Sends Accept: application/json so the server answers JSON errors. */
export async function getJSON<T>(path: string, signal?: AbortSignal): Promise<T> {
  const res = await fetch(API_BASE + path, {
    headers: { Accept: 'application/json' },
    credentials: 'same-origin',
    signal,
  })
  if (!res.ok) {
    let message = res.statusText || `HTTP ${res.status}`
    try {
      const body = (await res.json()) as { error?: string }
      if (body.error) message = body.error
    } catch {
      // non-JSON error body: keep the status text
    }
    throw new ApiError(res.status, message)
  }
  return (await res.json()) as T
}

/** Build a query string from the defined, non-empty entries of params. */
export function queryString(params: Record<string, string | undefined | null>): string {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') sp.set(k, v)
  }
  const s = sp.toString()
  return s ? `?${s}` : ''
}

export function fetchBoard(
  params: {
    project?: string
    status?: string
    kind?: string
    q?: string
    window?: string
    priority?: string
    severity?: string
    topic?: string
    label?: string
  } = {},
  signal?: AbortSignal,
): Promise<BoardView> {
  return getJSON<BoardView>(`/v1/ui/board${queryString(params)}`, signal)
}

export function fetchSidings(
  params: { source?: string; status?: string; q?: string } = {},
  signal?: AbortSignal,
): Promise<SidingsView> {
  return getJSON<SidingsView>(`/v1/ui/sidings${queryString(params)}`, signal)
}

/** JSON write with the same Accept, same-origin credentials, and ApiError contract as getJSON. */
async function sendJSON<T>(method: string, path: string, body: unknown): Promise<T> {
  const res = await fetch(API_BASE + path, {
    method,
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    body: JSON.stringify(body),
  })
  if (!res.ok) {
    let message = res.statusText || `HTTP ${res.status}`
    try {
      const err = (await res.json()) as { error?: string }
      if (err.error) message = err.error
    } catch {
      // non-JSON error body: keep the status text
    }
    throw new ApiError(res.status, message)
  }
  const text = await res.text()
  return (text ? JSON.parse(text) : {}) as T
}

/** Record a response on a request ticket (POST /v1/tickets/{id}/responses). */
export function recordResponse(ticketID: string, input: RecordResponseInput): Promise<unknown> {
  return sendJSON('POST', `/v1/tickets/${encodeURIComponent(ticketID)}/responses`, input)
}

/** Set or clear (null) a ticket's Needs You rank through PATCH /v1/tickets/{id}. */
export function setHumanRank(ticketID: string, rank: number | null): Promise<unknown> {
  return sendJSON('PATCH', `/v1/tickets/${encodeURIComponent(ticketID)}`, { human_rank: rank })
}

/** Set a ticket's priority through PATCH /v1/tickets/{id}. */
export function setTicketPriority(ticketID: string, priority: string): Promise<unknown> {
  return sendJSON('PATCH', `/v1/tickets/${encodeURIComponent(ticketID)}`, { priority })
}

/** Post a plain internal comment through POST /v1/tickets/{id}/comments; the ticket stays open. */
export function addComment(ticketID: string, body: string): Promise<unknown> {
  return sendJSON('POST', `/v1/tickets/${encodeURIComponent(ticketID)}/comments`, { body })
}
