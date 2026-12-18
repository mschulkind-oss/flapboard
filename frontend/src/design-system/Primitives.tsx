import { useState, type ReactNode } from 'react'

export type Tone = 'ok' | 'warn' | 'danger' | 'info' | 'neutral'

/** Badge: a small taxonomy label. Tone is carried by data-tone, never by colour alone. */
export function Badge({ tone = 'neutral', children }: { tone?: Tone; children: ReactNode }) {
  return (
    <span className="ds-badge" data-tone={tone}>
      {children}
    </span>
  )
}

/** ReplyPill: branching-discussion reply count. Zero replies still render "0". */
export function ReplyPill({ count }: { count: number | null | undefined }) {
  if (count === null || count === undefined) {
    return <span className="ds-reply-pill ds-absent">no data</span>
  }
  return <span className="ds-reply-pill">{count === 1 ? '1 reply' : `${count} replies`}</span>
}

/**
 * BarInline: proportional bar. Unknown value renders "no data" (never an empty bar);
 * a zero value renders an empty bar labelled "0".
 */
export function BarInline({
  value,
  max,
  label,
}: {
  value: number | null | undefined
  max: number
  label?: string
}) {
  if (value === null || value === undefined) {
    return <span className="ds-absent">no data</span>
  }
  const pct = max > 0 ? Math.min(100, Math.max(0, (value / max) * 100)) : 0
  return (
    <span className="ds-bar-wrap">
      <span
        className="ds-bar"
        role="meter"
        aria-valuemin={0}
        aria-valuemax={max}
        aria-valuenow={value}
        aria-label={label}
      >
        <span className="ds-bar-fill" style={{ width: `${pct}%` }} />
      </span>
      <span className="ds-num"> {value}</span>
    </span>
  )
}

/**
 * HonestValue: the single place that decides how absence is shown.
 * - inapplicable   → "—" (the field does not apply to this row)
 * - null/undefined → "no data" (the value is unknown)
 * - 0              → "0" (a real zero)
 */
export function HonestValue({
  value,
  inapplicable = false,
}: {
  value: number | string | null | undefined
  inapplicable?: boolean
}) {
  if (inapplicable) {
    return (
      <span className="ds-absent ds-num" data-honest="inapplicable">
        —
      </span>
    )
  }
  if (value === null || value === undefined || value === '') {
    return (
      <span className="ds-absent ds-num" data-honest="no-data">
        no data
      </span>
    )
  }
  return (
    <span className="ds-num" data-honest="value">
      {String(value)}
    </span>
  )
}

/**
 * CmdCopy: a host-only CLI command shown calmly with a copy button.
 * Copies via the async Clipboard API; reports "Copied" on success and "Copy failed" otherwise.
 */
export function CmdCopy({ command }: { command: string }) {
  const [status, setStatus] = useState<'idle' | 'copied' | 'failed'>('idle')
  async function copy() {
    try {
      await navigator.clipboard.writeText(command)
      setStatus('copied')
    } catch {
      setStatus('failed')
    }
  }
  return (
    <span className="ds-cmd">
      <code>{command}</code>
      <button type="button" className="ds-btn" onClick={copy}>
        {status === 'copied' ? 'Copied' : status === 'failed' ? 'Copy failed' : 'Copy'}
      </button>
    </span>
  )
}

/** EmptyState: calm explanation when a collection has no rows. */
export function EmptyState({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="ds-empty" role="status">
      <strong>{title}</strong>
      {children ? <p>{children}</p> : null}
    </div>
  )
}

/** Notice: inline status message (info, warn, or danger). */
export function Notice({ tone = 'info', children }: { tone?: Tone; children: ReactNode }) {
  return (
    <div className="ds-notice" data-tone={tone} role="note">
      {children}
    </div>
  )
}

/** Disclosure: native details/summary so it works without JavaScript. */
export function Disclosure({
  summary,
  children,
  defaultOpen = false,
}: {
  summary: string
  children: ReactNode
  defaultOpen?: boolean
}) {
  return (
    <details className="ds-disclosure" open={defaultOpen}>
      <summary>{summary}</summary>
      {children}
    </details>
  )
}
