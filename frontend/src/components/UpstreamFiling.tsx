import { useState } from 'react'
import type { FormEvent } from 'react'
import { Badge, CmdCopy, Notice } from '../design-system'
import {
  composeUpstreamBody,
  normalizeGitHubRepo,
  prefilledIssueURL,
  shortSHA,
} from './upstreamFormat'
import type { PRActionCard as PRActionData } from '../pages/uiTypes'
import { getUIView, postUIAction } from '../pages/uiFetch'
import './UpstreamFiling.css'

/** GitHubStatusData mirrors githubsync.GitHubStatus JSON (snake_case keys). */
export interface GitHubStatusData {
  gh_installed: boolean
  gh_version?: string
  install_hint?: string
  gh_authenticated: boolean
  gh_user?: string
  auth_hint?: string
  upstream_enabled: boolean
  ready: boolean
  read_only: boolean
  siding?: string
}

/** UpstreamCommentOption mirrors web.UpstreamCommentOption (Go field names, no tags). */
export interface UpstreamCommentOption {
  ID: string
  Author: string
  Visibility: string
  Body: string
  Selected: boolean
}

/** Fields the filing and PR panels read from the ticket view model. */
export interface UpstreamViewFields {
  DisplayID: string
  Ticket: { id: string; project: string; body?: string }
  ShowFileOnGitHubPanel: boolean
  CanReviewUpstream: boolean
  SidingRepo: string
  UpstreamTitle: string
  UpstreamBody: string
  UpstreamComments: UpstreamCommentOption[] | null
  FallbackIssueURL: string
  GitHubStatus: GitHubStatusData | null
  ReadOnly: boolean
}

/** HostGuidance renders the copyable host commands for a not-yet-ready direct-filing setup. */
function HostGuidance({ status, project }: { status: GitHubStatusData; project: string }) {
  if (!status.gh_installed) {
    return (
      <>
        <p className="upstream-step">Install the GitHub CLI on this host:</p>
        <CmdCopy command={status.install_hint || 'brew install gh'} />
      </>
    )
  }
  if (!status.gh_authenticated) {
    return (
      <>
        <p className="upstream-step">Authenticate the GitHub CLI on this host:</p>
        <CmdCopy command="gh auth login" />
      </>
    )
  }
  return (
    <>
      <p className="upstream-step">Enable direct filing for this siding on the host:</p>
      <CmdCopy command={`flapboard github enable --siding ${project}`} />
    </>
  )
}

/** UpstreamFilingPanel: the ticket-scoped "File on GitHub…" disclosure for Siding tickets. */
export function UpstreamFilingPanel({
  view,
  onChanged,
}: {
  view: UpstreamViewFields
  onChanged?: () => void
}) {
  const project = view.Ticket.project
  // Each field is derived from the latest view until the user edits it; the edit slot holds the
  // user's value (null means untouched), so refreshes never clobber an in-progress draft.
  const [repoEdit, setRepoEdit] = useState<string | null>(null)
  const [titleEdit, setTitleEdit] = useState<string | null>(null)
  const [bodyEdit, setBodyEdit] = useState<string | null>(null)
  // Per-comment overrides from user toggles; comments without one keep their server default.
  const [toggles, setToggles] = useState<Map<string, boolean>>(() => new Map())
  // A manual Re-check result stands only until the view's GitHubStatus changes.
  const [recheckResult, setRecheckResult] = useState<{
    base: GitHubStatusData | null
    result: GitHubStatusData
  } | null>(null)
  const comments = view.UpstreamComments ?? []
  const chosen = comments.filter((c) => toggles.get(c.ID) ?? c.Selected)
  const repo = repoEdit ?? view.SidingRepo
  const title = titleEdit ?? view.UpstreamTitle
  const body =
    bodyEdit ??
    (toggles.size > 0
      ? composeUpstreamBody(
          view.Ticket.body ?? '',
          chosen.map((c) => ({ id: c.ID, author: c.Author, body: c.Body })),
        )
      : view.UpstreamBody)
  const status =
    recheckResult && recheckResult.base === view.GitHubStatus
      ? recheckResult.result
      : view.GitHubStatus
  const [recheckMsg, setRecheckMsg] = useState('')
  const [filing, setFiling] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [filed, setFiled] = useState(false)

  const canonical = normalizeGitHubRepo(repo)
  const openHref = prefilledIssueURL(repo, title, body)
  const canFile = view.CanReviewUpstream && !view.ReadOnly && canonical !== ''

  function toggleComment(id: string, on: boolean) {
    setToggles((prev) => new Map(prev).set(id, on))
  }

  async function recheck() {
    setRecheckMsg('Checking…')
    try {
      const next = await getUIView<GitHubStatusData>(
        `/v1/github/status?siding=${encodeURIComponent(project)}`,
      )
      setRecheckResult({ base: view.GitHubStatus, result: next })
      setRecheckMsg(next.ready ? 'Ready for direct filing.' : 'Still not ready.')
      if (next.ready) onChanged?.()
    } catch (e) {
      setRecheckMsg(e instanceof Error ? `Re-check failed: ${e.message}` : 'Re-check failed.')
    }
  }

  async function fileDirectly(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!canFile) return
    setError(null)
    setFiling(true)
    try {
      await postUIAction(
        `/v1/tickets/${encodeURIComponent(view.Ticket.id)}/upstream`,
        { repo: canonical, title, body, approved_by: 'human' },
        true,
      )
      setFiled(true)
      onChanged?.()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'filing failed')
    } finally {
      setFiling(false)
    }
  }

  return (
    <section className="inspector-section file-on-github" aria-label="File on GitHub">
      <details className="fog" id="file-on-github">
        <summary className="btn btn-muted fog-trigger">File on GitHub…</summary>
        <form className="fog-form" onSubmit={fileDirectly}>
          <p className="fog-lede">
            Opens a pre-filled new issue in your browser. Nothing is sent by Flapboard.
          </p>
          <label className="fog-field" htmlFor="fog-repo">
            Target repo
          </label>
          <input
            id="fog-repo"
            className="upstream-input"
            type="text"
            value={repo}
            placeholder="owner/repo"
            autoComplete="off"
            onChange={(e) => setRepoEdit(e.target.value)}
          />
          <label className="fog-field" htmlFor="fog-title">
            Title
          </label>
          <input
            id="fog-title"
            className="upstream-input"
            type="text"
            value={title}
            autoComplete="off"
            onChange={(e) => setTitleEdit(e.target.value)}
          />
          {comments.length > 0 ? (
            <fieldset className="upstream-comment-list">
              <legend className="fog-field">
                Include comments (internal notes excluded by default)
              </legend>
              {comments.map((c) => (
                <label key={c.ID} className="upstream-comment-opt">
                  <input
                    type="checkbox"
                    checked={toggles.get(c.ID) ?? c.Selected}
                    onChange={(e) => toggleComment(c.ID, e.target.checked)}
                  />
                  <span>
                    <strong>{c.ID}</strong> ({c.Visibility}
                    {c.Author ? ` · ${c.Author}` : ''})
                  </span>
                </label>
              ))}
            </fieldset>
          ) : null}
          <label className="fog-field" htmlFor="fog-body">
            Body
          </label>
          <textarea
            id="fog-body"
            className="outbox-edit-textarea"
            rows={8}
            value={body}
            onChange={(e) => setBodyEdit(e.target.value)}
          />
          {canonical === '' ? (
            <p className="fog-hint" id="fog-hint" role="status">
              Enter owner/repo to open a pre-filled GitHub issue
            </p>
          ) : null}
          <div className="fog-actions">
            {openHref ? (
              <a
                id="fog-open"
                className="btn btn-primary fog-open"
                href={openHref}
                target="_blank"
                rel="noopener noreferrer"
              >
                Open pre-filled in GitHub ↗
              </a>
            ) : (
              <a
                id="fog-open"
                className="btn btn-primary fog-open"
                aria-disabled="true"
                title="Enter a valid owner/repo first"
              >
                Open pre-filled in GitHub ↗
              </a>
            )}
          </div>
          <section className="fog-direct" aria-label="Create directly via host gh">
            <p className="fog-direct-lede">
              Or create directly via host <code>gh</code> and link back to this ticket.
            </p>
            {view.ReadOnly ? (
              <Notice tone="warn">
                <strong>Read-only mode:</strong> this hub was started with <code>--read-only</code>,
                so direct filing is disabled. Ask the host to restart the hub without it:{' '}
                <code>flapboard serve</code>
              </Notice>
            ) : null}
            {view.CanReviewUpstream ? (
              <div className="fog-direct-row">
                <button
                  type="submit"
                  className="btn btn-quiet fog-gh-create"
                  id="fog-gh-create"
                  disabled={!canFile || filing}
                >
                  Create via gh
                </button>
                {status?.gh_user ? (
                  <span className="fog-direct-note">
                    as <strong>{status.gh_user}</strong>
                  </span>
                ) : null}
                {canonical === '' ? (
                  <span className="fog-direct-note">Enter owner/repo to enable.</span>
                ) : null}
              </div>
            ) : status ? (
              <div className="fog-direct-row">
                <HostGuidance status={status} project={project} />
                <p className="fog-direct-reassure">
                  Manual per-ticket filing only; does not enable GitHub sync.
                </p>
                <div className="fog-direct-recheck">
                  <button
                    type="button"
                    className="btn btn-quiet github-recheck-btn"
                    onClick={recheck}
                  >
                    Re-check
                  </button>
                  <span className="github-recheck-msg" role="status">
                    {recheckMsg}
                  </span>
                </div>
              </div>
            ) : (
              <Notice tone="warn">GitHub host status is unavailable; direct filing is off.</Notice>
            )}
            {error ? <Notice tone="danger">{error}</Notice> : null}
            {filed ? <Notice tone="ok">Filed on GitHub.</Notice> : null}
          </section>
        </form>
      </details>
    </section>
  )
}

/** PRMetaStrip: direction, short head SHA, CI status and source ref for a PR-backed ticket. */
export function PRMetaStrip({
  direction,
  headSHA,
  ciStatus,
  sourceRef,
}: {
  direction?: string
  headSHA?: string
  ciStatus?: string
  sourceRef?: string
}) {
  if (!direction && !headSHA && !ciStatus && !sourceRef) return null
  const absent = <span className="pr-absent">&mdash;</span>
  return (
    <div className="pr-meta-row" aria-label="PR metadata">
      <div className="pr-micro-cell">
        <span className="pr-micro">DIRECTION</span>
        <span className="pr-micro-val">
          {direction ? (
            <span className={`pr-direction badge pr-direction-${direction}`} title="PR direction">
              {direction}
            </span>
          ) : (
            absent
          )}
        </span>
      </div>
      <div className="pr-micro-cell">
        <span className="pr-micro">HEAD SHA</span>
        <span className="pr-micro-val">
          {headSHA ? (
            <code className="pr-head-sha" title={headSHA}>
              {shortSHA(headSHA)}
            </code>
          ) : (
            absent
          )}
        </span>
      </div>
      <div className="pr-micro-cell">
        <span className="pr-micro">CI</span>
        <span className="pr-micro-val">
          {ciStatus ? <Badge tone={ciTone(ciStatus)}>{`CI ${ciStatus}`}</Badge> : absent}
        </span>
      </div>
      <div className="pr-micro-cell">
        <span className="pr-micro">SOURCE REF</span>
        <span className="pr-micro-val pr-source-ref" data-field="source_ref">
          {sourceRef ? <code className="source-ref">{sourceRef}</code> : absent}
        </span>
      </div>
    </div>
  )
}

function ciTone(status: string): 'ok' | 'danger' | 'warn' | 'neutral' {
  switch (status.toLowerCase()) {
    case 'success':
      return 'ok'
    case 'failure':
    case 'error':
      return 'danger'
    case 'pending':
      return 'warn'
    default:
      return 'neutral'
  }
}

const EDITABLE_TYPES = new Set(['reply', 'review', 'create_pr'])

/** PRActionCard: one pending or stale PR action with approve, edit-and-approve, and reject controls. */
function PRActionCardView({
  card,
  readOnly,
  onChanged,
}: {
  card: PRActionData
  readOnly: boolean
  onChanged: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const pending = card.Pending ?? card.Status === 'pending'
  const stale = card.Stale === true
  const canEdit = pending && !stale && EDITABLE_TYPES.has(card.Type)
  const canApprove = pending && !stale
  const showActions = pending || stale

  async function run(path: string, fields: Record<string, string> = {}) {
    setError(null)
    setBusy(true)
    try {
      await postUIAction(path, fields)
      onChanged()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'action failed')
    } finally {
      setBusy(false)
    }
  }

  const base = `/v1/ui/outbox/pr-actions/${encodeURIComponent(card.ID)}`
  const disabled = readOnly || busy

  return (
    <article
      className={`outbox-card pr-action-card${stale ? ' pr-action-stale' : ''}`}
      data-action-id={card.ID}
      data-head-sha={card.HeadSHA ?? ''}
    >
      <div className="outbox-card-head">
        <div className="outbox-card-title">
          <Badge tone="info">{`PR ${card.Type}`}</Badge>{' '}
          {card.Direction ? (
            <span className={`pr-direction badge pr-direction-${card.Direction}`}>
              {card.Direction}
            </span>
          ) : null}{' '}
          {card.HeadSHAShort ? (
            <code className="pr-head-sha" title={card.HeadSHA}>
              {card.HeadSHAShort}
            </code>
          ) : null}{' '}
          {card.CIStatus ? (
            <Badge tone={ciTone(card.CIStatus)}>{`CI ${card.CIStatus}`}</Badge>
          ) : null}{' '}
          <Badge>{card.Status}</Badge>
        </div>
      </div>
      {card.Actor ? (
        <p className="outbox-author">
          proposed by <strong>{card.Actor}</strong>
        </p>
      ) : null}
      {stale ? (
        <Notice tone="warn">
          Stale: the PR head moved since this action was proposed (head_sha_changed). Reject it,
          then re-propose against the current head.
        </Notice>
      ) : null}
      {card.ReviewEvent ? (
        <p className="pr-action-meta">
          review event: <code>{card.ReviewEvent}</code>
        </p>
      ) : null}
      {card.MergeMethod ? (
        <p className="pr-action-meta">
          merge method: <code>{card.MergeMethod}</code>
        </p>
      ) : null}
      {card.Type === 'create_pr' ? (
        <p className="pr-action-meta">
          branches: <code>{card.Repo}</code> {card.HeadBranch} → {card.BaseBranch}
          {card.Title ? ` · ${card.Title}` : ''}
        </p>
      ) : null}
      {card.ExternalURL ? (
        <p className="pr-action-source">
          <a href={card.ExternalURL} target="_blank" rel="noopener noreferrer">
            {card.ExternalKey || card.ExternalURL} ↗
          </a>
        </p>
      ) : null}
      {card.SourceRef ? (
        <p className="pr-action-source-ref">
          source_ref: <code className="source-ref">{card.SourceRef}</code>
        </p>
      ) : null}
      {card.Body ? <pre className="outbox-preview">{card.Body}</pre> : null}
      {canEdit ? (
        <details className="outbox-edit-details">
          <summary>Edit &amp; Approve</summary>
          <EditApproveForm
            defaultBody={card.Body}
            disabled={disabled}
            onSubmit={(body) => run(`${base}/approve`, { body })}
          />
        </details>
      ) : null}
      {showActions ? (
        <div className="outbox-actions">
          {canApprove ? (
            <button
              type="button"
              className="btn btn-approve"
              disabled={disabled}
              onClick={() => run(`${base}/approve`)}
            >
              Approve PR Action
            </button>
          ) : null}
          <button
            type="button"
            className="btn btn-muted btn-reject"
            disabled={disabled}
            onClick={() => run(`${base}/reject`)}
          >
            {stale ? 'Dismiss Stale Action' : 'Reject PR Action'}
          </button>
        </div>
      ) : null}
      {error ? <Notice tone="danger">{error}</Notice> : null}
    </article>
  )
}

function EditApproveForm({
  defaultBody,
  disabled,
  onSubmit,
}: {
  defaultBody: string
  disabled: boolean
  onSubmit: (body: string) => void
}) {
  const [body, setBody] = useState(defaultBody)
  return (
    <form
      className="outbox-action-form"
      onSubmit={(e) => {
        e.preventDefault()
        onSubmit(body)
      }}
    >
      <textarea
        name="body"
        rows={6}
        aria-label="Edited body"
        value={body}
        disabled={disabled}
        onChange={(e) => setBody(e.target.value)}
      />
      <button type="submit" className="btn btn-approve" disabled={disabled}>
        Approve edited body
      </button>
    </form>
  )
}

/** PRActionsPanel lists the ticket's PR actions; read-only hubs and unavailable data stay honest. */
export function PRActionsPanel({
  actions,
  unavailable,
  readOnly,
  onChanged,
}: {
  actions: PRActionData[] | null
  unavailable?: boolean
  readOnly: boolean
  onChanged: () => void
}) {
  if (unavailable) {
    return <Notice tone="warn">PR actions are unavailable right now.</Notice>
  }
  const cards = actions ?? []
  if (cards.length === 0) return null
  return (
    <section className="outbox-section pr-actions-section" aria-label="PR actions">
      <h2 className="band-title">PR actions ({cards.length})</h2>
      <div className="outbox-list">
        {cards.map((c) => (
          <PRActionCardView key={c.ID} card={c} readOnly={readOnly} onChanged={onChanged} />
        ))}
      </div>
    </section>
  )
}
