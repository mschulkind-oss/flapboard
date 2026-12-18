import { useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { AppShell, Band, Badge, CmdCopy, DenseTable, EmptyState, Notice } from '../design-system'
import type { DenseColumn } from '../design-system'
import { NAV_LINES } from './nav'
import { postUIAction, useUIView } from './uiFetch'
import type { OutboxCommentItem, OutboxView } from './uiTypes'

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

  const gates: GateRow[] = [
    { key: 'pr', gate: 'PR actions', pending: prActions.length, anchor: 'gate-pr' },
    { key: 'g1', gate: 'Gate 1 Admit', pending: quarantined.length, anchor: 'gate-1' },
    { key: 'g3', gate: 'Gate 3 Build', pending: build.length, anchor: 'gate-3' },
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
      render: (r) => (r.pending > 0 ? <a href={`#${r.anchor}`}>jump ↓</a> : <span>—</span>),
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
    { key: 'item', header: 'Session & Safety', width: 180, render: (r) => r.item },
    { key: 'state', header: 'State', width: 140, render: (r) => r.state },
    { key: 'detail', header: 'Detail', width: 560, render: (r) => r.detail },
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

  function actionButtons(opts: {
    approve: string
    reject?: string
    approveLabel: string
    rejectLabel?: string
  }) {
    return (
      <span className="ds-actions">
        <button type="button" disabled={!canAct || busy !== null} onClick={() => act(opts.approve)}>
          {opts.approveLabel}
        </button>
        {opts.reject ? (
          <button
            type="button"
            disabled={!canAct || busy !== null}
            onClick={() => act(opts.reject as string)}
          >
            {opts.rejectLabel}
          </button>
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

  return (
    <main className="outbox-page" aria-label="Outbox">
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
          cookie. Run the command in Session &amp; Safety on the host and open the single-use link
          it prints.
        </Notice>
      ) : null}
      {view.ReadOnly ? (
        <Notice tone="warn">
          <strong>Read-only mode:</strong> outbox actions are disabled because the hub was started
          with <code>--read-only</code>.
        </Notice>
      ) : null}
      {error ? <Notice tone="danger">{error}</Notice> : null}

      <Band title="Session & Safety">
        <DenseTable
          columns={safetyColumns}
          rows={safetyRows}
          rowKey={(r) => r.key}
          caption="Session and safety state"
        />
      </Band>

      <Band title="6-Gate Summary">
        <DenseTable
          columns={gateColumns}
          rows={gates}
          rowKey={(r) => r.key}
          caption="Gate summary"
        />
      </Band>

      <section id="gate-pr" aria-label="PR Actions">
        <Band title={`PR Actions (${prActions.length})`}>
          {prActions.length === 0 ? (
            <EmptyState title="No PR actions waiting" />
          ) : (
            <ul>
              {prActions.map((p) => (
                <li key={p.ID}>
                  <strong>{p.Type}</strong> {p.DisplayID} {p.ExternalKey} <Badge>{p.Status}</Badge>{' '}
                  {actionButtons({
                    approve: `/v1/ui/outbox/pr-actions/${p.ID}/approve`,
                    reject: `/v1/ui/outbox/pr-actions/${p.ID}/reject`,
                    approveLabel: 'Approve PR Action',
                    rejectLabel: 'Reject PR Action',
                  })}
                </li>
              ))}
            </ul>
          )}
        </Band>
      </section>

      <section id="gate-1" aria-label="Gate 1 Inbound Admit">
        <Band title={`Gate 1 · Inbound Admit (${quarantined.length})`}>
          {quarantined.length === 0 ? (
            <EmptyState title="Nothing awaiting admit" />
          ) : (
            <ul>
              {quarantined.map((t) => (
                <li key={t.Ticket.id}>
                  {t.DisplayID} {t.Ticket.title}{' '}
                  {actionButtons({
                    approve: `/v1/ui/outbox/tickets/${t.Ticket.id}/admit`,
                    reject: `/v1/ui/outbox/tickets/${t.Ticket.id}/decline`,
                    approveLabel: 'Admit to Triage',
                    rejectLabel: 'Decline',
                  })}
                </li>
              ))}
            </ul>
          )}
        </Band>
      </section>

      <section id="gate-3" aria-label="Gate 3 Build Approval">
        <Band title={`Gate 3 · Build Approval (${build.length})`}>
          {build.length === 0 ? (
            <EmptyState title="Nothing awaiting build approval" />
          ) : (
            <ul>
              {build.map((t) => (
                <li key={t.Ticket.id}>
                  {t.DisplayID} {t.Ticket.title}{' '}
                  {actionButtons({
                    approve: `/v1/ui/outbox/tickets/${t.Ticket.id}/approve-build`,
                    reject: `/v1/ui/outbox/tickets/${t.Ticket.id}/decline-build`,
                    approveLabel: 'Approve Build',
                    rejectLabel: 'Decline',
                  })}
                </li>
              ))}
            </ul>
          )}
        </Band>
      </section>

      <section id="gate-5" aria-label="Gate 5/6 Outbound Replies and Issue Close">
        <Band title={`Gate 5/6 · Outbound Replies & Issue Close (${items.length + skip.length})`}>
          {items.length === 0 && skip.length === 0 ? (
            <EmptyState title="No outbound replies waiting" />
          ) : null}
          <ul>
            {items.map((c) => (
              <li key={c.Comment.id}>
                {c.DisplayID} · {c.Comment.author}: {c.Comment.body}{' '}
                {c.IsFailed ? <Badge tone="danger">failed</Badge> : null}{' '}
                {actionButtons({
                  approve: `/v1/ui/outbox/${c.Ticket.id}/${c.Comment.id}/approve`,
                  reject: `/v1/ui/outbox/${c.Ticket.id}/${c.Comment.id}/reject`,
                  approveLabel:
                    c.CanCloseIssue && c.Comment.close_issue
                      ? 'Approve, Post & Close Issue'
                      : 'Approve & Post',
                  rejectLabel: 'Reject (Convert to Internal)',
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
                  <button type="submit" disabled={!canAct || busy !== null}>
                    Edit &amp; Post
                  </button>
                </form>
              </li>
            ))}
            {skip.map((t) => (
              <li key={t.Ticket.id}>
                {t.DisplayID} {t.Ticket.title}{' '}
                {actionButtons({
                  approve: `/v1/ui/outbox/tickets/${t.Ticket.id}/skip`,
                  approveLabel: 'Skip Outbox',
                })}
              </li>
            ))}
          </ul>
        </Band>
      </section>

      <section id="gate-bridge" aria-label="Bridge Outbox">
        <Band title={`Bridge Outbox (${bridge.length})`}>
          {bridge.length === 0 ? (
            <EmptyState title="No bridge payloads held" />
          ) : (
            <ul>
              {bridge.map((b) => (
                <li key={b.Item.id}>
                  {b.Item.bridge} · {b.Item.direction} · {b.TicketCount} tickets{' '}
                  {actionButtons({
                    approve: `/v1/ui/outbox/bridge/${b.Item.id}/approve`,
                    reject: `/v1/ui/outbox/bridge/${b.Item.id}/reject`,
                    approveLabel: 'Approve',
                    rejectLabel: 'Reject',
                  })}
                </li>
              ))}
            </ul>
          )}
        </Band>
      </section>

      <section id="gate-policy" aria-label="Policy Change Proposals">
        <Band title={`Policy Change Proposals (${proposals.length})`}>
          {proposals.length === 0 ? (
            <EmptyState title="No policy proposals" />
          ) : (
            <ul>
              {proposals.map((p) => (
                <li key={p.Proposal.id}>
                  {p.Proposal.title} · proposed by {p.Proposal.proposed_by}{' '}
                  {actionButtons({
                    approve: `/v1/ui/outbox/proposals/${p.Proposal.id}/approve`,
                    reject: `/v1/ui/outbox/proposals/${p.Proposal.id}/reject`,
                    approveLabel: 'Approve Proposal',
                    rejectLabel: 'Reject Proposal',
                  })}
                </li>
              ))}
            </ul>
          )}
        </Band>
      </section>
    </main>
  )
}

/** Route container: loads /v1/ui/outbox and posts gate actions, then refetches the view. */
export function OutboxRoute() {
  const { data, error, loading, reload } = useUIView<OutboxView>('/v1/ui/outbox')
  return (
    <AppShell lines={NAV_LINES}>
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
            reload()
          }}
        />
      ) : null}
    </AppShell>
  )
}
