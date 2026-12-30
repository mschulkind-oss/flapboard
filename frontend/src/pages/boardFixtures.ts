import type {
  BoardRow,
  BoardView,
  ProjectSummary,
  SidingsView,
  Sparkline,
  TicketView,
} from '../api/types'

/** Shared fixtures for stories and tests. Values mirror the server's view-model shape. */

export function spark(values: number[]): Sparkline {
  const peak = Math.max(0, ...values)
  const n = values.length
  const step = n > 1 ? 120 / (n - 1) : 0
  const pts = values.map((v, i) => {
    const x = i * step
    const y = 24 - (peak ? (v / peak) * 20 : 0)
    return { x, y }
  })
  const line = pts
    .map((p, i) => `${i === 0 ? 'M' : 'L'} ${p.x.toFixed(1)} ${p.y.toFixed(1)}`)
    .join(' ')
  return {
    LinePath: line,
    AreaPath: `${line} L 120 28 L 0 28 Z`,
    Peak: peak,
    HasAny: peak > 0,
  }
}

export function ticket(over: Partial<TicketView> & { id: string; title: string }): TicketView {
  return {
    project: 'alpha',
    kind: 'bug',
    status: 'open',
    priority: 'normal',
    ...over,
  }
}

export function row(t: TicketView, over: Partial<BoardRow> = {}): BoardRow {
  return {
    Ticket: t,
    DisplayID: t.id,
    Snippet: '',
    CommentCount: 0,
    SurveyResponded: 0,
    SurveyTotal: 0,
    ReporterDisplay: 'agent',
    ExternalShortRef: '',
    ...over,
  }
}

export const BOARD_ROWS: BoardRow[] = [
  row(
    ticket({
      id: 'ALPHA-1',
      title: 'Board refresh stalls after reconnect',
      status: 'open',
      priority: 'high',
    }),
  ),
  row(
    ticket({
      id: 'ALPHA-2',
      title: 'Sparkline hover misaligned',
      status: 'in_progress',
      kind: 'task',
    }),
    {
      CommentCount: 3,
    },
  ),
  row(
    ticket({
      id: 'BETA-7',
      title: 'Export CSV of dispatch table',
      project: 'beta',
      kind: 'feature',
      status: 'triaged',
    }),
  ),
]

/** Outgoing dispatches: tickets the selected project filed into other lines (TARGET LINE). */
export const FILED_BY_ROWS: BoardRow[] = [
  row(
    ticket({
      id: 'BETA-9',
      title: 'Outgoing request to beta line',
      project: 'beta',
      status: 'open',
      priority: 'urgent',
      labels: ['cross-line'],
      topics: ['api-contract'],
    }),
    { ReporterDisplay: 'alpha' },
  ),
]

export const CLEARED_ROWS: BoardRow[] = [
  row(ticket({ id: 'ALPHA-0', title: 'Initial scaffold landed', status: 'resolved' })),
]

export const BOARD_VIEW: BoardView = {
  FlowUnavailable: false,
  ExternalSummaryUnavailable: false,
  CommentCountsUnavailable: false,
  RecentlyClearedUnavailable: false,
  Flow: {
    Unavailable: false,
    ActiveCount: 3,
    WaitingCount: 1,
    InboxOpen: 0,
    InTransitCount: 2,
    InProgressCount: 1,
    TriagedCount: 1,
    BlockedCount: 0,
    NeedsInfoCount: 0,
    HighUrgentCount: 1,
    OpenBugsCount: 1,
    DoneCount: 1,
    TotalCount: 4,
    PctWaiting: 25,
    PctInTransit: 50,
    PctBlocked: 0,
    PctDone: 25,
    WindowKey: '24h',
    WindowLabel: '24h',
    BucketUnit: 'hr',
    CreatedInWindow: 4,
    ClearedInWindow: 1,
    CreatedSparkline: spark([0, 1, 0, 2, 1, 0]),
    ClearedSparkline: spark([0, 0, 0, 1, 0, 0]),
    WaitingProjects: [{ Project: 'beta', OpenWaiting: 1, TotalFiled: 2 }],
  },
  Projects: ['alpha', 'beta'],
  Statuses: ['open', 'triaged', 'in_progress', 'resolved', 'closed'],
  Kinds: ['bug', 'feature', 'task'],
  SelectedProj: '',
  SelectedStatus: '',
  SelectedKind: '',
  Query: '',
  Tickets: BOARD_ROWS,
  RecentlyCleared: CLEARED_ROWS,
  TickerTickets: BOARD_ROWS,
  FiledByTickets: FILED_BY_ROWS,
  FiledByCount: FILED_BY_ROWS.length,
  ReadOnly: true,
  TotalCount: 4,
  ExternalSummary: { source_count: 1, open_count: 1, total_count: 2 },
}

export const BOARD_VIEW_EMPTY: BoardView = {
  ...BOARD_VIEW,
  Flow: {
    ...BOARD_VIEW.Flow,
    ActiveCount: 0,
    CreatedInWindow: 0,
    ClearedInWindow: 0,
    CreatedSparkline: spark([]),
    ClearedSparkline: spark([]),
    WaitingProjects: [],
  },
  Tickets: [],
  RecentlyCleared: [],
  TotalCount: 0,
}

export const SIDING_SOURCES: ProjectSummary[] = [
  {
    slug: 'vendor-kit',
    display_name: 'Vendor kit',
    repo: 'acme/vendor-kit',
    open_count: 2,
    total_count: 5,
  },
  { slug: 'partner-api', display_name: 'Partner API', open_count: 0, total_count: 1 },
]

export const SIDING_ROWS: BoardRow[] = [
  row(
    ticket({
      id: 'VENDOR-KIT-3',
      title: 'Upstream fails on Node 24',
      project: 'vendor-kit',
      kind: 'bug',
      status: 'open',
    }),
  ),
  row(
    ticket({
      id: 'PARTNER-API-1',
      title: 'Webhook retry window too short',
      project: 'partner-api',
      kind: 'feature',
      status: 'resolved',
    }),
  ),
]

export const SIDINGS_VIEW: SidingsView = {
  SourcesUnavailable: false,
  SummaryUnavailable: false,
  Sources: SIDING_SOURCES,
  SelectedSource: '',
  SelectedStatus: '',
  Query: '',
  Statuses: ['open', 'triaged', 'resolved', 'closed'],
  Tickets: SIDING_ROWS,
  Summary: { source_count: 2, open_count: 2, total_count: 6 },
  GitHubStatus: {
    gh_installed: true,
    gh_authenticated: true,
    upstream_enabled: true,
    ready: true,
    read_only: false,
  },
  MissingRepoSidings: [{ slug: 'partner-api', open_count: 0, total_count: 1 }],
  FallbackIssueURL: 'https://github.com/mschulkind-oss/flapboard/issues/new',
  ReadOnly: true,
}

export const SIDINGS_VIEW_EMPTY: SidingsView = {
  ...SIDINGS_VIEW,
  Sources: [],
  Tickets: [],
  Summary: { source_count: 0, open_count: 0, total_count: 0 },
  MissingRepoSidings: [],
}

/** A fresh store: no tickets have been filed yet, so the Dispatch band shows onboarding. */
export const BOARD_VIEW_FRESH: BoardView = {
  ...BOARD_VIEW_EMPTY,
  Flow: { ...BOARD_VIEW_EMPTY.Flow, ActiveCount: 0, TotalCount: 0 },
  TotalCount: 0,
}
