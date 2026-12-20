import { AppShell, Band, Badge, CmdCopy, EmptyState, Notice } from '../design-system'
import { NAV_LINES } from './nav'
import { useUIView } from './uiFetch'
import type { SurveyListItemView, SurveysView } from './uiTypes'
import { Link, useSearchParams } from 'react-router-dom'

/** Survey responses stay on the CLI (OQ-1); this is the copyable command shown read-only. */
export const SURVEY_RESPOND_COMMAND =
  'flapboard comment <ID> --as project:<slug>/agent --body "..."'

export interface SurveysPageProps {
  view: SurveysView
}

const STATUS_TABS: { value: string; label: string; count: (v: SurveysView) => number }[] = [
  { value: 'active', label: 'Active', count: (v) => v.ActiveCount },
  { value: 'paused', label: 'Paused', count: (v) => v.PausedCount },
  { value: 'completed', label: 'Completed', count: (v) => v.CompletedCount },
  { value: '', label: 'All', count: (v) => v.AllCount },
]

/** Segmented progress bar: each share is a flex segment so labels never clip with an ellipsis. */
function SegmentedBar({ survey }: { survey: SurveyListItemView }) {
  const p = survey.Progress
  const total = p.TotalTargets
  if (total === 0) {
    return <span className="ds-absent">no targets yet</span>
  }
  const segs = [
    { key: 'responded', label: 'responded', count: p.RespondedCount, pct: p.RespondedPct },
    { key: 'acked', label: 'acked', count: p.AckedCount, pct: p.AckedPct },
    { key: 'pending', label: 'pending', count: p.PendingCount, pct: p.PendingPct },
  ]
  return (
    <div className="survey-bar" role="img" aria-label={`${p.RespondedCount} of ${total} responded`}>
      <div style={{ display: 'flex', height: 8, width: '100%' }}>
        {segs.map((s) => (
          <span
            key={s.key}
            data-seg={s.key}
            style={{ width: `${s.pct}%`, height: '100%' }}
            className={`survey-seg survey-seg-${s.key}`}
          />
        ))}
      </div>
      <p style={{ whiteSpace: 'normal', overflowWrap: 'anywhere' }}>
        {segs.map((s) => `${s.count} ${s.label}`).join(' · ')} of {total}
        {p.SkippedCount > 0 ? ` · ${p.SkippedCount} skipped` : ''}
      </p>
    </div>
  )
}

/**
 * SurveysPage: survey lifecycle tabs, per-survey progress, and the response list. Surveys are
 * rendered read-only; this page never edits host config.
 */
export function SurveysPage({ view }: SurveysPageProps) {
  const surveys = view.Surveys ?? []
  return (
    <div className="ds-page">
      <h1>Surveys</h1>
      {view.CommentsUnavailable ? (
        <Notice tone="warn">Survey responses are unavailable right now.</Notice>
      ) : null}
      {view.ReadOnly ? (
        <Notice tone="warn">Read-only mode: surveys cannot be changed here.</Notice>
      ) : null}
      <nav aria-label="Survey status">
        <ul style={{ display: 'flex', gap: 12, listStyle: 'none', padding: 0 }}>
          {STATUS_TABS.map((t) => {
            const current = (view.SelectedStatus ?? '') === t.value
            return (
              <li key={t.value || 'all'}>
                <Link
                  to={t.value ? `?status=${t.value}` : '?'}
                  aria-current={current ? 'page' : undefined}
                >
                  {t.label} ({t.count(view)})
                </Link>
              </li>
            )
          })}
        </ul>
      </nav>
      <p className="ds-cli-hint">
        Survey responses are submitted on the CLI, not in the browser:{' '}
        <CmdCopy command={SURVEY_RESPOND_COMMAND} />
      </p>
      <Band title="Surveys">
        {surveys.length === 0 ? (
          <EmptyState title="No surveys in this view">Surveys appear here once filed.</EmptyState>
        ) : (
          <ul style={{ listStyle: 'none', padding: 0 }}>
            {surveys.map((s) => (
              <li key={s.Ticket.id} style={{ marginBottom: 16 }}>
                <h3 style={{ overflowWrap: 'anywhere' }}>
                  {s.DisplayID}{' '}
                  <Link to={`/tickets/${s.DisplayID || s.Ticket.id}`}>{s.Ticket.title}</Link>
                </h3>
                <p>
                  <Badge tone="info">{s.Ticket.status}</Badge> {s.Ticket.project}
                </p>
                <SegmentedBar survey={s} />
                {s.PreviewTargets && s.PreviewTargets.length > 0 ? (
                  <p>
                    Targets: {s.PreviewTargets.join(', ')}
                    {s.RemainingTargets > 0 ? ` +${s.RemainingTargets} more` : ''}
                  </p>
                ) : null}
                {s.SurveyStatus ? (
                  <details>
                    <summary>Responses</summary>
                    <table style={{ tableLayout: 'fixed', width: '100%' }}>
                      <caption>Responses for {s.DisplayID}</caption>
                      <thead>
                        <tr>
                          <th scope="col">State</th>
                          <th scope="col">Targets</th>
                        </tr>
                      </thead>
                      <tbody>
                        <tr>
                          <td>responded</td>
                          <td>{(s.SurveyStatus.responded ?? []).join(', ') || '—'}</td>
                        </tr>
                        <tr>
                          <td>acked</td>
                          <td>{(s.SurveyStatus.acked ?? []).join(', ') || '—'}</td>
                        </tr>
                        <tr>
                          <td>pending</td>
                          <td>{(s.SurveyStatus.pending ?? []).join(', ') || '—'}</td>
                        </tr>
                      </tbody>
                    </table>
                  </details>
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </Band>
    </div>
  )
}

/** Route container: reads ?status= and loads /v1/ui/surveys for it. */
export function SurveysRoute() {
  const [params] = useSearchParams()
  const status = params.get('status') ?? ''
  const path = status ? `/v1/ui/surveys?status=${encodeURIComponent(status)}` : '/v1/ui/surveys'
  const { data, error, loading } = useUIView<SurveysView>(path)
  return (
    <AppShell lines={NAV_LINES}>
      {loading && !data ? (
        <p role="status" aria-busy="true">
          Loading surveys…
        </p>
      ) : null}
      {error ? <Notice tone="danger">Surveys unavailable: {error}</Notice> : null}
      {data ? <SurveysPage view={data} /> : null}
    </AppShell>
  )
}
