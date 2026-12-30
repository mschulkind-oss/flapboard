import { useState } from 'react'
import { Badge, CmdCopy, ReplyPill } from '../design-system'
import { safeLinkHref } from '../api/safeUrl'
import { ActorLink } from './ActorLink'
import { MarkdownView, type ProjectDirectory } from './MarkdownView'
import { RelativeTime } from './RelativeTime'
import './CommentThread.css'

/** CommentData mirrors model.Comment JSON (snake_case fields). */
export interface CommentData {
  id: string
  ticket_id?: string
  parent_id?: string
  author: string
  to?: string[]
  body: string
  resolved?: boolean
  resolved_by?: string
  resolved_at?: string
  created_at: string
  visibility?: string
  external_state?: string
  external_url?: string
  provenance?: string
  trust?: string
  sensitivity?: string
  source_ref?: string
}

/** ThreadNode mirrors web.RenderedCommentNode JSON (Go field names, no tags). */
export interface ThreadNode {
  Comment: CommentData
  Children: ThreadNode[] | null
  Depth: number
  IsAuthor?: boolean
  IsOwner?: boolean
  External?: boolean
}

/** Indentation stops growing after this depth so deep threads stay readable. */
export const MAX_INDENT_DEPTH = 6
const INDENT_PX = 16

/**
 * OutboxTarget enables the inline External Outbox controls on pending public comments. Pass it
 * only for GitHub-sourced tickets, mirroring the Go ticket view. ReadOnly disables every action.
 */
export interface OutboxTarget {
  ticketId: string
  readOnly?: boolean
  onChanged?: () => void
}

/** isOutboxActionable matches the Go rule: public comments awaiting approval or failed to post. */
function isOutboxActionable(c: CommentData): boolean {
  return (
    c.visibility === 'public' &&
    (c.external_state === 'pending_approval' || c.external_state === 'failed')
  )
}

/** postOutboxAction calls the additive JSON outbox route; `body` is sent only for Edit & Post. */
async function postOutboxAction(
  ticketId: string,
  commentId: string,
  action: 'approve' | 'reject',
  body?: string,
): Promise<void> {
  const params = new URLSearchParams()
  if (body !== undefined) params.set('body', body)
  const url = `/v1/ui/outbox/${encodeURIComponent(ticketId)}/${encodeURIComponent(commentId)}/${action}`
  const res = await fetch(url, {
    method: 'POST',
    credentials: 'same-origin',
    headers: {
      Accept: 'application/json',
      'Content-Type': 'application/x-www-form-urlencoded',
    },
    body: params,
  })
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const j = (await res.json()) as { error?: string }
      if (j.error) msg = j.error
    } catch {
      // Non-JSON error bodies keep the status message.
    }
    throw new Error(msg)
  }
}

function OutboxControls({ comment, target }: { comment: CommentData; target: OutboxTarget }) {
  const readOnly = target.readOnly === true
  const [draft, setDraft] = useState(comment.body)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  async function run(action: 'approve' | 'reject', body?: string) {
    setBusy(true)
    setError(null)
    try {
      await postOutboxAction(target.ticketId, comment.id, action, body)
      target.onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Outbox action failed')
    } finally {
      setBusy(false)
    }
  }

  const disabled = readOnly || busy
  return (
    <div
      className="outbox-inline-panel"
      aria-label={`Pending External Outbox actions for ${comment.id}`}
    >
      {readOnly && (
        <div className="outbox-readonly-notice" role="status">
          <strong>Read-only mode:</strong> this hub was started with <code>--read-only</code>, so
          Outbox actions (Approve &amp; Post, Edit &amp; Post, Reject) are disabled. To act here,
          ask the host to restart it without <code>--read-only</code>:{' '}
          <CmdCopy command="flapboard serve" />
        </div>
      )}
      <div className="outbox-actions">
        <button
          type="button"
          className="btn btn-approve"
          disabled={disabled}
          onClick={() => run('approve')}
        >
          Approve &amp; Post
        </button>
        <details className="outbox-edit-details">
          <summary className="btn btn-muted">Edit &amp; Post</summary>
          <label className="outbox-edit-label">
            <span className="visually-hidden">Edited body for {comment.id}</span>
            <textarea
              className="outbox-edit-textarea"
              rows={5}
              value={draft}
              disabled={disabled}
              onChange={(e) => setDraft(e.target.value)}
            />
          </label>
          <button
            type="button"
            className="btn btn-approve"
            disabled={disabled}
            onClick={() => run('approve', draft)}
          >
            Save &amp; Post to GitHub
          </button>
        </details>
        <button
          type="button"
          className="btn btn-muted btn-reject"
          disabled={disabled}
          onClick={() => run('reject')}
        >
          Reject / Convert to Internal
        </button>
      </div>
      {error && (
        <p className="outbox-error" role="alert">
          {error}
        </p>
      )}
    </div>
  )
}

function CommentNode({
  node,
  parentCapped,
  external,
  projects,
  outbox,
}: {
  node: ThreadNode
  parentCapped: number
  external: boolean
  projects?: ProjectDirectory
  outbox?: OutboxTarget
}) {
  const c = node.Comment
  const depth = Math.max(0, node.Depth)
  const capped = Math.min(depth, MAX_INDENT_DEPTH)
  // Each li only adds the *difference* from its parent's capped depth, so the cumulative
  // offset of any node (sum of ancestor margins) equals capped * INDENT_PX and never grows
  // past MAX_INDENT_DEPTH.
  const ownMargin = Math.max(0, capped - parentCapped) * INDENT_PX
  const isPublic = c.visibility === 'public'
  const direct = (node.Children ?? []).length
  const total = countDescendants(node)
  const showOutbox = outbox !== undefined && isOutboxActionable(c)
  return (
    <li
      className="comment-node"
      id={`comment-${c.id}`}
      data-depth={depth}
      data-capped={depth > MAX_INDENT_DEPTH ? 'true' : undefined}
      data-indent-px={capped * INDENT_PX}
      style={{ marginLeft: ownMargin }}
    >
      <article
        className="comment"
        aria-label={`Comment ${c.id} by ${c.author}`}
        data-resolved={c.resolved ? 'true' : 'false'}
        data-visibility={external || c.visibility ? (isPublic ? 'public' : 'internal') : undefined}
      >
        <header className="comment-head">
          <span className="comment-meta">
            <a
              href={safeLinkHref(`#comment-${c.id}`, '#comments')}
              id={c.id}
              className="comment-id"
            >
              {c.id}
            </a>{' '}
            <ActorLink actor={c.author} className="comment-author" projects={projects} />
            {c.to && c.to.length > 0 && (
              <span className="comment-to"> → {c.to.map((t) => `@${t}`).join(' ')}</span>
            )}{' '}
            {c.resolved ? <Badge tone="ok">resolved</Badge> : null}{' '}
            {c.resolved && c.resolved_by ? (
              <span className="comment-resolved-by">{`resolved by ${c.resolved_by}`}</span>
            ) : null}{' '}
            {external || c.visibility ? (
              <Badge tone={isPublic ? 'info' : 'neutral'}>{isPublic ? 'public' : 'internal'}</Badge>
            ) : null}{' '}
            {node.IsAuthor && <Badge tone="neutral">OP</Badge>}{' '}
            {node.IsOwner && <Badge tone="neutral">owner</Badge>}
            {c.trust && <Badge tone="neutral">{`trust ${c.trust}`}</Badge>}{' '}
            {c.sensitivity && <Badge tone="warn">{`sensitivity ${c.sensitivity}`}</Badge>}
            {c.external_state && <Badge tone="info">{`GitHub ${c.external_state}`}</Badge>}
            {depth > MAX_INDENT_DEPTH && <span className="comment-depth-note"> depth {depth}</span>}
          </span>
          <span className="comment-time">
            <RelativeTime value={c.created_at} />
          </span>
        </header>
        <MarkdownView source={c.body} className="comment-body" projects={projects} />
        {c.source_ref && (
          <div className="comment-source-ref">
            source_ref: <code className="source-ref">{c.source_ref}</code>
          </div>
        )}
        {showOutbox && <OutboxControls comment={c} target={outbox} />}
        <footer className="comment-foot">
          <ReplyPill count={direct} />
          {total > direct && <span className="comment-desc"> {total} total below</span>}
        </footer>
      </article>
      {direct > 0 && (
        <ol className="comment-children" aria-label={`Replies to ${c.id}`}>
          {(node.Children ?? []).map((child) => (
            <CommentNode
              key={child.Comment.id}
              node={child}
              parentCapped={capped}
              external={external}
              projects={projects}
              outbox={outbox}
            />
          ))}
        </ol>
      )}
    </li>
  )
}

function countDescendants(node: ThreadNode): number {
  return (node.Children ?? []).reduce((n, c) => n + 1 + countDescendants(c), 0)
}

/**
 * CommentThread renders the branching discussion tree. Replies nest to any depth; the
 * cumulative horizontal indentation is capped at MAX_INDENT_DEPTH, and the true depth stays in
 * data-depth and a visible note.
 */
export function CommentThread({
  nodes,
  external = false,
  projects,
  outbox,
}: {
  nodes: ThreadNode[] | null | undefined
  external?: boolean
  projects?: ProjectDirectory
  outbox?: OutboxTarget
}) {
  if (!nodes || nodes.length === 0) {
    return <p className="comment-empty">No comments yet.</p>
  }
  return (
    <ol className="comment-thread" aria-label="Discussion">
      {nodes.map((n) => (
        <CommentNode
          key={n.Comment.id}
          node={n}
          parentCapped={0}
          external={external}
          projects={projects}
          outbox={outbox}
        />
      ))}
    </ol>
  )
}
