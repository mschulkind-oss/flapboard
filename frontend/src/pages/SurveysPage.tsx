import { AppShell, Band, CmdCopy, DenseTable, EmptyState, Notice } from '../design-system'
import type { DenseColumn } from '../design-system'
import { RelativeTime } from '../components/RelativeTime'
import { NAV_LINES } from './nav'
import { useUIView } from './uiFetch'
import type { SurveyListItemView, SurveysView } from './uiTypes'
import { Link, useSearchParams } from 'react-router-dom'

/** Survey responses stay on the CLI (OQ-1); this is the copyable command shown read-only. */
export const SURVEY_RESPOND_COMMAND =
  'flapboard comment <ID> --as project:<slug>/agent --body "..."'

/** Filing a survey stays on the CLI; this is the copyable starting command for the empty state. */
export const SURVEY_FILE_COMMAND = 'flapboard survey --title "..." --to <slug> --body "..."'

export interface SurveysPageProps {
  view: SurveysView
}

const STATUS_TABS: { value: string; label: string; count: (v: SurveysView) => number }[] = [
  { value: 'active', label: 'Active', count: (v) => v.ActiveCount },
  { value: 'paused', label: 'Paused', count: (v) => v.PausedCount },
  { value: 'completed', label: 'Completed', count: (v) => v.CompletedCount },
  { value: 'all', label: 'All', count: (v) => v.AllCount },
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
      <nav aria-label="Survey status" className="seg-bar">
        {STATUS_TABS.map((t) => {
          const current = (view.SelectedStatus ?? '') === t.value
          return (
            <Link
              key={t.value || 'all'}
              to={t.value ? `?status=${t.value}` : '?'}
              className="seg-btn"
              aria-current={current ? 'page' : undefined}
            >
              {t.label} <span className="tab-count">{t.count(view)}</span>
            </Link>
          )
        })}
      </nav>
      <p className="ds-cli-hint">
        Survey responses are submitted on the CLI, not in the browser:{' '}
        <CmdCopy command={SURVEY_RESPOND_COMMAND} />
      </p>
      <Band title="Surveys">
        {surveys.length === 0 ? (
          <EmptyState title="No surveys in this view">
            Surveys appear here once filed. To file one, run{' '}
            <CmdCopy command={SURVEY_FILE_COMMAND} /> on the CLI.
          </EmptyState>
        ) : (
          <DenseTable<SurveyListItemView>
            caption="Fleet surveys"
            rows={surveys}
            rowKey={(s) => s.Ticket.id}
            wrap
            columns={SURVEY_COLUMNS}
          />
        )}
      </Band>
    </div>
  )
}

function countCell(n: number | undefined) {
  return <span className="ds-num">{n ?? 0}</span>
}

const SURVEY_COLUMNS: DenseColumn<SurveyListItemView>[] = [
  {
    key: 'id',
    header: 'ID',
    width: 112,
    render: (s) => (
      <Link className="ds-dp-canon" to={`/tickets/${s.DisplayID || s.Ticket.id}`}>
        {s.Ticket.id}
      </Link>
    ),
  },
  {
    key: 'sponsor',
    header: 'SPONSOR',
    width: 130,
    render: (s) => (
      <Link className="ds-dp-chip" to={`/?project=${encodeURIComponent(s.Ticket.project)}`}>
        {s.Ticket.project}
      </Link>
    ),
  },
  {
    key: 'status',
    header: 'STATUS',
    width: 116,
    render: (s) => (
      <span className="status-pill" data-status={s.Ticket.status || undefined}>
        {s.Ticket.status ? s.Ticket.status.toUpperCase() : 'NO DATA'}
      </span>
    ),
  },
  {
    key: 'survey',
    header: 'SURVEY',
    width: 300,
    render: (s) => (
      <div>
        <h3 style={{ margin: 0, fontSize: 'inherit' }}>
          <Link className="ds-dp-title" to={`/tickets/${s.DisplayID || s.Ticket.id}`}>
            {s.Ticket.title}
          </Link>
        </h3>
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
      </div>
    ),
  },
  { key: 'resp', header: 'RESP', width: 64, render: (s) => countCell(s.Progress.RespondedCount) },
  { key: 'ack', header: 'ACK', width: 64, render: (s) => countCell(s.Progress.AckedCount) },
  { key: 'pend', header: 'PEND', width: 64, render: (s) => countCell(s.Progress.PendingCount) },
  { key: 'skip', header: 'SKIP', width: 64, render: (s) => countCell(s.Progress.SkippedCount) },
  { key: 'progress', header: 'PROGRESS', width: 220, render: (s) => <SegmentedBar survey={s} /> },
  {
    key: 'updated',
    header: 'UPDATED',
    width: 120,
    render: (s) =>
      s.Ticket.updated_at ? (
        <RelativeTime value={s.Ticket.updated_at} />
      ) : (
        <span className="ds-absent">no data</span>
      ),
  },
]

/** Route container: reads ?status= and loads /v1/ui/surveys for it. */
export function SurveysRoute() {
  const [params] = useSearchParams()
  const status = params.get('status') ?? ''
  const path = status ? `/v1/ui/surveys?status=${encodeURIComponent(status)}` : '/v1/ui/surveys'
  const { data, error, loading } = useUIView<SurveysView>(path)
  return (
    <AppShell
      lines={NAV_LINES}
      sidebar={data?.Sidebar}
      station={{ dev: data?.DevMode, readOnly: data?.ReadOnly }}
      crumbs={[{ label: 'surveys' }]}
    >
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
