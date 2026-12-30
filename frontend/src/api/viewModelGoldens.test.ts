import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import process from 'node:process'
import { describe, expect, it } from 'vitest'
import type { BoardView, SidingsView } from './types'
import type { FeedbackView, OutboxView, RoadmapView, SurveysView } from '../pages/uiTypes'

// The Go suite (internal/web/view_golden_test.go) writes these fixtures from the same
// Renderer.WithViewSink path the server uses. Reading them here pins the TypeScript view types to
// the Go wire shape: a renamed or dropped field fails one side or the other.
const goldenDir = resolve(process.cwd(), '..', 'internal', 'web', 'testdata', 'view-models')

function golden<T = Record<string, unknown>>(name: string): T {
  return JSON.parse(readFileSync(resolve(goldenDir, `${name}.json`), 'utf8')) as T
}

describe('view-model goldens', () => {
  it('outbox golden carries every OutboxView key the page reads', () => {
    const view = golden<OutboxView>('outbox')
    for (const key of [
      'HumanAuthenticated',
      'ReadOnly',
      'TotalPending',
      'Items',
      'QuarantinedItems',
      'BuildApprovalItems',
      'SkipOutboxItems',
      'PolicyProposals',
      'BridgeOutboxItems',
      'PRActions',
    ] as const) {
      expect(view, key).toHaveProperty(key)
    }
  })

  it('external golden is typed as SidingsView and carries GitHubStatus with rate_limit.poller', () => {
    const view = golden<SidingsView>('external')
    expect(view).toHaveProperty('GitHubStatus')
    const status = view.GitHubStatus
    expect(status).not.toBeNull()
    const rateLimit = status?.rate_limit
    expect(rateLimit).toBeTruthy()
    const poller = rateLimit?.poller
    expect(poller).toBeDefined()
    expect(poller).toHaveProperty('running', true)
    expect(poller).toHaveProperty('cycles', 7)
    expect(poller).toHaveProperty('repos_tracked', 4)
    expect(poller).toHaveProperty('repos_idle', 2)
  })

  it('board golden is typed as BoardView and carries the flow, selection, and a populated row', () => {
    const view = golden<BoardView>('board')
    for (const key of [
      'Flow',
      'SelectedStatus',
      'ExternalSummary',
      'Tickets',
      'RecentlyCleared',
      'FiledByTickets',
      'FiledByCount',
      'TotalCount',
      'Sidebar',
    ] as const) {
      expect(view, key).toHaveProperty(key)
    }
    expect(view.SelectedStatus).toBe('open')
    expect(view.Flow).toHaveProperty('WaitingCount', 1)
    expect(view.Flow).toHaveProperty('DoneCount', 2)
    expect(view.ExternalSummary).toEqual({ source_count: 2, open_count: 1, total_count: 3 })
    const row = view.Tickets?.[0]
    expect(row).toBeDefined()
    expect(row?.DisplayID).toBe('TILLR-1')
    expect(row?.Ticket.id).toBe('TILLR-1')
    expect(row?.CommentCount).toBe(2)
    expect(row?.ReporterDisplay).toBe('octocat')
  })

  it('surveys golden is typed as SurveysView and carries a survey card with progress', () => {
    const view = golden<SurveysView>('surveys')
    expect(view.SelectedStatus).toBe('active')
    expect(view).toHaveProperty('AllCount', 1)
    expect(view).toHaveProperty('ActiveCount', 1)
    const item = view.Surveys?.[0]
    expect(item).toBeDefined()
    expect(item?.Ticket.id).toBe('TILLR-2')
    expect(item?.DisplayID).toBe('TILLR-2')
    expect(item?.SurveyStatus?.responded).toEqual(['flapboard'])
    expect(item?.SurveyStatus?.pending).toEqual(['tillr-lane'])
    expect(item?.Progress).toHaveProperty('TotalTargets', 2)
    expect(item?.Progress).toHaveProperty('RespondedPct', 50)
    expect(item?.PreviewTargets).toEqual(['flapboard', 'tillr-lane'])
    expect(item?.RemainingTargets).toBe(1)
  })

  it('roadmap golden is typed as RoadmapView and carries a section with entries and docs', () => {
    const view = golden<RoadmapView>('roadmap')
    expect(view.ProjectSlug).toBe('tillr')
    const section = view.Sections?.[0]
    expect(section).toBeDefined()
    expect(section?.Slug).toBe('tillr')
    expect(section?.PublishedAt).toBe('2026-12-30T03:00:00Z')
    expect(section?.Verification.Status).toBe('verified')
    expect(section?.Verification.VerifiedAt).toBe('2026-12-30T03:00:00Z')
    const entry = section?.Entries?.[0]
    expect(entry?.Title).toBe('Board filters')
    expect(entry?.TicketID).toBe('TILLR-1')
    const doc = section?.Docs?.[0]
    expect(doc?.RepoPath).toBe('docs/roadmap.md')
    expect(doc?.Body).toBe('# Roadmap\n')
  })

  it('feedback golden is typed as FeedbackView and carries the delivery target and GitHub status', () => {
    const view = golden<FeedbackView>('feedback')
    expect(view.TargetRepo).toBe('mschulkind-oss/flapboard')
    expect(view.FeedbackProject).toBe('flapboard-feedback')
    expect(view.DefaultKind).toBe('bug')
    expect(view.Kinds).toEqual(['bug', 'feature', 'idea', 'question'])
    expect(view.FallbackIssueURL).toBe('https://github.com/mschulkind-oss/flapboard/issues/new')
    expect(view.ExternalSummary).toEqual({ source_count: 2, open_count: 1, total_count: 3 })
    const status = view.GitHubStatus
    expect(status).not.toBeNull()
    expect(status).toHaveProperty('gh_installed', true)
    expect(status).toHaveProperty('gh_authenticated', true)
    expect(status).toHaveProperty('ready', true)
    expect(status).toHaveProperty('siding', 'flapboard')
  })

  it('ticket golden carries the TicketPageData keys the ticket page reads', () => {
    const view = golden('ticket')
    for (const key of ['Sidebar', 'Ticket', 'DisplayID', 'BodyHTML', 'CommentTree', 'PRActions']) {
      expect(view, key).toHaveProperty(key)
    }
    expect(view.Ticket).toHaveProperty('id', 'TILLR-1')
  })
})
