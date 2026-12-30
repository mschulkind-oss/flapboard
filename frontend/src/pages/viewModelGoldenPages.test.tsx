import '@testing-library/jest-dom/vitest'
import { render, screen } from '@testing-library/react'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import process from 'node:process'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { BoardView } from '../api/types'
import { BoardContent, type BoardFilters } from './BoardPage'
import { FeedbackPage } from './FeedbackPage'
import { RoadmapPage } from './RoadmapPage'
import { SurveysPage } from './SurveysPage'
import type { FeedbackView, RoadmapView, SurveysView } from './uiTypes'

// These page-render contracts load the Go-generated view-model goldens directly (the same files
// internal/web/view_golden_test.go pins), so a page that stops consuming a wire key fails here.
const goldenDir = resolve(process.cwd(), '..', 'internal', 'web', 'testdata', 'view-models')

function golden<T>(name: string): T {
  return JSON.parse(readFileSync(resolve(goldenDir, `${name}.json`), 'utf8')) as T
}

const noFilters: BoardFilters = {
  q: '',
  project: '',
  status: '',
  kind: '',
  window: '',
  priority: '',
  severity: '',
  topic: '',
  label: '',
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('Go view-model goldens render through the pages', () => {
  it('BoardContent renders the golden board row, flow, and external summary', () => {
    const view = golden<BoardView>('board')
    render(
      <MemoryRouter>
        <BoardContent
          view={view}
          live="LIVE"
          filters={{ ...noFilters, status: 'open' }}
          onFiltersChange={() => {}}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText('Board filters drop the status chip')).toBeInTheDocument()
    expect(screen.getByText('Chip drops on reload.')).toBeInTheDocument()
  })

  it('SurveysPage renders the golden survey card with its title and display id', () => {
    const view = golden<SurveysView>('surveys')
    render(
      <MemoryRouter>
        <SurveysPage view={view} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Which roadmap items matter most?')).toBeInTheDocument()
    expect(screen.getByText('TILLR-2')).toBeInTheDocument()
  })

  it('RoadmapPage renders the golden section entry and doc', () => {
    const view = golden<RoadmapView>('roadmap')
    render(
      <MemoryRouter>
        <RoadmapPage view={view} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Board filters')).toBeInTheDocument()
    expect(screen.getByText('Roadmap')).toBeInTheDocument()
  })

  it('FeedbackPage renders the golden delivery target and GitHub status', () => {
    const view = golden<FeedbackView>('feedback')
    render(
      <MemoryRouter>
        <FeedbackPage view={view} onSubmit={() => Promise.resolve()} />
      </MemoryRouter>,
    )
    const table = screen.getByRole('table', { name: 'Delivery status' })
    expect(table).toHaveTextContent('mschulkind-oss/flapboard')
    expect(table).toHaveTextContent('flapboard-feedback')
    expect(table).toHaveTextContent('authenticated')
  })
})
