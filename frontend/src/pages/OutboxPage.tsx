import { useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { AppShell, Band, Badge, CmdCopy, DenseTable, Notice } from '../design-system'
import type { DenseColumn } from '../design-system'
import { safeExternalHref, safeLinkHref } from '../api/safeUrl'
import { NAV_LINES } from './nav'
import { postUIAction, useUIView } from './uiFetch'
import type { JudgmentRequest, OutboxCommentItem, OutboxView } from './uiTypes'
import './OutboxPage.css'

export const AUTH_COMMAND = 'flapboard auth browser'

export interface OutboxPageProps {
  view: OutboxView
  /**
   * Performs a POST for one gate action and resolves when the server accepted it. Edit & Post
   * passes form fields (`body`, and `close_issue_present` + `close_issue` when the issue can close).
   */
  onAction?: (path: string, fields?: Record<string, string>) => Promise<void>
}

interface GateRow {
  key: string
  gate: string
  pending: number
  anchor: string
}

interface GateSection {
  id: string
  label: string
  title: string
  count: number
  empty: string
  body: ReactNode
}

interface SafetyRow {
  key: string
  item: string
  state: ReactNode
  detail: ReactNode
}

/**
 * OutboxPage: the six human-decision gates. Approve/reject controls are enabled only when the
 * browser session is unlocked (HumanAuthenticated) and the hub is writable (!ReadOnly). Locked
 * and read-only sessions show the copyable host command instead; nothing here edits config.yaml.
 */
export function OutboxPage({ view, onAction }: OutboxPageProps) {
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const canAct = view.HumanAuthenticated && !view.ReadOnly

  const items = view.Items ?? []
  const quarantined = view.QuarantinedItems ?? []
  const build = view.BuildApprovalItems ?? []
  const skip = view.SkipOutboxItems ?? []
  const proposals = view.PolicyProposals ?? []
  const bridge = view.BridgeOutboxItems ?? []
  const prActions = view.PRActions ?? []
  const design = view.DesignJudgmentItems ?? []

  const gates: GateRow[] = [
    { key: 'pr', gate: 'PR actions', pending: prActions.length, anchor: 'gate-pr' },
    { key: 'g1', gate: 'Gate 1 Admit', pending: quarantined.length, anchor: 'gate-1' },
    { key: 'g3', gate: 'Gate 3 Build', pending: build.length, anchor: 'gate-3' },
    { key: 'design', gate: 'Design Judgment', pending: design.length, anchor: 'gate-design' },
    {
      key: 'g56',
      gate: 'Gate 5/6 Replies & Close',
      pending: items.length + skip.length,
      anchor: 'gate-5',
    },
    { key: 'bridge', gate: 'Bridge', pending: bridge.length, anchor: 'gate-bridge' },
    { key: 'policy', gate: 'Policy', pending: proposals.length, anchor: 'gate-policy' },
  ]

  const gateColumns: DenseColumn<GateRow>[] = [
    { key: 'gate', header: 'Gate', width: 260, render: (r) => r.gate },
    {
      key: 'pending',
      header: 'Pending',
      width: 90,
      render: (r) => <span className="num">{r.pending}</span>,
    },
    {
      key: 'jump',
      header: 'Jump',
      width: 90,
      render: (r) =>
        r.pending > 0 ? <a href={safeLinkHref(`#${r.anchor}`, '#')}>jump ↓</a> : <span>—</span>,
    },
  ]

  const safetyRows: SafetyRow[] = [
    {
      key: 'auth',
      item: 'Human Auth',
      state: (
        <Badge tone={view.HumanAuthenticated ? 'ok' : 'warn'}>
          {view.HumanAuthenticated ? 'Unlocked' : 'Locked'}
        </Badge>
      ),
      detail: (
        <>
          Host-signed browser session. Run on the host: <CmdCopy command={AUTH_COMMAND} />
        </>
      ),
    },
    {
      key: 'write',
      item: 'Write Mode',
      state: (
        <Badge tone={view.ReadOnly ? 'warn' : 'neutral'}>
          {view.ReadOnly ? 'Read-only' : 'Writable'}
        </Badge>
      ),
      detail: view.ReadOnly
        ? 'Hub started with --read-only; outbox actions are disabled.'
        : 'Hub accepts outbox actions from an unlocked session.',
    },
  ]

  const safetyColumns: DenseColumn<SafetyRow>[] = [
    { key: 'item', header: 'Session & Safety', width: 130, render: (r) => r.item },
    { key: 'state', header: 'State', width: 110, render: (r) => r.state },
    { key: 'detail', header: 'Detail', width: 260, render: (r) => r.detail },
  ]

  async function act(path: string, fields?: Record<string, string>) {
    if (!onAction) return
    setError(null)
    setBusy(path)
    try {
      await (fields ? onAction(path, fields) : onAction(path))
    } catch (e) {
      setError(e instanceof Error ? e.message : 'action failed')
    } finally {
      setBusy(null)
    }
  }

  const ticketLink = (displayID: string, ticketID: string) => (
    <Link className="ds-dp-canon" to={`/tickets/${displayID || ticketID}`}>
      {displayID || ticketID}
    </Link>
  )

  function actionButtons(opts: {
    approve: string
    reject?: string
    approveLabel: string
    rejectLabel?: string
    hideApprove?: boolean
    defer?: string
    deferLabel?: string
  }) {
    return (
      <span className="ds-actions">
        {opts.hideApprove ? null : (
          <button
            type="button"
            className="btn btn-approve"
            disabled={!canAct || busy !== null}
            title={canAct ? undefined : (lockedReason ?? undefined)}
            onClick={() => act(opts.approve)}
          >
            {opts.approveLabel}
          </button>
        )}
        {opts.defer ? (
          <button
            type="button"
            className="btn"
            disabled={!canAct || busy !== null}
            title={canAct ? undefined : (lockedReason ?? undefined)}
            onClick={() => act(opts.defer as string)}
          >
            {opts.deferLabel ?? 'Defer'}
          </button>
        ) : null}
        {opts.reject ? (
          <button
            type="button"
            className="btn btn-reject"
            disabled={!canAct || busy !== null}
            title={canAct ? undefined : (lockedReason ?? undefined)}
            onClick={() => act(opts.reject as string)}
          >
            {opts.rejectLabel}
          </button>
        ) : null}
        {!canAct && lockedReason ? (
          <span className="outbox-disabled-reason">{lockedReason}</span>
        ) : null}
      </span>
    )
  }

  function editAndPost(e: FormEvent<HTMLFormElement>, c: OutboxCommentItem) {
    e.preventDefault()
    const form = new FormData(e.currentTarget)
    const body = String(form.get('body') ?? '')
    if (body.trim() === '') {
      setError('Draft body cannot be empty.')
      return
    }
    const fields: Record<string, string> = { body }
    if (c.CanCloseIssue) {
      fields.close_issue_present = '1'
      fields.close_issue = form.get('close_issue') ? '1' : '0'
    }
    void act(`/v1/ui/outbox/${c.Ticket.id}/${c.Comment.id}/approve`, fields)
  }

  /** Shows an agent judgment request's action, requester, summary, and recommendation on a card. */
  function judgmentDetail(req: JudgmentRequest) {
    return (
      <span className="outbox-judgment" aria-label={`Judgment request ${req.id}`}>
        <Badge tone="neutral">{req.action === 'design' ? 'DESIGN' : 'BUILD'}</Badge>{' '}
        <strong>{req.id}</strong>
        {req.requester ? <> requested by {req.requester}</> : null}
        <span className="outbox-judgment-summary">{req.summary}</span>
        {req.recommendation ? (
          <span className="outbox-judgment-recommendation">
            Recommendation: {req.recommendation}
          </span>
        ) : null}
      </span>
    )
  }

  const lockedReason = !view.HumanAuthenticated
    ? 'Locked: run flapboard auth browser on the host to approve.'
    : view.ReadOnly
      ? 'Read-only: the hub was started with --read-only.'
      : null

  const sections: GateSection[] = [
    {
      id: 'gate-pr',
      label: 'PR Actions',
      title: `PR Actions (${prActions.length})`,
      count: prActions.length,
      empty: 'No PR actions waiting',
      body: (
        <>
          <p className="outbox-effect">
            Reject cancels the staged PR action; nothing is sent to GitHub.
          </p>
          <ul>
            {prActions.map((p) => (
              <li key={p.ID} className={p.Stale ? 'outbox-row outbox-row-stale' : 'outbox-row'}>
                <span className="outbox-row-target">
                  <strong>{p.Type}</strong> {p.DisplayID} {p.ExternalKey} <Badge>{p.Status}</Badge>
                  <span className="outbox-row-detail">
                    {p.Direction} · head {p.HeadSHAShort || 'no data'}
                  </span>
                  {p.Title ? <span className="outbox-row-detail">Title: {p.Title}</span> : null}
                  {p.Repo ? <span className="outbox-row-detail">Repo: {p.Repo}</span> : null}
                  {p.BaseBranch || p.HeadBranch ? (
                    <span className="outbox-row-detail">
                      {p.HeadBranch || 'no data'} → {p.BaseBranch || 'no data'}
                    </span>
                  ) : null}
                  {p.ReviewEvent ? (
                    <span className="outbox-row-detail">Review: {p.ReviewEvent}</span>
                  ) : null}
                  {p.MergeMethod ? (
                    <span className="outbox-row-detail">Merge: {p.MergeMethod}</span>
                  ) : null}
                  {p.Body ? <pre className="outbox-changes">{p.Body}</pre> : null}
                  <span className="outbox-row-detail">
                    <Link to={`/tickets/${p.DisplayID}`}>{p.DisplayID}</Link>
                    {safeExternalHref(p.ExternalURL) ? (
                      <>
                        {' '}
                        <a
                          href={safeExternalHref(p.ExternalURL)}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          {p.ExternalKey || 'external'}
                        </a>
                      </>
                    ) : null}
                  </span>
                  {p.Stale ? (
                    <span className="outbox-stale-notice" role="status">
                      Stale: the PR head moved since this action was proposed. Dismiss it, then
                      re-propose against the current head.
                    </span>
                  ) : null}
                </span>
                {actionButtons({
                  approve: `/v1/ui/outbox/pr-actions/${p.ID}/approve`,
                  reject: `/v1/ui/outbox/pr-actions/${p.ID}/reject`,
                  approveLabel: 'Approve PR Action',
                  rejectLabel: p.Stale ? 'Dismiss Stale Action' : 'Reject',
                  hideApprove: Boolean(p.Stale),
                })}
              </li>
            ))}
          </ul>
        </>
      ),
    },
    {
      id: 'gate-1',
      label: 'Gate 1 Inbound Admit',
      title: `Gate 1 · Inbound Admit (${quarantined.length})`,
      count: quarantined.length,
      empty: 'Nothing awaiting admit',
      body: (
        <>
          <p className="outbox-effect">
            Decline marks the quarantined ticket declined without admitting it to triage.
          </p>
          <ul>
            {quarantined.map((t) => (
              <li key={t.Ticket.id} className="outbox-row">
                <span className="outbox-row-target">
                  {ticketLink(t.DisplayID, t.Ticket.id)} {t.Ticket.title}
                  <span className="outbox-row-detail">
                    {t.Ticket.provenance || t.Ticket.reporter || 'provenance no data'}
                  </span>
                </span>
                {actionButtons({
                  approve: `/v1/ui/outbox/tickets/${t.Ticket.id}/admit`,
                  reject: `/v1/ui/outbox/tickets/${t.Ticket.id}/decline`,
                  approveLabel: 'Admit to Triage',
                  rejectLabel: 'Decline',
                })}
              </li>
            ))}
          </ul>
        </>
      ),
    },
    {
      id: 'gate-3',
      label: 'Gate 3 Build Approval',
      title: `Gate 3 · Build Approval (${build.length})`,
      count: build.length,
      empty: 'Nothing awaiting build approval',
      body: (
        <>
          <p className="outbox-effect">
            Decline marks the ticket declined without authorizing build work.
          </p>
          <ul>
            {build.map((t) => {
              const req = t.PendingBuildRequest ?? null
              const base = `/v1/ui/outbox/tickets/${t.Ticket.id}`
              return (
                <li key={t.Ticket.id} className="outbox-row">
                  <span className="outbox-row-target">
                    {ticketLink(t.DisplayID, t.Ticket.id)} {t.Ticket.title}
                    <span className="outbox-row-detail">
                      {t.Ticket.provenance || t.Ticket.reporter || 'provenance no data'}
                    </span>
                    {req ? judgmentDetail(req) : null}
                  </span>
                  {req
                    ? actionButtons({
                        approve: `${base}/judgment/${req.id}/approve`,
                        defer: `${base}/judgment/${req.id}/defer`,
                        reject: `${base}/judgment/${req.id}/decline`,
                        approveLabel: 'Approve Build',
                        rejectLabel: 'Decline',
                      })
                    : actionButtons({
                        approve: `${base}/approve-build`,
                        defer: `${base}/defer-build`,
                        reject: `${base}/decline-build`,
                        approveLabel: 'Approve Build',
                        rejectLabel: 'Decline',
                      })}
                </li>
              )
            })}
          </ul>
        </>
      ),
    },
    {
      id: 'gate-design',
      label: 'Design Judgment',
      title: `Design Judgment (${design.length})`,
      count: design.length,
      empty: 'No design judgment requests waiting',
      body: (
        <>
          <p className="outbox-effect" role="note">
            Approving design authorizes design and roadmap work only. It never grants build
            authority: the ticket stays in investigation until a separate build approval.
          </p>
          <ul>
            {design.map((d) => {
              const base = `/v1/ui/outbox/tickets/${d.Ticket.id}/judgment/${d.Request.id}`
              return (
                <li key={`${d.Ticket.id}-${d.Request.id}`} className="outbox-row">
                  <span className="outbox-row-target">
                    {ticketLink(d.DisplayID, d.Ticket.id)} {d.Ticket.title}
                    {judgmentDetail(d.Request)}
                  </span>
                  {actionButtons({
                    approve: `${base}/approve`,
                    defer: `${base}/defer`,
                    reject: `${base}/decline`,
                    approveLabel: 'Approve Design',
                    rejectLabel: 'Decline',
                  })}
                </li>
              )
            })}
          </ul>
        </>
      ),
    },
    {
      id: 'gate-5',
      label: 'Gate 5/6 Outbound Replies and Issue Close',
      title: `Gate 5/6 · Outbound Replies & Issue Close (${items.length + skip.length})`,
      count: items.length + skip.length,
      empty: 'No outbound replies waiting',
      body: (
        <>
          {items.length > 0 ? (
            <p className="outbox-effect">
              Reject converts the reply to an internal note; nothing is posted.
            </p>
          ) : null}
          <ul>
            {items.map((c) => (
              <li key={`${c.Ticket.id}-${c.Comment.id}`} className="outbox-row">
                <span className="outbox-row-target">
                  {ticketLink(c.DisplayID, c.Ticket.id)} · {c.Comment.author}: {c.Comment.body}{' '}
                  {c.IsFailed ? <Badge tone="danger">failed</Badge> : null}
                  <span className="outbox-row-detail">
                    {c.ExternalKind || 'external'} {c.ExternalKey || 'no linked issue'}
                  </span>
                </span>
                {actionButtons({
                  approve: `/v1/ui/outbox/${c.Ticket.id}/${c.Comment.id}/approve`,
                  reject: `/v1/ui/outbox/${c.Ticket.id}/${c.Comment.id}/reject`,
                  approveLabel:
                    c.CanCloseIssue && c.Comment.close_issue
                      ? 'Approve, Post & Close Issue'
                      : 'Approve & Post',
                  rejectLabel: 'Reject',
                })}
                <form
                  aria-label={`Edit and post ${c.DisplayID}`}
                  className="outbox-edit-form"
                  onSubmit={(e) => editAndPost(e, c)}
                >
                  <textarea
                    name="body"
                    aria-label={`Draft body for ${c.DisplayID}`}
                    defaultValue={c.Comment.body}
                    rows={3}
                    disabled={!canAct || busy !== null}
                  />
                  {c.CanCloseIssue ? (
                    <label>
                      <input
                        type="checkbox"
                        name="close_issue"
                        defaultChecked={Boolean(c.Comment.close_issue)}
                        disabled={!canAct || busy !== null}
                      />{' '}
                      Close {c.ExternalKey || 'linked issue'} when posted
                    </label>
                  ) : null}{' '}
                  <button
                    type="submit"
                    className="btn btn-primary"
                    disabled={!canAct || busy !== null}
                  >
                    Edit &amp; Post
                  </button>
                </form>
              </li>
            ))}
            {skip.map((t) => (
              <li key={t.Ticket.id} className="outbox-row">
                <span className="outbox-row-target">
                  {ticketLink(t.DisplayID, t.Ticket.id)} {t.Ticket.title}
                </span>
                {actionButtons({
                  approve: `/v1/ui/outbox/tickets/${t.Ticket.id}/skip`,
                  approveLabel: 'Skip Outbox',
                })}
              </li>
            ))}
          </ul>
        </>
      ),
    },
    {
      id: 'gate-bridge',
      label: 'Bridge Outbox',
      title: `Bridge Outbox (${bridge.length})`,
      count: bridge.length,
      empty: 'No bridge payloads held',
      body: (
        <>
          <p className="outbox-effect">
            Reject discards the staged bridge payload; nothing is synced.
          </p>
          <ul>
            {bridge.map((b) => (
              <li key={b.Item.id} className="outbox-row">
                <span className="outbox-row-target">
                  {b.Item.bridge} · {b.Item.direction} · {b.TicketCount} tickets
                  <span className="outbox-row-detail">
                    {b.LocalProjects && b.LocalProjects.length > 0
                      ? `local: ${b.LocalProjects.join(', ')}`
                      : 'local projects no data'}
                  </span>
                </span>
                {actionButtons({
                  approve: `/v1/ui/outbox/bridge/${b.Item.id}/approve`,
                  reject: `/v1/ui/outbox/bridge/${b.Item.id}/reject`,
                  approveLabel: 'Approve',
                  rejectLabel: 'Reject',
                })}
              </li>
            ))}
          </ul>
        </>
      ),
    },
    {
      id: 'gate-policy',
      label: 'Policy Change Proposals',
      title: `Policy Change Proposals (${proposals.length})`,
      count: proposals.length,
      empty: 'No policy proposals',
      body: (
        <>
          <p className="outbox-effect">
            Reject closes the proposal without changing active policy.
          </p>
          <ul>
            {proposals.map((p) => (
              <li key={p.Proposal.id} className="outbox-row">
                <span className="outbox-row-target">
                  {p.Proposal.title} · proposed by {p.Proposal.proposed_by}
                  {p.Proposal.rationale ? (
                    <span className="outbox-row-detail">{p.Proposal.rationale}</span>
                  ) : null}
                  {p.ChangesJSON ? <pre className="outbox-changes">{p.ChangesJSON}</pre> : null}
                </span>
                {actionButtons({
                  approve: `/v1/ui/outbox/proposals/${p.Proposal.id}/approve`,
                  reject: `/v1/ui/outbox/proposals/${p.Proposal.id}/reject`,
                  approveLabel: 'Approve Proposal',
                  rejectLabel: 'Reject',
                })}
              </li>
            ))}
          </ul>
        </>
      ),
    },
  ]
  // Pending bands first, then the empty gates as one-line rows, then Session & Safety and the summary.
  const pendingFirst = [
    ...sections.filter((s) => s.count > 0),
    ...sections.filter((s) => s.count === 0),
  ]
  const compactSafety = view.HumanAuthenticated && !view.ReadOnly
  const unavailable: string[] = []
  if (view.CommentsUnavailable) unavailable.push('comments')
  if (view.TicketsUnavailable) unavailable.push('tickets')
  if (view.ProposalsUnavailable) unavailable.push('policy proposals')
  if (view.BridgeUnavailable) unavailable.push('bridge outbox')
  if (view.PRActionsUnavailable) unavailable.push('PR actions')
  if (view.JudgmentRequestsUnavailable) unavailable.push('judgment requests')
  return (
    <div className="ds-page outbox-page" aria-label="Outbox">
      <h1>Outbox</h1>
      <p>
        <Badge tone={view.HumanAuthenticated ? 'ok' : 'warn'}>
          {view.HumanAuthenticated ? 'Unlocked' : 'Locked'}
        </Badge>{' '}
        <Badge tone={view.ReadOnly ? 'warn' : 'neutral'}>
          {view.ReadOnly ? 'Read-only' : 'Writable'}
        </Badge>{' '}
        <span>{view.TotalPending} pending</span>
      </p>
      {!view.HumanAuthenticated ? (
        <Notice tone="warn">
          <strong>Human approval locked:</strong> browser approvals need a host-signed session
          cookie. Run this on the host, then open the single-use link it prints:{' '}
          <CmdCopy command={AUTH_COMMAND} />
        </Notice>
      ) : null}
      {view.ReadOnly ? (
        <Notice tone="warn">
          <strong>Read-only mode:</strong> outbox actions are disabled because the hub was started
          with <code>--read-only</code>.
        </Notice>
      ) : null}
      {error ? <Notice tone="danger">{error}</Notice> : null}
      {unavailable.length > 0 ? (
        <Notice tone="warn">
          Could not read {unavailable.join(', ')}; counts may be incomplete.
        </Notice>
      ) : null}
      {pendingFirst.map((s) =>
        s.count > 0 ? (
          <section key={s.id} id={s.id} aria-label={s.label}>
            <Band title={s.title}>{s.body}</Band>
          </section>
        ) : (
          <section key={s.id} id={s.id} aria-label={s.label} className="outbox-gate-empty">
            <p>
              <strong>{s.label}</strong> <span>{s.empty}</span>
            </p>
          </section>
        ),
      )}
      <div className="outbox-pair">
        {compactSafety ? (
          <p className="outbox-safety-strip" aria-label="Session and safety strip">
            <strong>Session &amp; Safety:</strong> <Badge tone="ok">Unlocked</Badge>{' '}
            <Badge tone="neutral">Writable</Badge> hub accepts outbox actions from this session.
          </p>
        ) : (
          <Band title="Session & Safety">
            <DenseTable
              columns={safetyColumns}
              rows={safetyRows}
              rowKey={(r) => r.key}
              caption="Session and safety state"
            />
          </Band>
        )}
        <Band title="6-Gate Summary">
          <DenseTable
            columns={gateColumns}
            rows={gates}
            rowKey={(r) => r.key}
            caption="Gate summary"
          />
        </Band>
      </div>
    </div>
  )
}
/** Route container: loads /v1/ui/outbox and posts gate actions, then refetches the view. */
export function OutboxRoute() {
  const { data, error, loading, reload } = useUIView<OutboxView>('/v1/ui/outbox')
  return (
    <AppShell
      lines={NAV_LINES}
      sidebar={data?.Sidebar}
      station={{ dev: data?.DevMode, readOnly: data?.ReadOnly }}
      crumbs={[{ label: 'outbox' }]}
    >
      {loading && !data ? (
        <p role="status" aria-busy="true">
          Loading outbox…
        </p>
      ) : null}
      {error ? <Notice tone="danger">Outbox unavailable: {error}</Notice> : null}
      {data ? (
        <OutboxPage
          view={data}
          onAction={async (path, fields) => {
            await postUIAction(path, fields)
            // Hold busy until the refreshed view settles so action buttons stay disabled meanwhile.
            await reload()
          }}
        />
      ) : null}
    </AppShell>
  )
}
