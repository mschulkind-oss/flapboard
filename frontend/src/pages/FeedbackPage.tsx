import { useState } from 'react'
import type { FormEvent } from 'react'
import { useSearchParams } from 'react-router-dom'
import { AppShell, Band, DenseTable, Disclosure, HonestValue, Notice } from '../design-system'
import type { DenseColumn } from '../design-system'
import { NAV_LINES } from './nav'
import { postUIAction, useUIView } from './uiFetch'
import type { FeedbackView } from './uiTypes'

export interface FeedbackPageProps {
  view: FeedbackView
  /** Submits the composer; resolves with the upstream result or rejects with the server message. */
  onSubmit?: (fields: { title: string; body: string; kind: string }) => Promise<void>
}

interface DeliveryRow {
  key: string
  item: string
  value: string
}

/** Destination of self-feedback; the Notice names it when the session cannot see it. */
const FEEDBACK_PROJECT = 'flapboard-feedback'

/**
 * FeedbackPage: composer, delivery status, and the upstream fallback. Submission is refused
 * unless self-feedback is allowed and the hub is writable; the page never edits host config.
 */
export function FeedbackPage({ view, onSubmit }: FeedbackPageProps) {
  const kinds = view.Kinds && view.Kinds.length > 0 ? view.Kinds : [view.DefaultKind || 'idea']
  const [title, setTitle] = useState(view.DefaultTitle ?? '')
  const [body, setBody] = useState(view.DefaultBody ?? '')
  const [kind, setKind] = useState(view.DefaultKind || kinds[0])
  const [status, setStatus] = useState<{ tone: 'ok' | 'danger'; text: string } | null>(null)
  const [busy, setBusy] = useState(false)

  const gh = view.GitHubStatus
  const canSubmit = view.AllowSelfFeedback && !view.ReadOnly && !!view.FeedbackProject

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!onSubmit || !canSubmit) return
    setBusy(true)
    setStatus(null)
    try {
      await onSubmit({ title: title.trim(), body, kind })
      setStatus({ tone: 'ok', text: 'Feedback sent upstream.' })
      setTitle('')
      setBody('')
    } catch (err) {
      setStatus({ tone: 'danger', text: err instanceof Error ? err.message : 'submit failed' })
    } finally {
      setBusy(false)
    }
  }

  const rows: DeliveryRow[] = [
    {
      key: 'gh',
      item: 'GitHub CLI',
      value: gh ? (gh.gh_installed ? 'installed' : 'not installed') : 'no data',
    },
    {
      key: 'auth',
      item: 'GitHub auth',
      value: gh ? (gh.gh_authenticated ? 'authenticated' : 'not authenticated') : 'no data',
    },
    {
      key: 'upstream',
      item: 'Upstream',
      value: gh
        ? gh.upstream_enabled
          ? gh.ready
            ? 'ready'
            : 'enabled, not ready'
          : 'disabled'
        : 'no data',
    },
    { key: 'target', item: 'Target repo', value: view.TargetRepo || 'no data' },
    { key: 'project', item: 'Feedback project', value: view.FeedbackProject || 'not available' },
    {
      key: 'self',
      item: 'Self-feedback',
      value: view.AllowSelfFeedback ? 'enabled' : 'disabled',
    },
  ]
  const deliveryColumns: DenseColumn<DeliveryRow>[] = [
    { key: 'item', header: 'Item', width: 200, render: (r) => r.item },
    { key: 'value', header: 'Status', width: 320, render: (r) => r.value },
  ]

  const ext = view.ExternalSummary
  const extUnavailable = view.ExternalSummaryUnavailable
  const extRow = {
    key: 'external',
    sources: extUnavailable ? null : ext.source_count,
    open: extUnavailable ? null : ext.open_count,
    total: extUnavailable ? null : ext.total_count,
  }
  const extColumns: DenseColumn<typeof extRow>[] = [
    {
      key: 'sources',
      header: 'Sources',
      width: 160,
      render: (r) => <HonestValue value={r.sources} />,
    },
    { key: 'open', header: 'Open', width: 160, render: (r) => <HonestValue value={r.open} /> },
    { key: 'total', header: 'Total', width: 160, render: (r) => <HonestValue value={r.total} /> },
  ]

  return (
    <div className="ds-page" aria-label="Feedback">
      <h1>Send Feedback to Flapboard</h1>
      {view.ReadOnly ? <Notice tone="warn">Read-only mode: feedback cannot be sent.</Notice> : null}
      {!view.FeedbackProject ? (
        <Notice tone="warn">
          Feedback project <code>{FEEDBACK_PROJECT}</code> is not visible to this session, so the
          composer is disabled. Send feedback from a session that can reach it with{' '}
          <code>flapboard feedback --title &quot;…&quot;</code>.
        </Notice>
      ) : null}
      {!view.AllowSelfFeedback ? (
        <Notice tone="warn">Self-feedback upstreaming is disabled on this hub.</Notice>
      ) : null}
      {status ? (
        <Notice tone={status.tone === 'ok' ? 'info' : 'danger'}>{status.text}</Notice>
      ) : null}

      <Band title="Composer">
        <form onSubmit={submit} aria-label="Feedback composer">
          <label>
            Title
            <input
              name="title"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              disabled={!canSubmit || busy}
              required
            />
          </label>
          <label>
            Kind
            <select
              name="kind"
              value={kind}
              onChange={(e) => setKind(e.target.value)}
              disabled={!canSubmit || busy}
            >
              {kinds.map((k) => (
                <option key={k} value={k}>
                  {k}
                </option>
              ))}
            </select>
          </label>
          <label>
            Body
            <textarea
              name="body"
              rows={6}
              value={body}
              onChange={(e) => setBody(e.target.value)}
              disabled={!canSubmit || busy}
            />
          </label>
          <button type="submit" disabled={!canSubmit || busy || title.trim() === ''}>
            Send feedback
          </button>
        </form>
      </Band>

      <Band title="Delivery status">
        <DenseTable
          columns={deliveryColumns}
          rows={rows}
          rowKey={(r) => r.key}
          caption="Delivery status"
        />
        <DenseTable
          columns={extColumns}
          rows={[extRow]}
          rowKey={(r) => r.key}
          caption="External work"
        />
      </Band>

      <Disclosure summary="Upstream issue fallback">
        <p>
          Target repository: <code>{view.TargetRepo || 'no data'}</code>
        </p>
        {view.FallbackIssueURL ? (
          <p>
            <a href={view.FallbackIssueURL} target="_blank" rel="noreferrer">
              Open a prefilled issue on GitHub
            </a>
          </p>
        ) : (
          <p>
            <HonestValue value={null} />
          </p>
        )}
      </Disclosure>
    </div>
  )
}

/** Route container: reads title/body/kind query defaults and posts the composer as JSON. */
export function FeedbackRoute() {
  const [params] = useSearchParams()
  const qs = new URLSearchParams()
  for (const key of ['title', 'body', 'kind']) {
    const v = params.get(key)
    if (v) qs.set(key, v)
  }
  const query = qs.toString()
  const path = query ? `/v1/ui/feedback?${query}` : '/v1/ui/feedback'
  const { data, error, loading } = useUIView<FeedbackView>(path)
  return (
    <AppShell lines={NAV_LINES}>
      {loading && !data ? (
        <p role="status" aria-busy="true">
          Loading feedback…
        </p>
      ) : null}
      {error ? <Notice tone="danger">Feedback unavailable: {error}</Notice> : null}
      {data ? (
        <FeedbackPage
          view={data}
          onSubmit={(fields) => postUIAction('/v1/ui/feedback', fields, true)}
        />
      ) : null}
    </AppShell>
  )
}
