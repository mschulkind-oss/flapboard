// View-model shapes served by GET /v1/ui/{outbox,surveys,roadmap,feedback}.
// The Go structs carry no json tags, so their top-level keys are PascalCase; nested model
// structs (ticket, comment, survey status, proposals, bridge items) use their json tags.

export interface TicketRef {
  id: string
  slug?: string
  project: string
  kind: string
  title: string
  status: string
  priority?: string
  reporter?: string
  trust?: string
  provenance?: string
  lifecycle_state?: string
  updated_at?: string
}

export interface CommentRef {
  id: string
  ticket_id: string
  author: string
  body: string
  visibility?: string
  external_state?: string
  external_url?: string
  close_issue?: boolean
  created_at?: string
}

export interface OutboxCommentItem {
  Ticket: TicketRef
  DisplayID: string
  Comment: CommentRef
  BodyHTML: string
  ExternalKey: string
  ExternalURL: string
  ExternalKind: string
  IsFailed: boolean
  CanCloseIssue: boolean
}

export interface OutboxGateTicket {
  Ticket: TicketRef
  DisplayID: string
  BodyHTML: string
  ExternalKey: string
  ExternalURL: string
  ExternalKind: string
}

export interface OutboxProposal {
  Proposal: {
    id: string
    project?: string
    title: string
    rationale?: string
    proposed_by: string
    status: string
  }
  ChangesJSON: string
}

export interface OutboxBridge {
  Item: {
    id: string
    bridge: string
    direction: string
    status: string
    last_error?: string
  }
  LocalProjects: string[] | null
  TicketCount: number
}

export interface PRActionCard {
  ID: string
  Type: string
  Status: string
  Body: string
  Actor: string
  Project: string
  TicketID: string
  DisplayID: string
  TicketTitle: string
  ExternalKey: string
  ExternalURL: string
  Direction: string
  HeadSHAShort: string
  Stale?: boolean
}

export interface OutboxView {
  CommentsUnavailable?: boolean
  TicketsUnavailable?: boolean
  ProposalsUnavailable?: boolean
  BridgeUnavailable?: boolean
  PRActionsUnavailable?: boolean
  HumanAuthenticated: boolean
  ReadOnly: boolean
  TotalPending: number
  Items: OutboxCommentItem[] | null
  QuarantinedItems: OutboxGateTicket[] | null
  BuildApprovalItems: OutboxGateTicket[] | null
  SkipOutboxItems: OutboxGateTicket[] | null
  PolicyProposals: OutboxProposal[] | null
  BridgeOutboxItems: OutboxBridge[] | null
  PRActions: PRActionCard[] | null
}
