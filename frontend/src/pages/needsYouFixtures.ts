import type { BoardRow, BoardView } from '../api/types'

// Needs You strip fixtures mirror GET /v1/ui/board NeedsYou for the global Concourse, already in
// shared queue order: ranked ascending first, unranked last. ALPHA-3's requester is redacted.
export const NEEDS_YOU_ROWS: BoardRow[] = [
  {
    Ticket: {
      id: 'ALPHA-2',
      project: 'alpha',
      kind: 'question',
      title: 'Ship the beta cut?',
      status: 'open',
      priority: 'normal',
      request: { type: 'decision', requester: 'participant:rep', filed_at: '2026-12-01T10:00:00Z' },
      human_rank: 1,
      self_filed: true,
      all_dependencies_fulfilled: true,
    },
    DisplayID: 'ALPHA-2',
    Snippet: '',
    CommentCount: 0,
    SurveyResponded: 0,
    SurveyTotal: 0,
    ReporterDisplay: 'rep',
    ExternalShortRef: '',
  },
  {
    Ticket: {
      id: 'ALPHA-1',
      project: 'alpha',
      kind: 'question',
      title: 'Approve the schema change',
      status: 'open',
      priority: 'high',
      request: { type: 'approval', requester: 'participant:bot', filed_at: '2026-12-02T10:00:00Z' },
      human_rank: 2,
      self_filed: false,
      all_dependencies_fulfilled: false,
    },
    DisplayID: 'ALPHA-1',
    Snippet: '',
    CommentCount: 0,
    SurveyResponded: 0,
    SurveyTotal: 0,
    ReporterDisplay: 'bot',
    ExternalShortRef: '',
  },
  {
    Ticket: {
      id: 'ALPHA-3',
      project: 'alpha',
      kind: 'question',
      title: 'Unranked decision',
      status: 'open',
      priority: 'normal',
      request: { type: 'decision', requester: '', filed_at: '2026-12-03T10:00:00Z' },
      self_filed: false,
      all_dependencies_fulfilled: true,
    },
    DisplayID: 'ALPHA-3',
    Snippet: '',
    CommentCount: 0,
    SurveyResponded: 0,
    SurveyTotal: 0,
    ReporterDisplay: 'agent',
    ExternalShortRef: '',
  },
]

export const EMPTY_NEEDS_YOU: Partial<BoardView> = {
  NeedsYou: [],
  NeedsYouUnavailable: false,
}
