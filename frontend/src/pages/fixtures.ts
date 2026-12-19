import type { FeedbackView, OutboxView, RoadmapView, SurveysView } from './uiTypes'

const ticket = (id: string, title: string, status = 'triaged', project = 'flapboard') => ({
  id,
  slug: title.toLowerCase().replace(/[^a-z0-9]+/g, '-'),
  project,
  kind: 'feature',
  title,
  status,
  priority: 'p2',
  reporter: 'external-user',
  trust: 'untrusted',
  updated_at: '2026-12-17T10:00:00Z',
})

export const outboxPopulated: OutboxView = {
  HumanAuthenticated: true,
  ReadOnly: false,
  TotalPending: 5,
  Items: [
    {
      Ticket: ticket('FB-12', 'Reply to sync report'),
      DisplayID: 'FB-12',
      Comment: {
        id: 'c3',
        ticket_id: 'FB-12',
        author: 'human',
        body: 'Thanks — fixed in the next release.',
        visibility: 'public',
        close_issue: true,
      },
      BodyHTML: '<p>Thanks — fixed in the next release.</p>',
      ExternalKey: 'GH-42',
      ExternalURL: 'https://github.com/example/flapboard/issues/42',
      ExternalKind: 'Issue',
      IsFailed: false,
      CanCloseIssue: true,
    },
  ],
  QuarantinedItems: [
    {
      Ticket: ticket('FB-20', 'Untrusted PR from new contributor', 'quarantined'),
      DisplayID: 'FB-20',
      BodyHTML: '',
      ExternalKey: 'GH-77',
      ExternalURL: 'https://github.com/example/flapboard/pull/77',
      ExternalKind: 'PR',
    },
  ],
  BuildApprovalItems: [
    {
      Ticket: ticket('FB-31', 'Add dark mode toggle to sidings'),
      DisplayID: 'FB-31',
      BodyHTML: '',
      ExternalKey: '',
      ExternalURL: '',
      ExternalKind: '',
    },
  ],
  SkipOutboxItems: [],
  PolicyProposals: [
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
  ],
  BridgeOutboxItems: [],
  PRActions: [],
}

export const outboxLocked: OutboxView = {
  ...outboxPopulated,
  HumanAuthenticated: false,
}

export const outboxEmpty: OutboxView = {
  HumanAuthenticated: true,
  ReadOnly: false,
  TotalPending: 0,
  Items: [],
  QuarantinedItems: [],
  BuildApprovalItems: [],
  SkipOutboxItems: [],
  PolicyProposals: [],
  BridgeOutboxItems: [],
  PRActions: [],
}

const surveyTicket = (id: string, title: string, status: string) => ticket(id, title, status)

export const surveysPopulated: SurveysView = {
  SelectedStatus: 'active',
  ActiveCount: 2,
  PausedCount: 1,
  CompletedCount: 1,
  AllCount: 4,
  ReadOnly: false,
  Surveys: [
    {
      Ticket: surveyTicket('SV-1', 'Which sync backend do you run?', 'open'),
      DisplayID: 'SV-1',
      SurveyStatus: {
        responded: ['alpha'],
        acked: ['beta'],
        pending: ['gamma', 'delta'],
        skipped: [],
      },
      Progress: {
        RespondedCount: 1,
        AckedCount: 1,
        PendingCount: 2,
        SkippedCount: 0,
        TotalTargets: 4,
        RespondedPct: 25,
        AckedPct: 25,
        PendingPct: 50,
      },
      PreviewTargets: ['alpha', 'beta', 'gamma'],
      RemainingTargets: 1,
    },
  ],
}

export const surveysEmpty: SurveysView = {
  SelectedStatus: 'paused',
  ActiveCount: 0,
  PausedCount: 0,
  CompletedCount: 0,
  AllCount: 0,
  ReadOnly: true,
  Surveys: [],
}

export const roadmapPopulated: RoadmapView = {
  ProjectSlug: 'flapboard',
  ReadOnly: false,
  Sidebar: {
    AdoptedProjects: [
      { Slug: 'flapboard', DisplayName: 'Flapboard' },
      { Slug: 'beta', DisplayName: 'Beta' },
    ],
    TopProjects: [],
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
        {
          Title: 'Ship Storybook workbench',
          RepoKey: 'flapboard',
          Section: 'Web UI',
          Milestone: 'v0.9',
          Priority: 'p1',
          Status: 'in_progress',
          Visibility: 'public',
          TicketID: 'FB-5',
          NeedsRebind: false,
        },
      ],
      Docs: [
        {
          RepoPath: 'docs/design/vite-react-storybook-web-ui.md',
          Title: 'Web UI design',
          Visibility: 'public',
          Body: '# Web UI design\n\nThe SPA renders JSON view models.',
        },
        { RepoPath: 'docs/design/surveys-ux.md', Title: 'Surveys UX', Visibility: 'public' },
      ],
    },
  ],
}

export const roadmapEmpty: RoadmapView = {
  ProjectSlug: '',
  ReadOnly: false,
  Sections: [],
}

export const feedbackReady: FeedbackView = {
  ExternalSummary: { source_count: 3, open_count: 2, total_count: 9 },
  TargetRepo: 'mschulkind-oss/flapboard',
  FeedbackProject: 'flapboard-feedback',
  GitHubStatus: {
    gh_installed: true,
    gh_authenticated: true,
    upstream_enabled: true,
    ready: true,
    read_only: false,
  },
  AllowSelfFeedback: true,
  FallbackIssueURL: 'https://github.com/mschulkind-oss/flapboard/issues/new?title=Idea',
  DefaultTitle: '',
  DefaultBody: '',
  DefaultKind: 'idea',
  Kinds: ['bug', 'feature', 'idea', 'question'],
  ReadOnly: false,
}

export const feedbackLocked: FeedbackView = {
  ...feedbackReady,
  ReadOnly: true,
  AllowSelfFeedback: false,
  FeedbackProject: '',
  GitHubStatus: { ...feedbackReady.GitHubStatus!, ready: false, gh_authenticated: false },
}

export const feedbackEmpty: FeedbackView = {
  ExternalSummary: { source_count: 0, open_count: 0, total_count: 0 },
  TargetRepo: '',
  FeedbackProject: '',
  GitHubStatus: null,
  AllowSelfFeedback: false,
  FallbackIssueURL: '',
  DefaultTitle: '',
  DefaultBody: '',
  DefaultKind: 'idea',
  Kinds: [],
  ReadOnly: false,
}
