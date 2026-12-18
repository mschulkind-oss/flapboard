import { useCallback, useEffect, useState } from 'react'

/** Error raised for a non-2xx response from the Flapboard JSON API. */
export class UIError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.name = 'UIError'
    this.status = status
  }
}

async function errorMessage(res: Response): Promise<string> {
  try {
    const body = (await res.json()) as { error?: { message?: string } | string; message?: string }
    if (typeof body.error === 'string') return body.error
    if (body.error && body.error.message) return body.error.message
    if (body.message) return body.message
  } catch {
    // fall through to the status text
  }
  return res.statusText || `HTTP ${res.status}`
}

/** GET a /v1/ui/* view model as JSON. Scoping and auth are enforced by the server. */
export async function getUIView<T>(path: string, signal?: AbortSignal): Promise<T> {
  const res = await fetch(path, {
    headers: { Accept: 'application/json' },
    credentials: 'same-origin',
    signal,
  })
  if (!res.ok) throw new UIError(res.status, await errorMessage(res))
  return (await res.json()) as T
}

/**
 * POST a /v1/ui/* mutation. Form-encoded by default; pass asJSON for JSON bodies.
 * The server answers JSON because Accept asks for it.
 */
export async function postUIAction(
  path: string,
  fields: Record<string, string> = {},
  asJSON = false,
): Promise<void> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  let body: string
  if (asJSON) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(fields)
  } else {
    headers['Content-Type'] = 'application/x-www-form-urlencoded'
    body = new URLSearchParams(fields).toString()
  }
  const res = await fetch(path, { method: 'POST', headers, body, credentials: 'same-origin' })
  if (!res.ok) throw new UIError(res.status, await errorMessage(res))
}

export interface UIViewState<T> {
  data: T | null
  error: string | null
  loading: boolean
  reload: () => void
}

/** Load a /v1/ui/* view model. The path may change; reload refetches the current one. */
export function useUIView<T>(path: string): UIViewState<T> {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)
  const [tick, setTick] = useState(0)

  useEffect(() => {
    const ctrl = new AbortController()
    setLoading(true)
    getUIView<T>(path, ctrl.signal)
      .then((v) => {
        setData(v)
        setError(null)
      })
      .catch((e: unknown) => {
        if (ctrl.signal.aborted) return
        setError(e instanceof Error ? e.message : 'request failed')
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false)
      })
    return () => ctrl.abort()
  }, [path, tick])

  const reload = useCallback(() => setTick((t) => t + 1), [])
  return { data, error, loading, reload }
}
