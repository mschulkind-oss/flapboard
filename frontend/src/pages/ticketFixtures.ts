import type { ThreadNode } from '../components/CommentThread'
import type { TicketView } from './TicketPage'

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
