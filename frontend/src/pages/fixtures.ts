import type { OutboxView } from './uiTypes'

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
