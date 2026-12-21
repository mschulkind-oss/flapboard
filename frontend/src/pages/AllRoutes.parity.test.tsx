import '@testing-library/jest-dom/vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TicketDetail, type TicketView } from './TicketPage'
import { SidingsContent, type SidingsWireView } from './SidingsPage'
import { SurveysPage } from './SurveysPage'
import { OutboxPage } from './OutboxPage'
import { RoadmapPage } from './RoadmapPage'
import { FeedbackPage } from './FeedbackPage'
import { surveyView, linkedView, baseView } from './ticketFixtures'
import { SIDINGS_VIEW } from './boardFixtures'
import { feedbackReady, outboxPopulated, roadmapPopulated, surveysPopulated } from './fixtures'
import type { FeedbackView, OutboxView, RoadmapView, SurveysView } from './uiTypes'

/*
 * Layer 1 semantic-parity contracts for the non-board routes (Ticket, Sidings, Surveys, Outbox,
 * Roadmap, Feedback). Each route has (a) a render contract asserting its rich fields reach the DOM
 * and (b) a field-mutation positive control: mutate or clear one rich field and assert the rendered
 * output changes, so a silent drop of that field cannot pass.
 */

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

const noop = async () => {}

function renderTicket(view: TicketView) {
  return render(
    <MemoryRouter>
      <TicketDetail view={view} />
    </MemoryRouter>,
  )
}

function renderSidings(view: SidingsWireView) {
  return render(
    <MemoryRouter>
      <SidingsContent
        view={view}
        live={{ status: 'live' } as never}
        filters={{ q: '', source: '', status: '' }}
        onFiltersChange={noop}
      />
    </MemoryRouter>,
  )
}

function renderSurveys(view: SurveysView) {
  return render(
    <MemoryRouter>
      <SurveysPage view={view} />
    </MemoryRouter>,
  )
}

function renderOutbox(view: OutboxView) {
  return render(
    <MemoryRouter>
      <OutboxPage view={view} onAction={noop} />
    </MemoryRouter>,
  )
}

function renderRoadmap(view: RoadmapView) {
  return render(
    <MemoryRouter>
      <RoadmapPage view={view} />
    </MemoryRouter>,
  )
}

function renderFeedback(view: FeedbackView) {
  return render(
    <MemoryRouter>
      <FeedbackPage view={view} onSubmit={noop} />
    </MemoryRouter>,
  )
}

describe('Ticket Layer 1 parity', () => {
  it('renders the survey progress and the survey-origin link', () => {
    renderTicket(surveyView)
    expect(screen.getByRole('progressbar', { name: 'Survey progress' })).toHaveAttribute(
      'aria-valuenow',
      '33',
    )
  })

  it('renders dependency and blocks references when present', () => {
    renderTicket(linkedView)
    expect(screen.getAllByText(/FLAP-3/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/FLAP-9/).length).toBeGreaterThan(0)
  })
})

describe('Ticket field-mutation positive controls', () => {
  it('clearing survey progress changes the rendered output', () => {
    const { container: withSurvey } = renderTicket(surveyView)
    const before = withSurvey.textContent ?? ''
    cleanup()
    const { container: without } = renderTicket({
      ...surveyView,
      SurveyStatus: null,
      SurveyProgress: { ...surveyView.SurveyProgress, TotalTargets: 0 },
    })
    expect(without.textContent).not.toBe(before)
  })

  it('clearing dependency refs changes the rendered output', () => {
    const { container: withDeps } = renderTicket(linkedView)
    const before = withDeps.textContent ?? ''
    cleanup()
    const { container: without } = renderTicket({
      ...linkedView,
      DependsOnRefs: null,
      BlocksRefs: null,
    })
    expect(without.textContent).not.toBe(before)
  })

  it('changing the title changes the rendered output', () => {
    const { container: a } = renderTicket(baseView)
    const before = a.textContent ?? ''
    cleanup()
    const { container: b } = renderTicket({
      ...baseView,
      Ticket: { ...baseView.Ticket, title: 'Renamed ticket' },
    })
    expect(b.textContent).not.toBe(before)
  })
})

describe('Sidings Layer 1 parity', () => {
  it('renders the source and ticket queue', () => {
    renderSidings(SIDINGS_VIEW as SidingsWireView)
    expect(screen.getByText('Upstream fails on Node 24')).toBeInTheDocument()
  })
})

describe('Sidings field-mutation positive controls', () => {
  it('removing a ticket changes the rendered queue', () => {
    const { container: a } = renderSidings(SIDINGS_VIEW as SidingsWireView)
    const before = a.textContent ?? ''
    cleanup()
    const { container: b } = renderSidings({
      ...SIDINGS_VIEW,
      Tickets: (SIDINGS_VIEW.Tickets ?? []).slice(1),
    } as SidingsWireView)
    expect(b.textContent).not.toBe(before)
  })
})

describe('Surveys Layer 1 parity', () => {
  it('renders the fleet surveys table with the progress summary', () => {
    renderSurveys(surveysPopulated)
    expect(screen.getByRole('table', { name: 'Fleet surveys' })).toBeInTheDocument()
    expect(screen.getByRole('img', { name: '1 of 4 responded' })).toBeInTheDocument()
  })
})

describe('Surveys field-mutation positive controls', () => {
  it('changing the responded count changes the progress summary', () => {
    const { container: a } = renderSurveys(surveysPopulated)
    const before = a.textContent ?? ''
    cleanup()
    const mutated: SurveysView = {
      ...surveysPopulated,
      Surveys: (surveysPopulated.Surveys ?? []).map((s) => ({
        ...s,
        Progress: { ...s.Progress, RespondedCount: 3, PendingCount: 0 },
      })),
    }
    const { container: b } = renderSurveys(mutated)
    expect(b.textContent).not.toBe(before)
  })
})

describe('Outbox Layer 1 parity', () => {
  it('renders the pending items and the 6-Gate Summary', () => {
    renderOutbox(outboxPopulated)
    expect(screen.getAllByText(/FB-12/).length).toBeGreaterThan(0)
    expect(screen.getByText('6-Gate Summary')).toBeInTheDocument()
  })
})

describe('Outbox field-mutation positive controls', () => {
  it('removing a pending item changes the rendered output', () => {
    const { container: a } = renderOutbox(outboxPopulated)
    const before = a.textContent ?? ''
    cleanup()
    const { container: b } = renderOutbox({ ...outboxPopulated, Items: [] })
    expect(b.textContent).not.toBe(before)
  })
})

describe('Roadmap Layer 1 parity', () => {
  it('renders the roadmap entries and the registered docs tables', () => {
    renderRoadmap(roadmapPopulated)
    expect(screen.getByRole('table', { name: /Roadmap entries for/ })).toBeInTheDocument()
    expect(screen.getByRole('table', { name: /Registered docs for/ })).toBeInTheDocument()
    expect(screen.getByText('Ship Storybook workbench')).toBeInTheDocument()
  })
})

describe('Roadmap field-mutation positive controls', () => {
  it('changing an entry title changes the rendered output', () => {
    const { container: a } = renderRoadmap(roadmapPopulated)
    const before = a.textContent ?? ''
    cleanup()
    const first = roadmapPopulated.Sections![0]!
    const mutated: RoadmapView = {
      ...roadmapPopulated,
      Sections: [
        {
          ...first,
          Entries: (first.Entries ?? []).map((e) => ({ ...e, Title: 'Renamed roadmap entry' })),
        },
      ],
    }
    const { container: b } = renderRoadmap(mutated)
    expect(b.textContent).not.toBe(before)
  })
})

describe('Feedback Layer 1 parity', () => {
  it('renders the delivery status and external work tables', () => {
    renderFeedback(feedbackReady)
    expect(screen.getByRole('table', { name: 'Delivery status' })).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'External work' })).toBeInTheDocument()
  })
})

describe('Feedback field-mutation positive controls', () => {
  it('changing the external summary changes the rendered output', () => {
    const { container: a } = renderFeedback(feedbackReady)
    const before = a.textContent ?? ''
    cleanup()
    const { container: b } = renderFeedback({
      ...feedbackReady,
      ExternalSummary: { source_count: 7, open_count: 0, total_count: 42 },
    })
    expect(b.textContent).not.toBe(before)
  })
})
