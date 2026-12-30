import type { BoardRow, BoardView, ProjectSummary, SidingsView } from '../api/types'
import type { TicketView } from './TicketPage'
import { BOARD_VIEW, row, spark, ticket } from './boardFixtures'
import { deepThreadedView, linkedView, prActionsView } from './ticketFixtures'
import type {
  FeedbackView,
  OutboxView,
  PRActionCard,
  ProjectNavItem,
  RoadmapView,
  SidebarData,
  SurveysView,
  SurveyListItemView,
} from './uiTypes'
import { feedbackReady } from './fixtures'

/** Realistic fleet fixtures for the full-shell Storybook stories (design §11.4). */

const nav = (
  Slug: string,
  DisplayName: string,
  OpenCount: number,
  TotalCount: number,
  OutgoingOpenCount = 0,
  OutgoingTotalCount = 0,
): ProjectNavItem => ({
  Slug,
  DisplayName,
  OpenCount,
  TotalCount,
  OutgoingOpenCount,
  OutgoingTotalCount,
})

/** Twelve active lines with distinct counts and outgoing dispatches, plus six quiet lines. */
const TOP_PROJECTS: ProjectNavItem[] = [
  nav('flapboard', 'Flapboard', 14, 61, 3, 9),
  nav('relay-gateway', 'Relay gateway', 11, 44, 2, 6),
  nav('ledger-sync', 'Ledger sync', 9, 37, 1, 4),
  nav('mobile-app', 'Mobile app', 8, 29, 0, 0),
  nav('billing-core', 'Billing core', 7, 52, 2, 5),
  nav('search-index', 'Search index', 6, 23, 1, 3),
  nav('notify-hub', 'Notify hub', 5, 19, 0, 0),
  nav('auth-proxy', 'Auth proxy', 4, 31, 1, 2),
  nav('metrics-lake', 'Metrics lake', 4, 17, 0, 0),
  nav('docs-site', 'Docs site', 3, 26, 1, 1),
  nav('infra-kit', 'Infra kit', 2, 12, 0, 0),
  nav('partner-api', 'Partner API', 1, 8, 0, 0),
]

const OTHER_PROJECTS: ProjectNavItem[] = [
  nav('legacy-cli', 'Legacy CLI', 0, 14),
  nav('archive-tools', 'Archive tools', 0, 9),
  nav('sandbox', 'Sandbox', 0, 6),
  nav('vendor-kit', 'Vendor kit', 0, 5),
  nav('field-agent', 'Field agent', 0, 4),
  nav('lab-notes', 'Lab notes', 0, 3),
]

export const FLEET_SIDEBAR: SidebarData = {
  InboxItem: nav('inbox', 'Inbox', 3, 7),
  AdoptedProjects: TOP_PROJECTS,
  TopProjects: TOP_PROJECTS,
  OtherProjects: OTHER_PROJECTS,
  AllOpenCount: 74,
  AllTotalCount: 412,
  OpenUnavailable: false,
  ActiveSurveyCount: 4,
  ActiveSurveyUnavailable: false,
  OutboxCount: 11,
  OutboxUnavailable: false,
  RoadmapCount: 2,
  RoadmapUnavailable: false,
  SurveysActive: true,
  OutboxActive: true,
  RoadmapActive: true,
  VantageActive: true,
  HumanAuthenticated: true,
}

/** Sidebar with every count unavailable: the rail shows lines without numbers. */
export const FLEET_SIDEBAR_UNAVAILABLE: SidebarData = {
  ...FLEET_SIDEBAR,
  OpenUnavailable: true,
  ActiveSurveyUnavailable: true,
  OutboxUnavailable: true,
  RoadmapUnavailable: true,
  HumanAuthenticated: false,
}

// ---------------------------------------------------------------- board (dispatch)

interface DispatchSpec {
  id: string
  title: string
  project: string
  kind: string
  status: string
  priority: string
  severity?: string
  labels?: string[]
  topics?: string[]
  comments?: number
  snippet?: string
  survey?: [number, number]
  ext?: string
}

const DISPATCH: DispatchSpec[] = [
  {
    id: 'FLAP-101',
    title: 'Board refresh stalls after SSE reconnect on flaky Wi-Fi',
    project: 'flapboard',
    kind: 'bug',
    status: 'in_progress',
    priority: 'urgent',
    severity: 'blocker',
    labels: ['sse'],
    topics: ['board'],
    comments: 7,
    snippet: 'reconnect loop never re-arms the watcher',
    survey: [2, 3],
    ext: 'GH-412',
  },
  {
    id: 'RELAY-44',
    title: 'Retry storm after upstream 503 burst',
    project: 'relay-gateway',
    kind: 'bug',
    status: 'triaged',
    priority: 'high',
    severity: 'major',
    labels: ['retry'],
    comments: 3,
    snippet: 'backoff resets on every 503',
  },
  {
    id: 'LEDGER-18',
    title: 'Reconcile duplicate ledger entries during sync replay',
    project: 'ledger-sync',
    kind: 'bug',
    status: 'open',
    priority: 'high',
    severity: 'major',
    topics: ['sync'],
    comments: 2,
    ext: 'GH-390',
  },
  {
    id: 'MOB-7',
    title: 'Offline queue drops attachments larger than 4 MB',
    project: 'mobile-app',
    kind: 'bug',
    status: 'in_progress',
    priority: 'normal',
    severity: 'minor',
    comments: 1,
  },
  {
    id: 'BILL-203',
    title: 'Proration rounding differs between invoice preview and charge',
    project: 'billing-core',
    kind: 'bug',
    status: 'needs_info',
    priority: 'urgent',
    severity: 'blocker',
    labels: ['billing', 'money'],
    comments: 11,
    snippet: 'cents drift on mid-cycle upgrades',
    survey: [1, 4],
  },
  {
    id: 'SRCH-30',
    title: 'Index rebuild holds the write lock for the whole corpus',
    project: 'search-index',
    kind: 'task',
    status: 'triaged',
    priority: 'normal',
    severity: 'major',
    topics: ['perf'],
    comments: 4,
  },
  {
    id: 'NTFY-12',
    title: 'Digest email ignores the per-project mute setting',
    project: 'notify-hub',
    kind: 'bug',
    status: 'open',
    priority: 'low',
    severity: 'minor',
    comments: 0,
  },
  {
    id: 'AUTH-55',
    title: 'Token refresh races with logout and resurrects the session',
    project: 'auth-proxy',
    kind: 'bug',
    status: 'in_progress',
    priority: 'urgent',
    severity: 'blocker',
    labels: ['security'],
    comments: 9,
    snippet: 'refresh lands after revocation',
    survey: [3, 4],
  },
  {
    id: 'METR-9',
    title: 'Cardinality explosion from per-ticket histogram labels',
    project: 'metrics-lake',
    kind: 'task',
    status: 'open',
    priority: 'high',
    severity: 'major',
    comments: 2,
  },
  {
    id: 'DOCS-27',
    title: 'Quickstart omits the trusted-proxy header requirement',
    project: 'docs-site',
    kind: 'task',
    status: 'resolved',
    priority: 'normal',
    comments: 5,
    ext: 'GH-401',
  },
  {
    id: 'INFRA-6',
    title: 'Nightly backup job exits 0 when the bucket is unreachable',
    project: 'infra-kit',
    kind: 'bug',
    status: 'open',
    priority: 'high',
    severity: 'major',
    labels: ['ops'],
    comments: 1,
  },
  {
    id: 'PART-4',
    title: 'Feature request: bulk-resolve by project for partner webhooks',
    project: 'partner-api',
    kind: 'feature',
    status: 'triaged',
    priority: 'low',
    comments: 2,
    ext: 'GH-377',
  },
  {
    id: 'FLAP-118',
    title: 'Ticket graph overlaps the inspector below 1280 px wide viewports',
    project: 'flapboard',
    kind: 'bug',
    status: 'open',
    priority: 'normal',
    severity: 'minor',
    topics: ['ticket', 'layout'],
    comments: 2,
  },
  {
    id: 'RELAY-51',
    title: 'Expose per-route latency percentiles on the status endpoint',
    project: 'relay-gateway',
    kind: 'feature',
    status: 'open',
    priority: 'normal',
    comments: 0,
  },
  {
    id: 'LEDGER-22',
    title: 'Document the replay cursor format for operators',
    project: 'ledger-sync',
    kind: 'task',
    status: 'triaged',
    priority: 'low',
    comments: 1,
  },
  {
    id: 'BILL-210',
    title: 'Refund reason codes are free text; normalise to the enum',
    project: 'billing-core',
    kind: 'task',
    status: 'open',
    priority: 'normal',
    labels: ['billing'],
    comments: 3,
    survey: [0, 2],
  },
  {
    id: 'SRCH-33',
    title: 'Typo-tolerant search returns stale hits after a delete',
    project: 'search-index',
    kind: 'bug',
    status: 'in_progress',
    priority: 'high',
    severity: 'major',
    comments: 6,
    snippet: 'tombstones not applied to the fuzzy index',
  },
]

function dispatchRow(s: DispatchSpec): BoardRow {
  return row(
    ticket({
      id: s.id,
      title: s.title,
      project: s.project,
      kind: s.kind,
      status: s.status,
      priority: s.priority,
      severity: s.severity,
      labels: s.labels ?? [],
      topics: s.topics ?? [],
      reporter: 'agent',
      updated_at: '2026-12-18T09:30:00Z',
      external_ref: s.ext
        ? { adapter: 'github', kind: 'issue', url: `https://github.com/example/${s.ext}` }
        : null,
    }),
    {
      CommentCount: s.comments ?? 0,
      Snippet: s.snippet ?? '',
      SurveyResponded: s.survey?.[0] ?? 0,
      SurveyTotal: s.survey?.[1] ?? 0,
      ExternalShortRef: s.ext ?? '',
    },
  )
}

const DISPATCH_ROWS: BoardRow[] = DISPATCH.map(dispatchRow)

const WAITING_PROJECTS = [
  { Project: 'flapboard', OpenWaiting: 4, TotalFiled: 9 },
  { Project: 'relay-gateway', OpenWaiting: 3, TotalFiled: 6 },
  { Project: 'billing-core', OpenWaiting: 3, TotalFiled: 8 },
  { Project: 'auth-proxy', OpenWaiting: 2, TotalFiled: 5 },
  { Project: 'ledger-sync', OpenWaiting: 2, TotalFiled: 4 },
  { Project: 'search-index', OpenWaiting: 2, TotalFiled: 4 },
  { Project: 'mobile-app', OpenWaiting: 1, TotalFiled: 3 },
  { Project: 'notify-hub', OpenWaiting: 1, TotalFiled: 2 },
  { Project: 'metrics-lake', OpenWaiting: 1, TotalFiled: 2 },
  { Project: 'docs-site', OpenWaiting: 1, TotalFiled: 3 },
  { Project: 'infra-kit', OpenWaiting: 1, TotalFiled: 1 },
  { Project: 'partner-api', OpenWaiting: 1, TotalFiled: 1 },
]

const CLEARED = [
  row(
    ticket({
      id: 'DOCS-26',
      title: 'Publish the sidings upstream guide',
      project: 'docs-site',
      status: 'resolved',
    }),
  ),
]

export const FLEET_BOARD_VIEW: BoardView = {
  Sidebar: FLEET_SIDEBAR,
  FlowUnavailable: false,
  ExternalSummaryUnavailable: false,
  CommentCountsUnavailable: false,
  RecentlyClearedUnavailable: false,
  Flow: {
    ...BOARD_VIEW.Flow,
    ActiveCount: 17,
    WaitingProjects: WAITING_PROJECTS,
    CreatedSparkline: spark([1, 2, 0, 3, 2, 4, 1, 3]),
    ClearedSparkline: spark([0, 1, 0, 0, 2, 1, 0, 1]),
  },
  Projects: TOP_PROJECTS.map((p) => p.Slug),
  Statuses: ['open', 'triaged', 'in_progress', 'needs_info', 'resolved', 'closed'],
  Kinds: ['bug', 'feature', 'task', 'idea'],
  SelectedProj: '',
  SelectedStatus: '',
  SelectedKind: '',
  Query: '',
  Tickets: DISPATCH_ROWS,
  RecentlyCleared: CLEARED,
  TickerTickets: DISPATCH_ROWS.slice(0, 10),
  FiledByTickets: [],
  FiledByCount: 0,
  ReadOnly: false,
  TotalCount: 412,
  ExternalSummary: { source_count: 6, open_count: 9, total_count: 31 },
}

// ---------------------------------------------------------------- sidings

const SIDING_SOURCE_SPECS: ProjectSummary[] = [
  {
    slug: 'vendor-kit',
    display_name: 'Vendor kit',
    repo: 'acme/vendor-kit',
    open_count: 2,
    total_count: 5,
  },
  {
    slug: 'auth-proxy',
    display_name: 'Auth proxy',
    repo: 'acme/auth-proxy',
    open_count: 1,
    total_count: 6,
  },
  {
    slug: 'relay-gateway',
    display_name: 'Relay gateway',
    repo: 'acme/relay-gateway',
    open_count: 1,
    total_count: 4,
  },
  { slug: 'partner-api', display_name: 'Partner API', open_count: 0, total_count: 1 },
  { slug: 'field-agent', display_name: 'Field agent', open_count: 0, total_count: 2 },
]

const SIDING_TICKETS: BoardRow[] = [
  row(
    ticket({
      id: 'VENDOR-KIT-3',
      title: 'Upstream fails on Node 24',
      project: 'vendor-kit',
      kind: 'bug',
      status: 'open',
      priority: 'high',
    }),
    { ExternalShortRef: 'acme/vendor-kit#88', CommentCount: 3 },
  ),
  row(
    ticket({
      id: 'VENDOR-KIT-4',
      title: 'Lockfile drift breaks the vendored build',
      project: 'vendor-kit',
      kind: 'bug',
      status: 'triaged',
      priority: 'normal',
    }),
    { ExternalShortRef: 'acme/vendor-kit#91' },
  ),
  row(
    ticket({
      id: 'AUTH-PROXY-9',
      title: 'Session cookie missing SameSite on the callback',
      project: 'auth-proxy',
      kind: 'bug',
      status: 'in_progress',
      priority: 'urgent',
      severity: 'blocker',
    }),
    { ExternalShortRef: 'acme/auth-proxy#14', CommentCount: 8 },
  ),
  row(
    ticket({
      id: 'AUTH-PROXY-10',
      title: 'Expose the JWKS rotation timestamp',
      project: 'auth-proxy',
      kind: 'feature',
      status: 'open',
      priority: 'normal',
    }),
  ),
  row(
    ticket({
      id: 'RELAY-GATEWAY-2',
      title: 'Backpressure ignores the per-tenant queue cap',
      project: 'relay-gateway',
      kind: 'bug',
      status: 'open',
      priority: 'high',
    }),
    { ExternalShortRef: 'acme/relay-gateway#203' },
  ),
  row(
    ticket({
      id: 'PARTNER-API-1',
      title: 'Webhook retry window too short',
      project: 'partner-api',
      kind: 'feature',
      status: 'resolved',
      priority: 'low',
    }),
  ),
  row(
    ticket({
      id: 'FIELD-AGENT-5',
      title: 'Agent heartbeat drops during long builds',
      project: 'field-agent',
      kind: 'bug',
      status: 'triaged',
      priority: 'normal',
    }),
  ),
]

export const FLEET_SIDINGS_VIEW: SidingsView & { Sidebar?: SidebarData | null; DevMode?: boolean } =
  {
    Sidebar: FLEET_SIDEBAR,
    DevMode: false,
    SourcesUnavailable: false,
    SummaryUnavailable: false,
    Sources: SIDING_SOURCE_SPECS,
    SelectedSource: '',
    SelectedStatus: '',
    Query: '',
    Statuses: ['open', 'triaged', 'in_progress', 'resolved', 'closed'],
    Tickets: SIDING_TICKETS,
    Summary: { source_count: 5, open_count: 4, total_count: 18 },
    GitHubStatus: {
      gh_installed: true,
      gh_authenticated: true,
      upstream_enabled: true,
      ready: true,
      read_only: false,
    },
    MissingRepoSidings: [SIDING_SOURCE_SPECS[3], SIDING_SOURCE_SPECS[4]],
    FallbackIssueURL: 'https://github.com/mschulkind-oss/flapboard/issues/new',
    ReadOnly: false,
  }

// ---------------------------------------------------------------- surveys

function survey(
  id: string,
  title: string,
  status: string,
  responded: string[],
  acked: string[],
  pending: string[],
  skipped: string[],
): SurveyListItemView {
  const total = responded.length + acked.length + pending.length + skipped.length
  const pct = (n: number) => (total ? Math.round((n / total) * 100) : 0)
  return {
    Ticket: {
      id,
      project: 'flapboard',
      kind: 'question',
      title,
      status,
      priority: 'normal',
      updated_at: '2026-12-18T09:30:00Z',
    },
    DisplayID: id,
    SurveyStatus: { responded, acked, pending, skipped },
    Progress: {
      RespondedCount: responded.length,
      AckedCount: acked.length,
      PendingCount: pending.length,
      SkippedCount: skipped.length,
      TotalTargets: total,
      RespondedPct: pct(responded.length),
      AckedPct: pct(acked.length),
      PendingPct: pct(pending.length),
    },
    PreviewTargets: [...responded, ...acked, ...pending].slice(0, 3),
    RemainingTargets: pending.length,
  }
}

const SURVEYS: SurveyListItemView[] = [
  survey(
    'SV-1',
    'Which sync backend do you run in production?',
    'open',
    ['relay-gateway', 'ledger-sync'],
    ['billing-core'],
    ['search-index', 'mobile-app', 'notify-hub'],
    [],
  ),
  survey(
    'SV-2',
    'Do you rely on the legacy CLI JSON output?',
    'open',
    ['auth-proxy'],
    ['docs-site', 'infra-kit'],
    ['legacy-cli'],
    ['sandbox'],
  ),
  survey(
    'SV-3',
    'Preferred SLA for blocker triage?',
    'paused',
    ['flapboard', 'billing-core', 'auth-proxy'],
    [],
    [],
    [],
  ),
  survey(
    'SV-4',
    'Which metrics backend should the lake export to?',
    'completed',
    ['metrics-lake', 'infra-kit'],
    ['search-index'],
    [],
    ['archive-tools'],
  ),
]

export const FLEET_SURVEYS_VIEW: SurveysView = {
  SelectedStatus: 'active',
  ActiveCount: 2,
  PausedCount: 1,
  CompletedCount: 1,
  AllCount: 4,
  ReadOnly: false,
  Surveys: SURVEYS,
}

// ---------------------------------------------------------------- outbox

const pr = (over: Partial<PRActionCard> & Pick<PRActionCard, 'ID' | 'Type'>): PRActionCard => ({
  Status: 'pending',
  Body: '',
  Actor: 'agent',
  Project: 'flapboard',
  TicketID: 'FLAP-101',
  DisplayID: 'FLAP-101',
  TicketTitle: 'Board refresh stalls after SSE reconnect',
  ExternalKey: 'GH-412',
  ExternalURL: 'https://github.com/example/flapboard/pull/412',
  Direction: 'outbound',
  HeadSHAShort: 'a1b2c3d',
  ...over,
})

const gate = (id: string, title: string, project: string, status: string) => ({
  Ticket: {
    id,
    project,
    kind: 'bug',
    title,
    status,
    priority: 'normal',
    updated_at: '2026-12-18T09:30:00Z',
  },
  DisplayID: id,
  BodyHTML: '',
  ExternalKey: '',
  ExternalURL: '',
  ExternalKind: '',
})

const outboxComment = (id: string, title: string, body: string, failed = false) => ({
  Ticket: {
    id,
    project: 'relay-gateway',
    kind: 'bug',
    title,
    status: 'triaged',
    priority: 'normal',
  },
  DisplayID: id,
  Comment: {
    id: `${id}-c1`,
    ticket_id: id,
    author: 'human',
    body,
    visibility: 'public',
    close_issue: true,
  },
  BodyHTML: `<p>${body}</p>`,
  ExternalKey: `GH-${id.length * 37}`,
  ExternalURL: 'https://github.com/example/relay-gateway/issues/1',
  ExternalKind: 'Issue',
  IsFailed: failed,
  CanCloseIssue: true,
})

const POLICY: OutboxView['PolicyProposals'] = [
  {
    Proposal: {
      id: 'pol-1',
      project: 'flapboard',
      title: 'Require two reviewers for public replies',
      rationale: 'Avoid one-person public posts.',
      proposed_by: 'maintainer',
      status: 'pending',
    },
    ChangesJSON: '{}',
  },
  {
    Proposal: {
      id: 'pol-2',
      project: 'billing-core',
      title: 'Hold money-tagged tickets from auto-replies',
      rationale: 'Billing answers need a human.',
      proposed_by: 'agent',
      status: 'pending',
    },
    ChangesJSON: '{}',
  },
]

export const FLEET_OUTBOX_VIEW: OutboxView = {
  HumanAuthenticated: true,
  ReadOnly: false,
  TotalPending: 11,
  Items: [
    outboxComment(
      'RELAY-44',
      'Retry storm after upstream 503 burst',
      'Fixed in the next release; the backoff now resets only on success.',
    ),
    outboxComment(
      'LEDGER-18',
      'Reconcile duplicate ledger entries',
      'Reproduced and patched; replay is idempotent now.',
      true,
    ),
    outboxComment(
      'DOCS-27',
      'Quickstart omits trusted-proxy header',
      'Added the header requirement to the quickstart.',
    ),
  ],
  QuarantinedItems: [
    {
      Ticket: {
        id: 'FLAP-20',
        project: 'flapboard',
        kind: 'bug',
        title: 'Untrusted PR from new contributor',
        status: 'quarantined',
        priority: 'normal',
        reporter: 'external-user',
        trust: 'untrusted',
      },
      DisplayID: 'FLAP-20',
      BodyHTML: '',
      ExternalKey: 'GH-77',
      ExternalURL: 'https://github.com/example/flapboard/pull/77',
      ExternalKind: 'PR',
    },
    {
      Ticket: {
        id: 'AUTH-55',
        project: 'auth-proxy',
        kind: 'bug',
        title: 'Drive-by token-handling patch',
        status: 'quarantined',
        priority: 'urgent',
        reporter: 'external-user',
        trust: 'untrusted',
      },
      DisplayID: 'AUTH-55',
      BodyHTML: '',
      ExternalKey: 'GH-90',
      ExternalURL: 'https://github.com/example/auth-proxy/pull/90',
      ExternalKind: 'PR',
    },
  ],
  BuildApprovalItems: [
    gate('FLAP-31', 'Add dark mode toggle to sidings', 'flapboard', 'triaged'),
    gate('MOB-12', 'Adopt the new offline queue schema', 'mobile-app', 'triaged'),
  ],
  SkipOutboxItems: [gate('NTFY-12', 'Digest email ignores mute setting', 'notify-hub', 'open')],
  PolicyProposals: POLICY,
  BridgeOutboxItems: [],
  PRActions: [
    pr({
      ID: 'pra-1',
      Type: 'review',
      Body: 'Looks good after the backoff fix.',
      Stale: true,
      HeadSHAShort: 'def9999',
    }),
  ],
}

// ---------------------------------------------------------------- roadmap

const entry = (
  Title: string,
  Section: string,
  Milestone: string,
  Priority: string,
  Status: string,
  TicketID: string,
) => ({
  Title,
  RepoKey: 'flapboard',
  Section,
  Milestone,
  Priority,
  Status,
  Visibility: 'public',
  TicketID,
  NeedsRebind: false,
})

export const FLEET_ROADMAP_VIEW: RoadmapView = {
  ProjectSlug: 'flapboard',
  ReadOnly: false,
  Sidebar: {
    AdoptedProjects: TOP_PROJECTS.slice(0, 4).map((p) => ({
      Slug: p.Slug,
      DisplayName: p.DisplayName ?? p.Slug,
    })),
    TopProjects: TOP_PROJECTS.slice(0, 4).map((p) => ({
      Slug: p.Slug,
      DisplayName: p.DisplayName ?? p.Slug,
    })),
    OtherProjects: [],
  },
  Sections: [
    {
      Slug: 'flapboard',
      DisplayName: 'Flapboard',
      PublishedAt: '2026-12-16T09:00:00Z',
      ContentHash: 'sha256:9f2c1a',
      Verification: { Status: 'verified', VerifiedAt: '2026-12-16T09:05:00Z', Reason: '' },
      Entries: [
        entry('Ship Storybook workbench', 'Web UI', 'v0.9', 'p1', 'in_progress', 'FLAP-5'),
        entry(
          'Full-shell stories with fleet fixtures',
          'Web UI',
          'v0.9',
          'p1',
          'triaged',
          'FLAP-118',
        ),
        entry('Reviewed visual baselines', 'Web UI', 'v1.0', 'p2', 'open', 'FLAP-140'),
      ],
      Docs: [
        {
          RepoPath: 'docs/design/web-ui-parity-recovery.md',
          Title: 'Web UI parity recovery',
          Visibility: 'public',
          Body: '# Parity recovery\n\nDelivery 4 closes the verification gaps.',
        },
        { RepoPath: 'docs/design/surveys-ux.md', Title: 'Surveys UX', Visibility: 'public' },
      ],
    },
    {
      Slug: 'relay-gateway',
      DisplayName: 'Relay gateway',
      PublishedAt: '2026-12-15T12:00:00Z',
      ContentHash: 'sha256:44ab10',
      Verification: { Status: 'verified', VerifiedAt: '2026-12-15T12:04:00Z', Reason: '' },
      Entries: [
        entry('Per-route latency percentiles', 'Observability', 'v0.9', 'p2', 'open', 'RELAY-51'),
        entry(
          'Tenant queue caps enforced',
          'Reliability',
          'v0.9',
          'p1',
          'in_progress',
          'RELAY-GATEWAY-2',
        ),
      ],
      Docs: [
        { RepoPath: 'docs/relay/backpressure.md', Title: 'Backpressure', Visibility: 'public' },
      ],
    },
  ],
}

// ---------------------------------------------------------------- ticket

const LONG_BODY = Array.from(
  { length: 10 },
  (_, i) =>
    `Paragraph ${i + 1}. The board refresh path reconnects over SSE, re-arms the watcher, and replays missed events from the cursor. ${'Operators on flaky networks see the stall first. '.repeat(4)}`,
).join('\n\n')

/** Full-shell long-body ticket: dependencies, PR panels, threaded comments, and sidebar counts. */
export const FLEET_TICKET_VIEW: TicketView = {
  ...prActionsView,
  Ticket: { ...prActionsView.Ticket, body: LONG_BODY },
  DependsOnRefs: linkedView.DependsOnRefs,
  BlocksRefs: linkedView.BlocksRefs,
  CommentTree: deepThreadedView.CommentTree,
  CommentCount: 10,
  Sidebar: FLEET_SIDEBAR,
}

// ---------------------------------------------------------------- feedback

/** Full-shell feedback composer with populated delivery status and readiness. */
export const FLEET_FEEDBACK_VIEW: FeedbackView = {
  ...feedbackReady,
  ExternalSummary: { source_count: 6, open_count: 9, total_count: 31 },
}
