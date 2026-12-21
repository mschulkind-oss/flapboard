import { useId, useMemo, useState, type PointerEvent } from 'react'
import type { Sparkline, SparkPoint } from '../api/types'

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

function parsePoints(raw?: string): SparkPoint[] {
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    return parsed.filter(
      (p): p is SparkPoint =>
        typeof p === 'object' &&
        p !== null &&
        typeof (p as SparkPoint).t === 'string' &&
        typeof (p as SparkPoint).v === 'number' &&
        typeof (p as SparkPoint).x === 'number' &&
        typeof (p as SparkPoint).y === 'number',
    )
  } catch {
    return []
  }
}

/** Render a 160x32 sparkline with dynamic viewBox (zero clipping) and interactive hover scrubbing. */
export function Spark({
  spark,
  label,
  tone = 'amber',
  noun = 'items',
  size,
}: {
  spark: Sparkline | undefined
  label: string
  tone?: 'amber' | 'green'
  noun?: string
  size?: { width: number; height: number }
}) {
  const gradId = useId()
  const [hoverIdx, setHoverIdx] = useState<number | null>(null)
  const points = useMemo(() => parsePoints(spark?.PointsJSON), [spark?.PointsJSON])

  if (!spark || !spark.LinePath) {
    return <span className="ds-absent">no data</span>
  }

  const vbW = spark.Width && spark.Width > 0 ? spark.Width : 160
  const vbH = spark.Height && spark.Height > 0 ? spark.Height : 32
  const active = hoverIdx !== null ? points[hoverIdx] : undefined

  const onMove = (e: PointerEvent<HTMLDivElement>) => {
    if (points.length === 0) return
    const rect = e.currentTarget.getBoundingClientRect()
    if (rect.width <= 0) return
    const relX = ((e.clientX - rect.left) / rect.width) * vbW
    let best = 0
    let bestDist = Math.abs(points[0]!.x - relX)
    for (let i = 1; i < points.length; i++) {
      const d = Math.abs(points[i]!.x - relX)
      if (d < bestDist) {
        best = i
        bestDist = d
      }
    }
    setHoverIdx(best)
  }

  return (
    <div
      className={`spark-wrap spark-${tone}${active ? ' is-scrubbing' : ''}`}
      onPointerMove={onMove}
      onPointerLeave={() => setHoverIdx(null)}
    >
      <svg
        className={`ds-spark sparkline spark-${tone}`}
        role="img"
        aria-label={label}
        width={size?.width ?? vbW}
        height={size?.height ?? vbH}
        viewBox={`0 0 ${vbW} ${vbH}`}
        preserveAspectRatio="none"
      >
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop
              offset="0%"
              stopColor={tone === 'green' ? 'var(--green)' : 'var(--amber)'}
              stopOpacity="0.26"
            />
            <stop
              offset="100%"
              stopColor={tone === 'green' ? 'var(--green)' : 'var(--amber)'}
              stopOpacity="0.01"
            />
          </linearGradient>
        </defs>
        {spark.AreaPath ? (
          <path d={spark.AreaPath} className="ds-spark-area" fill={`url(#${gradId})`} />
        ) : null}
        <path
          d={spark.LinePath}
          className="ds-spark-line"
          fill="none"
          vectorEffect="non-scaling-stroke"
        />
        {active ? (
          <line
            className="spark-guide"
            x1={active.x}
            y1={0}
            x2={active.x}
            y2={vbH}
            vectorEffect="non-scaling-stroke"
          />
        ) : null}
      </svg>
      {active ? (
        <span
          className="spark-dot"
          aria-hidden="true"
          style={{
            left: `${(active.x / vbW) * 100}%`,
            top: `${(active.y / vbH) * 100}%`,
          }}
        />
      ) : null}
      {active ? (
        <span className="spark-tooltip" role="status">
          {active.v} {noun} · {active.t}
        </span>
      ) : null}
    </div>
  )
}

/** Shown above a snapshot when a refresh failed: the data is kept but flagged as possibly stale. */
export function StaleBanner({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div className="ds-stale" role="alert">
      <span>Showing last loaded data; refresh failed: {error}</span>
      <button type="button" className="ds-btn" onClick={onRetry}>
        Retry
      </button>
    </div>
  )
}
