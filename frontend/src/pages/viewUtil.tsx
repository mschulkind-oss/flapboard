import type { Sparkline } from '../api/types'

/** Filters shared by the pages; the URL query is the source of truth. */
export type FilterParams = Record<string, string>

/** Read a value for a key, defaulting to '' so unset filters stay out of the URL. */
export function paramOr(sp: URLSearchParams, key: string): string {
  return sp.get(key) ?? ''
}

/** Apply a partial filter change to URL params, dropping empty values. */
export function nextParams(current: URLSearchParams, change: FilterParams): URLSearchParams {
  const next = new URLSearchParams(current)
  for (const [k, v] of Object.entries(change)) {
    if (v === '') next.delete(k)
    else next.set(k, v)
  }
  return next
}

/** Render a sparkline path pair; empty when the series has no data. */
export function Spark({
  spark,
  label,
  size,
}: {
  spark: Sparkline | undefined
  label: string
  /** Rendered pixel size; the server path keeps its 120×28 viewBox and scales to fit. */
  size?: { width: number; height: number }
}) {
  if (!spark || !spark.HasAny) {
    return <span className="ds-absent">no data</span>
  }
  return (
    <svg
      className="ds-spark"
      role="img"
      aria-label={label}
      width={size?.width ?? 120}
      height={size?.height ?? 28}
      viewBox="0 0 120 28"
    >
      <path d={spark.AreaPath} className="ds-spark-area" />
      <path d={spark.LinePath} className="ds-spark-line" fill="none" />
    </svg>
  )
}

/** Shown above a snapshot when a refresh failed: the data is kept but flagged as possibly stale. */
export function StaleBanner({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div className="ds-stale" role="alert">
      <span>Showing last loaded data; refresh failed: {error}</span>
      <button type="button" onClick={onRetry}>
        Retry
      </button>
    </div>
  )
}
