import type { ThreadNode } from '../components/CommentThread'
import type { TicketView } from './TicketPage'
import type { ProjectNavItem as ProjectNavItemData, SidebarData } from './uiTypes'
import type { PRActionCard } from './uiTypes'

const base = {
  id: 'FLAP-14',
  slug: 'ticket-page',
  project: 'flapboard',
  kind: 'feature',
  title: 'Build the ticket detail page',
  body: 'The ticket page shows **metadata**, a Markdown body, and [docs](https://example.com).',
  status: 'triaged',
  priority: 'high',
  reporter: 'alice',
  trust: 'trusted',
  provenance: 'human',
  created_at: '2026-12-17T10:00:00Z',
  updated_at: '2026-12-18T09:30:00Z',
}

const emptyProgress = {
  RespondedCount: 0,
  AckedCount: 0,
  PendingCount: 0,
  SkippedCount: 0,
  TotalTargets: 0,
  RespondedPct: 0,
  AckedPct: 0,
  PendingPct: 0,
}

/** baseView is a plain, fully-loaded ticket with no relationships, survey, or discussion. */
export const baseView: TicketView = {
  Ticket: base,
  DisplayID: 'FLAP-14',
  ProjectInfo: null,
  ProjectDirectoryJSON: '{}',
  SurveyStatus: null,
  SurveyProgress: emptyProgress,
  SurveyRespondedChips: null,
  SurveyFollowups: null,
  FromSurvey: null,
  DependsOnRefs: null,
  BlocksRefs: null,
  CommentCount: 0,
  CommentTree: null,
  ShowUpstreamSyncTip: false,
  ReadOnly: false,
  SidingRepo: '',
  ShowFileOnGitHubPanel: false,
  CanReviewUpstream: false,
  UpstreamTitle: '',
  UpstreamBody: '',
  UpstreamComments: null,
  FallbackIssueURL: '',
  GitHubStatus: null,
  PRActions: null,
}

export const activeView: TicketView = {
  ...baseView,
  Ticket: {
    ...base,
    proposed_priority: 'normal',
    priority: 'high',
    labels: ['ui'],
    topics: ['board'],
    aliases: ['FB-9'],
  },
  CommentCount: 1,
  CommentTree: [
    {
      Comment: {
        id: 'c1',
        author: 'alice',
        body: 'First note.',
        created_at: '2026-12-18T09:00:00Z',
        visibility: 'internal',
      },
      Children: null,
      Depth: 0,
    },
  ],
}

export const linkedView: TicketView = {
  ...baseView,
  FromSurvey: { ID: 'FLAP-2', DisplayID: 'FLAP-2-survey', Status: 'open', Title: 'Survey' },
  DependsOnRefs: [
    { id: 'FLAP-3', display_id: 'FLAP-3-api', project: 'flapboard', status: 'done', title: 'API' },
  ],
  BlocksRefs: [
    {
      id: 'FLAP-9',
      display_id: 'FLAP-9-x',
      project: 'flapboard',
      status: 'open',
      title: 'Downstream',
    },
  ],
  SurveyFollowups: [
    {
      Ticket: { ...base, id: 'FLAP-20', title: 'Follow-up', status: 'open' },
      DisplayID: 'FLAP-20-followup',
    },
  ],
  Ticket: {
    ...base,
    context: { survey: 'FLAP-2', docs: 'https://example.com/doc' },
  },
  ProjectInfo: {
    Slug: 'flapboard',
    DisplayName: 'Flapboard',
    Repo: 'owner/flapboard',
    RepoURL: 'https://github.com/owner/flapboard',
    VantageURL: 'https://vantage.example/flapboard',
  },
  ProjectDirectoryJSON: JSON.stringify({
    flapboard: {
      slug: 'flapboard',
      display_name: 'Flapboard',
      type: 'Concourse',
      board_url: '/?project=flapboard',
      open_count: 2,
      total_count: 4,
      topics: [],
    },
  }),
}

export const quarantinedView: TicketView = {
  ...baseView,
  Ticket: { ...base, lifecycle_state: 'quarantined', trust: 'untrusted', sensitivity: 'internal' },
}

/** thread builds a single reply chain: each node is one level deeper than its parent. */
function thread(depth: number, max: number): ThreadNode {
  const comment = {
    id: `c${depth}`,
    author: 'bob',
    body: `depth ${depth}`,
    created_at: '2026-12-18T10:00:00Z',
    visibility: 'internal',
  }
  return { Comment: comment, Children: depth < max ? [thread(depth + 1, max)] : null, Depth: depth }
}

export const deepThreadedView: TicketView = {
  ...baseView,
  CommentCount: 10,
  CommentTree: [
    {
      Comment: {
        id: 'c0',
        author: 'alice',
        body: 'root',
        created_at: '2026-12-18T09:00:00Z',
        visibility: 'internal',
      },
      Children: [thread(1, 10)],
      Depth: 0,
    },
  ],
}

export const surveyView: TicketView = {
  ...baseView,
  Ticket: { ...base, kind: 'question', targets: ['alpha', 'beta', 'gamma'] },
  SurveyStatus: { responded: ['alpha'], acked: ['beta'], pending: ['gamma'], skipped: [] },
  SurveyProgress: {
    RespondedCount: 1,
    AckedCount: 1,
    PendingCount: 1,
    SkippedCount: 0,
    TotalTargets: 3,
    RespondedPct: 33,
    AckedPct: 34,
    PendingPct: 33,
  },
  SurveyRespondedChips: [{ Project: 'alpha', CommentID: 'c2' }],
  ProjectDirectoryJSON: JSON.stringify({
    alpha: {
      slug: 'alpha',
      display_name: 'Alpha Platform',
      type: 'Concourse',
      description: 'Shared ingestion and scheduling services.',
      repo: 'owner/alpha',
      topics: ['ingest', 'scheduling'],
      open_count: 4,
      total_count: 12,
      board_url: '/?project=alpha',
    },
    beta: {
      slug: 'beta',
      display_name: 'Beta Siding',
      type: 'Siding',
      description: 'External feedback intake for the beta lane.',
      open_count: 2,
      total_count: 5,
      board_url: '/?project=beta',
    },
    gamma: {
      slug: 'gamma',
      display_name: 'gamma',
      type: 'Concourse',
      open_count: 0,
      total_count: 1,
      board_url: '/?project=gamma',
    },
  }),
}

export const emptySurveyView: TicketView = {
  ...baseView,
  SurveyStatus: { responded: [], acked: [], pending: [], skipped: [] },
  SurveyProgress: emptyProgress,
}

export const partialDependencyView: TicketView = {
  ...baseView,
  DependenciesUnavailable: true,
  DependsOnRefs: [
    { id: 'FLAP-3', display_id: 'FLAP-3-api', project: 'flapboard', status: 'done', title: 'API' },
    { id: '', display_id: '', project: '', status: '', title: '' },
  ],
  BlocksRefs: null,
}

export const syncTipView: TicketView = {
  ...baseView,
  ShowUpstreamSyncTip: true,
  Ticket: {
    ...base,
    external_ref: {
      adapter: 'github',
      kind: 'issue',
      key: 'owner/repo#42',
      url: 'https://github.com/owner/repo/issues/42',
      state: 'open',
    },
  },
}

export const longMetadataView: TicketView = {
  ...baseView,
  Ticket: {
    ...base,
    labels: Array.from({ length: 12 }, (_, i) => `label-${i}`),
    topics: ['board', 'ux', 'api'],
    watchers: ['alice', 'bob', 'carol', 'dave'],
    aliases: ['FB-1', 'FB-2'],
    body: Array.from({ length: 40 }, (_, i) => `Paragraph ${i + 1} of a long description.`).join(
      '\n\n',
    ),
  },
  CommentCount: 0,
}

/** sidingComments are two public comments and one internal note; only public ones start selected. */
const sidingComments = [
  { ID: 'c1', Author: 'alice', Visibility: 'public', Body: 'Repro on v2.', Selected: true },
  { ID: 'c2', Author: 'bob', Visibility: 'public', Body: 'Also on macOS.', Selected: true },
  {
    ID: 'c3',
    Author: 'carol',
    Visibility: 'internal',
    Body: 'Internal triage note.',
    Selected: false,
  },
]

const readyStatus = {
  gh_installed: true,
  gh_authenticated: true,
  gh_user: 'octocat',
  upstream_enabled: true,
  ready: true,
  read_only: false,
  siding: 'flapboard',
}

/** sidingView is a Siding ticket whose direct filing is ready for a human reviewer. */
export const sidingView: TicketView = {
  ...baseView,
  Ticket: {
    ...base,
    external_ref: { adapter: 'github', kind: 'issue', key: 'owner/repo#7', state: 'open' },
  },
  IsSidingTicket: true,
  SidingRepo: 'owner/repo',
  ShowFileOnGitHubPanel: true,
  CanReviewUpstream: true,
  UpstreamTitle: 'Build the ticket detail page',
  UpstreamBody:
    'Ticket body.\n\n---\n\nComment (c1 · alice):\nRepro on v2.\n\n---\n\nComment (c2 · bob):\nAlso on macOS.',
  UpstreamComments: sidingComments,
  FallbackIssueURL: '',
  GitHubStatus: readyStatus,
}

/** sidingReadOnlyView shows the ready panel with direct filing disabled by --read-only. */
export const sidingReadOnlyView: TicketView = {
  ...sidingView,
  ReadOnly: true,
  GitHubStatus: { ...readyStatus, read_only: true },
}

/** sidingNotInstalledView: gh is missing on the host, so the panel shows the install hint. */
export const sidingNotInstalledView: TicketView = {
  ...sidingView,
  CanReviewUpstream: false,
  GitHubStatus: {
    ...readyStatus,
    gh_installed: false,
    gh_authenticated: false,
    ready: false,
    install_hint: 'brew install gh',
    gh_user: '',
  },
}

/** sidingNotAuthenticatedView: gh is installed but not logged in. */
export const sidingNotAuthenticatedView: TicketView = {
  ...sidingView,
  CanReviewUpstream: false,
  GitHubStatus: { ...readyStatus, gh_authenticated: false, ready: false, gh_user: '' },
}

/** sidingNotEnabledView: gh is ready but direct filing is not enabled for this siding. */
export const sidingNotEnabledView: TicketView = {
  ...sidingView,
  CanReviewUpstream: false,
  GitHubStatus: { ...readyStatus, upstream_enabled: false, ready: false, gh_user: '' },
}

const prBase: PRActionCard = {
  ID: 'pra-1',
  Type: 'reply',
  Status: 'pending',
  Body: 'Thanks, reproduced on main.',
  Actor: 'agent:reviewer',
  Project: 'flapboard',
  TicketID: 'FLAP-14',
  DisplayID: 'FLAP-14',
  TicketTitle: 'Build the ticket detail page',
  ExternalKey: 'owner/repo#7',
  ExternalURL: 'https://github.com/owner/repo/pull/7',
  Direction: 'inbound',
  HeadSHAShort: 'abc1234',
  HeadSHA: 'abc1234def5678',
  CIStatus: 'success',
  SourceRef: 'github:owner/repo#7',
  Pending: true,
  Stale: false,
  ReadOnly: false,
}

/** prActionsView has a pending reply (editable), a pending merge-less review, and a stale action. */
export const prActionsView: TicketView = {
  ...baseView,
  Ticket: {
    ...base,
    external_ref: {
      adapter: 'github',
      kind: 'pr',
      key: 'owner/repo#7',
      state: 'open',
      direction: 'inbound',
      head_sha: 'abc1234def5678',
    },
    source_ref: 'github:owner/repo#7',
  },
  ShowFileOnGitHubPanel: false,
  PRActions: [
    prBase,
    { ...prBase, ID: 'pra-2', Type: 'review', Body: 'Looks good.', ReviewEvent: 'APPROVE' },
    {
      ...prBase,
      ID: 'pra-3',
      Type: 'merge',
      Body: '',
      Stale: true,
      HeadSHAShort: 'def9999',
      HeadSHA: 'def9999aaaa',
    },
  ],
}

/** prActionsReadOnlyView shows the same pending actions with every control disabled. */
export const prActionsReadOnlyView: TicketView = { ...prActionsView, ReadOnly: true }

const topLines: ProjectNavItemData[] = [
  {
    Slug: 'flapboard',
    DisplayName: 'Flapboard',
    OpenCount: 4,
    TotalCount: 5,
    OutgoingOpenCount: 1,
  },
  {
    Slug: 'beacon-cli',
    DisplayName: 'Beacon CLI',
    OpenCount: 0,
    TotalCount: 2,
    OutgoingOpenCount: 2,
  },
  {
    Slug: 'ops-tools',
    DisplayName: 'Ops Tools',
    OpenCount: 1,
    TotalCount: 1,
    OutgoingOpenCount: 0,
  },
]

const quietLines: ProjectNavItemData[] = [
  {
    Slug: 'archive-2025',
    DisplayName: 'Archive 2025',
    OpenCount: 0,
    TotalCount: 0,
    OutgoingOpenCount: 0,
  },
  {
    Slug: 'playground',
    DisplayName: 'Playground',
    OpenCount: 2,
    TotalCount: 2,
    OutgoingOpenCount: 0,
  },
]

/** populatedSidebar: every count read successfully; the operator is certified human. */
export const populatedSidebar: SidebarData = {
  InboxItem: {
    Slug: 'inbox',
    DisplayName: 'Inbox',
    OpenCount: 3,
    TotalCount: 3,
    OutgoingOpenCount: 0,
  },
  AdoptedProjects: topLines,
  TopProjects: topLines,
  OtherProjects: [],
  AllOpenCount: 7,
  AllTotalCount: 19,
  ActiveSurveyCount: 2,
  OutboxCount: 1,
  SurveysActive: false,
  OutboxActive: false,
  RoadmapActive: false,
  VantageActive: false,
  HumanAuthenticated: true,
  HumanAuthOrigin: '',
}

/** collapsedSidebar: more lines than the top set, so the rest collapse under "All lines". */
export const collapsedSidebar: SidebarData = {
  ...populatedSidebar,
  InboxItem: null,
  AdoptedProjects: [...topLines, ...quietLines],
  TopProjects: topLines,
  OtherProjects: quietLines,
}

/** unverifiedSidebar: unverified operator with a known origin, so the unlock command includes --url. */
export const unverifiedSidebar: SidebarData = {
  ...populatedSidebar,
  HumanAuthenticated: false,
  HumanAuthOrigin: 'https://flapboard.example.test',
  VantageActive: true,
}

/** unavailableSidebar: every backing read failed, so counts show "no data", never 0. */
export const unavailableSidebar: SidebarData = {
  ...populatedSidebar,
  OpenUnavailable: true,
  ActiveSurveyUnavailable: true,
  OutboxUnavailable: true,
}

/** shellActiveView is the ready ticket inside the full shell: populated lines, DEV mode. */
export const shellActiveView: TicketView = {
  ...activeView,
  DevMode: true,
  Sidebar: populatedSidebar,
}

/** shellCollapsedView shows the collapsed "All lines" set for the ticket's own project. */
export const shellCollapsedView: TicketView = {
  ...activeView,
  Sidebar: collapsedSidebar,
}

/** shellReadOnlyView is read-only and unverified, with Vantage docs active. */
export const shellReadOnlyView: TicketView = {
  ...activeView,
  ReadOnly: true,
  Sidebar: unverifiedSidebar,
}

/** shellUnavailableView exercises honest "no data" on every count. */
export const shellUnavailableView: TicketView = {
  ...activeView,
  Sidebar: unavailableSidebar,
}

const actorDirectoryJSON = JSON.stringify({
  flapboard: {
    slug: 'flapboard',
    display_name: 'Flapboard',
    type: 'Concourse',
    description: 'Ticket board and hub.',
    board_url: '/?project=flapboard',
    open_count: 2,
    total_count: 4,
    topics: ['board'],
  },
})

/** projectActorView: reporter is a project agent whose project is in the directory. */
export const projectActorView: TicketView = {
  ...baseView,
  Ticket: { ...base, reporter: 'project:flapboard/agent' },
  ProjectDirectoryJSON: actorDirectoryJSON,
}

/** unknownProjectActorView: reporter is a project agent absent from the directory. */
export const unknownProjectActorView: TicketView = {
  ...baseView,
  Ticket: { ...base, reporter: 'project:ghost/agent' },
  ProjectDirectoryJSON: actorDirectoryJSON,
}

/** humanReporterView: a plain human reporter, with no project directory entry. */
export const humanReporterView: TicketView = {
  ...baseView,
  Ticket: { ...base, reporter: 'human:matt' },
  ProjectDirectoryJSON: actorDirectoryJSON,
}

/** githubSyncedView: a GitHub-synced ticket whose context.author links to the author's profile. */
export const githubSyncedView: TicketView = {
  ...baseView,
  Ticket: {
    ...base,
    reporter: 'github:bridge',
    context: { author: '@octocat' },
    external_ref: {
      adapter: 'github',
      kind: 'issue',
      key: 'owner/flapboard#42',
      url: 'https://github.com/owner/flapboard/issues/42',
      state: 'open',
      direction: 'inbound',
    },
  },
  ProjectDirectoryJSON: actorDirectoryJSON,
}

/** localContextAuthorView: a non-GitHub ticket whose context.author must be ignored. */
export const localContextAuthorView: TicketView = {
  ...baseView,
  Ticket: { ...base, reporter: 'human:matt', context: { author: '@octocat' } },
  ProjectDirectoryJSON: actorDirectoryJSON,
}

/** actorWatchersView: watchers include a directory-known project actor and a plain human. */
export const actorWatchersView: TicketView = {
  ...baseView,
  Ticket: {
    ...base,
    watchers: ['project:flapboard/agent', 'human:matt', 'project:ghost/agent'],
  },
  ProjectDirectoryJSON: actorDirectoryJSON,
}

/** actorCommentView: comment authors include a directory-known project actor and a human. */
export const actorCommentView: TicketView = {
  ...baseView,
  CommentCount: 2,
  CommentTree: [
    {
      Comment: {
        id: 'c1',
        author: 'project:flapboard/agent',
        body: 'agent note',
        created_at: '2026-12-18T09:00:00Z',
        visibility: 'internal',
      },
      Children: null,
      Depth: 0,
    },
    {
      Comment: {
        id: 'c2',
        author: 'human:matt',
        body: 'human reply',
        created_at: '2026-12-18T09:05:00Z',
        visibility: 'internal',
      },
      Children: null,
      Depth: 0,
    },
  ],
  ProjectDirectoryJSON: actorDirectoryJSON,
}
