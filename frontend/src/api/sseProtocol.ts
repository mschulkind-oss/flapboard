/** Shared /v1/events protocol constants, used by the per-tab hook and the shared coordinator. */
/** LIVE while the /v1/events stream is open; RECONNECTING between a drop and the next open. */
export type LiveStatus = 'CONNECTING' | 'LIVE' | 'RECONNECTING'

/**
 * Named /v1/events types the server emits (`event: <type>`). EventSource only routes unnamed
 * frames to onmessage, so each of these needs its own listener or live refresh never fires.
 * `resync_required` tells the client its cursor fell behind; it also triggers a reload.
 */
export const LIVE_EVENT_TYPES = [
  /** `/ui/events` frames: the Go handler writes every live event as `event: change`. */
  'change',
  'attention.deferral_expired',
  'ticket.acked',
  'ticket.admitted',
  'ticket.all_dependencies_resolved',
  'ticket.build_approved',
  'ticket.build_deferred',
  'ticket.cleared',
  'ticket.created',
  'ticket.declined',
  'ticket.defect_verification_cleared',
  'ticket.defect_verified',
  'ticket.dependency_declined',
  'ticket.dependency_resolved',
  'ticket.dependency_unfulfilled',
  'ticket.judgment_decided',
  'ticket.judgment_requested',
  'ticket.merged',
  'ticket.triage_completed',
  'ticket.trust_changed',
  'ticket.moved',
  'ticket.outbox_skipped',
  'ticket.pr_action_executed',
  'ticket.pr_action_proposed',
  'ticket.pr_action_rejected',
  'ticket.response_recorded',
  'ticket.status_changed',
  'ticket.updated',
  'ticket.upstreamed',
  'ticket.watchers_changed',
  'comment.created',
  'comment.trust_changed',
  'comment.updated',
  'comment.resolved',
  'comment.reopened',
  'comment.rejected',
  'comment.published',
  'comment.publish_failed',
  'project.adopted',
  'project.updated',
  'policy.proposal.approved',
  'policy.proposal.created',
  'policy.proposal.rejected',
  'pr_action.failed',
  'pr_action.proposed',
  'pr_action.published',
  'pr_action.rejected',
  'pr_action.staled',
  'roadmap.key_vanished',
  'roadmap.rename_suspected',
  'store.reindexed',
  'resync_required',
] as const

/** Backoff schedule (ms) for reconnect attempts; the last value repeats. */
export const RECONNECT_DELAYS = [500, 1000, 2000, 5000, 10000]

export function reconnectDelay(attempt: number): number {
  const i = Math.min(Math.max(attempt, 0), RECONNECT_DELAYS.length - 1)
  return RECONNECT_DELAYS[i]
}
