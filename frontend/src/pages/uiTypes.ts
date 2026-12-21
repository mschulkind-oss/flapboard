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
  /** The ticket's pending build judgment request, attached to its Gate 3 card when present. */
  PendingBuildRequest?: JudgmentRequest | null
}

/** One agent judgment request (model.JudgmentRequest). Summary and recommendation are agent text. */
export interface JudgmentRequest {
  id: string
  action: 'build' | 'design'
  status: 'pending' | 'approved' | 'deferred' | 'declined'
  requester?: string
  summary: string
  recommendation?: string
  requested_at: string
  decided_by?: string
  decided_at?: string
  decision_note?: string
}

/** A pending design judgment request listed in its own /outbox section. */
export interface OutboxJudgmentItem {
  Ticket: TicketRef
  DisplayID: string
  Request: JudgmentRequest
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
  Pending?: boolean
  ReadOnly?: boolean
  Redirect?: string
  HeadSHA?: string
  CIStatus?: string
  SourceRef?: string
  ReviewEvent?: string
  MergeMethod?: string
  Repo?: string
  BaseBranch?: string
  HeadBranch?: string
  Title?: string
}

export interface OutboxView {
  CommentsUnavailable?: boolean
  TicketsUnavailable?: boolean
  ProposalsUnavailable?: boolean
  BridgeUnavailable?: boolean
  PRActionsUnavailable?: boolean
  HumanAuthenticated: boolean
  ReadOnly: boolean
  DevMode?: boolean
  Sidebar?: SidebarData | null
  TotalPending: number
  Items: OutboxCommentItem[] | null
  QuarantinedItems: OutboxGateTicket[] | null
  BuildApprovalItems: OutboxGateTicket[] | null
  SkipOutboxItems: OutboxGateTicket[] | null
  PolicyProposals: OutboxProposal[] | null
  BridgeOutboxItems: OutboxBridge[] | null
  PRActions: PRActionCard[] | null
  DesignJudgmentItems?: OutboxJudgmentItem[] | null
  JudgmentRequestsUnavailable?: boolean
}

export interface SurveyStatusRef {
  responded: string[] | null
  acked: string[] | null
  pending: string[] | null
  skipped?: string[] | null
}

export interface SurveyProgressView {
  RespondedCount: number
  AckedCount: number
  PendingCount: number
  SkippedCount: number
  TotalTargets: number
  RespondedPct: number
  AckedPct: number
  PendingPct: number
}

export interface SurveyListItemView {
  Ticket: TicketRef
  DisplayID: string
  SurveyStatus: SurveyStatusRef | null
  Progress: SurveyProgressView
  PreviewTargets: string[] | null
  RemainingTargets: number
}

export interface SurveysView {
  CommentsUnavailable?: boolean
  SelectedStatus: string
  ActiveCount: number
  PausedCount: number
  CompletedCount: number
  AllCount: number
  Surveys: SurveyListItemView[] | null
  ReadOnly: boolean
  DevMode?: boolean
  Sidebar?: SidebarData | null
}

export interface RoadmapEntry {
  Title: string
  RepoKey: string
  Section: string
  Milestone: string
  Priority: string
  Status: string
  Visibility: string
  TicketID: string
  NeedsRebind: boolean
}

export interface RoadmapDoc {
  RepoPath: string
  Title: string
  Visibility: string
  /** Indexed Markdown source; empty when none was synced. */
  Body?: string
}

export interface RoadmapSectionView {
  EntriesUnavailable?: boolean
  DocsUnavailable?: boolean
  SnapshotUnavailable?: boolean
  Slug: string
  DisplayName: string
  PublishedAt: string | null
  ContentHash: string
  Verification: { Status: string; VerifiedAt: string | null; Reason: string; SourceURL?: string }
  Entries: RoadmapEntry[] | null
  Docs: RoadmapDoc[] | null
}

export interface RoadmapView {
  SummariesUnavailable?: boolean
  EntriesUnavailable?: boolean
  DocsUnavailable?: boolean
  SnapshotsUnavailable?: boolean
  ProjectSlug: string
  Sections: RoadmapSectionView[] | null
  ReadOnly: boolean
  DevMode?: boolean
  /** Sidebar project lists the reader may see; the roadmap project picker reads them. */
  Sidebar?: {
    AdoptedProjects?: RoadmapProjectNav[] | null
    TopProjects?: RoadmapProjectNav[] | null
    OtherProjects?: RoadmapProjectNav[] | null
  } | null
}

export interface RoadmapProjectNav {
  Slug: string
  DisplayName: string
}

export interface GitHubStatusView {
  gh_installed: boolean
  gh_authenticated: boolean
  upstream_enabled: boolean
  ready: boolean
  read_only: boolean
  install_hint?: string
  auth_hint?: string
}

export interface FeedbackView {
  SummaryUnavailable?: boolean
  ExternalSummaryUnavailable?: boolean
  ExternalSummary: { source_count: number; open_count: number; total_count: number }
  TargetRepo: string
  FeedbackProject: string
  GitHubStatus: GitHubStatusView | null
  AllowSelfFeedback: boolean
  FallbackIssueURL: string
  DefaultTitle: string
  DefaultBody: string
  DefaultKind: string
  Kinds: string[] | null
  ReadOnly: boolean
  DevMode?: boolean
  Sidebar?: SidebarData | null
}

/** Build identity reported by the running hub (`internal/buildinfo.Info`). */
export interface BuildInfo {
  version: string
  commit: string
  dirty?: boolean
  build_time?: string
  web_bundle?: string
}

/** One project line in the sidebar (web.ProjectNavItem; counts are filed-for and filed-by). */
export interface ProjectNavItem {
  Slug: string
  DisplayName?: string
  Description?: string
  Repo?: string
  RepoURL?: string
  VantageURL?: string
  Keywords?: string[] | null
  MetaPairs?: Array<{ Key: string; Value: string }> | null
  OpenCount: number
  TotalCount: number
  OutgoingOpenCount?: number
  OutgoingTotalCount?: number
  FeedbackStyle?: string
  FeedbackStyleLabel?: string
  FeedbackStyleDesc?: string
  IsInbox?: boolean
}

/**
 * The sidebar every /v1/ui/* view model carries (web.SidebarData). Fields are optional because
 * the rail renders only what a payload provides; an `…Unavailable` flag means "no data", not 0.
 */
export interface SidebarData {
  InboxItem?: ProjectNavItem | null
  AdoptedProjects?: ProjectNavItem[] | null
  TopProjects?: ProjectNavItem[] | null
  OtherProjects?: ProjectNavItem[] | null
  AllOpenCount?: number
  AllTotalCount?: number
  OpenUnavailable?: boolean
  OutgoingUnavailable?: boolean
  ActiveSurveyCount?: number
  ActiveSurveyUnavailable?: boolean
  OutboxCount?: number
  OutboxUnavailable?: boolean
  RoadmapCount?: number
  RoadmapUnavailable?: boolean
  SurveysActive?: boolean
  OutboxActive?: boolean
  RoadmapActive?: boolean
  SelectedProj?: string
  VantageActive?: boolean
  HumanAuthenticated?: boolean
  HumanAuthOrigin?: string
  ExternalSummary?: { source_count: number; open_count: number; total_count: number }
  ExternalUnavailable?: boolean
  Build?: BuildInfo | null
}
