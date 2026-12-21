import type { BoardView, SidingsView } from './types'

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
