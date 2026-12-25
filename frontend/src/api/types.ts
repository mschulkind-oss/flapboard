// Typed mirrors of the server view models returned by GET /v1/ui/board and GET /v1/ui/sidings.
// The Go structs carry no JSON tags, so their keys are the Go field names (PascalCase); nested
// model.* types use snake_case json tags. Fields the pages do not render are omitted.

/** Human request block (model.HumanRequest); the requester is redacted for viewers without access. */
export interface HumanRequestView {
  type: string
  requester?: string
  filed_at?: string
  latest_outcome?: string
}

export interface TicketView {
  id: string
  slug?: string
  project: string
  kind: string
  title: string
  status: string
  priority: string
  severity?: string
  labels?: string[] | null
  topics?: string[]
  reporter?: string
  created_at?: string
  updated_at?: string
  /** Present only on request tickets. */
  request?: HumanRequestView | null
  /** Needs You rank; absent when unranked. Zero and negative are valid ranks. */
  human_rank?: number
  self_filed?: boolean
  all_dependencies_fulfilled?: boolean
  context?: Record<string, string> | null
  external_ref?: {
    adapter?: string
    kind?: string
    key?: string
    url?: string
    state?: string
    direction?: string
    head_sha?: string
  } | null
}

export interface BoardRow {
  Ticket: TicketView
  DisplayID: string
  Snippet: string
  CommentCount: number
  SurveyResponded: number
  SurveyTotal: number
  ReporterDisplay: string
  ExternalShortRef: string
}

export interface SparkPoint {
  t: string
  v: number
  x: number
  y: number
}

export interface Sparkline {
  LinePath: string
  AreaPath: string
  Peak: number
  Width?: number
  Height?: number
  HasAny: boolean
  PointsJSON?: string
}

export interface WaitingProject {
  Project: string
  OpenWaiting: number
  TotalFiled: number
}

export interface FlowOverview {
  Unavailable: boolean
  ActiveCount: number
  WaitingCount: number
  InboxOpen: number
  InTransitCount: number
  InProgressCount: number
  TriagedCount: number
  BlockedCount: number
  NeedsInfoCount: number
  HighUrgentCount: number
  OpenBugsCount: number
  DoneCount: number
  TotalCount: number
  PctWaiting: number
  PctInTransit: number
  PctBlocked: number
  PctDone: number
  WindowKey: string
  WindowLabel: string
  BucketUnit: string
  CreatedInWindow: number
  ClearedInWindow: number
  CreatedSparkline: Sparkline
  ClearedSparkline: Sparkline
  WaitingProjects: WaitingProject[] | null
}

export interface ProjectSummary {
  slug: string
  display_name?: string
  description?: string
  repo?: string
  open_count: number
  total_count: number
}

export interface ExternalSummary {
  source_count: number
  open_count: number
  total_count: number
}

export interface ActiveSurveyStripItem {
  Ticket: TicketView
  DisplayID: string
  Progress: import('../pages/uiTypes').SurveyProgressView
  IsSponsor?: boolean
  TargetState?: string
  TargetStateClass?: string
}

export interface BoardView {
  /** The shell sidebar counts; the board publishes them so the rail stays live on this route. */
  Sidebar?: import('../pages/uiTypes').SidebarData | null
  FlowUnavailable: boolean
  ExternalSummaryUnavailable: boolean
  ActiveSurveysUnavailable?: boolean
  CommentCountsUnavailable: boolean
  RecentlyClearedUnavailable: boolean
  /** The Needs You queue could not be read; NeedsYou is then empty. */
  NeedsYouUnavailable?: boolean
  SelectedDetail?: import('../pages/uiTypes').ProjectNavItem | null
  Flow: FlowOverview
  Projects: string[] | null
  Statuses: string[] | null
  Kinds: string[] | null
  SelectedProj: string
  SelectedStatus: string
  SelectedKind: string
  SelectedPriority?: string
  SelectedSeverity?: string
  SelectedTopic?: string
  SelectedLabel?: string
  SelectedWindow?: string
  Query: string
  ActiveSurveys?: ActiveSurveyStripItem[] | null
  Tickets: BoardRow[] | null
  RecentlyCleared: BoardRow[] | null
  TickerTickets: BoardRow[] | null
  /** Needs You strip: the shared human-queue selector, ordered and read-gated. */
  NeedsYou?: BoardRow[] | null
  /** Single-project outgoing dispatches: tickets filed by the selected project into other lines. */
  FiledByTickets: BoardRow[] | null
  FiledByCount: number
  DevMode?: boolean
  ReadOnly: boolean
  TotalCount: number
  ExternalSummary: ExternalSummary
}

export interface SidingsView {
  SourcesUnavailable: boolean
  SummaryUnavailable: boolean
  Sources: ProjectSummary[] | null
  SelectedSource: string
  SelectedStatus: string
  Query: string
  Statuses: string[] | null
  Tickets: BoardRow[] | null
  Summary: ExternalSummary
  GitHubStatus?: { Configured?: boolean; Message?: string } | null
  MissingRepoSidings: ProjectSummary[] | null
  FallbackIssueURL: string
  ReadOnly: boolean
}
