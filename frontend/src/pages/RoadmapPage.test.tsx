import { render, screen, fireEvent, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { RoadmapPage } from './RoadmapPage'
import { roadmapEmpty, roadmapPopulated } from './fixtures'

afterEach(() => {
  vi.restoreAllMocks()
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('RoadmapPage document selection', () => {
  it('lists the registered docs and starts with no document selected', () => {
    render(<RoadmapPage view={roadmapPopulated} />)
    expect(screen.getByRole('button', { name: 'Web UI design' })).toHaveAttribute(
      'aria-pressed',
      'false',
    )
    expect(screen.getByText('Select a document')).toBeInTheDocument()
    expect(screen.queryByRole('article', { name: 'Document viewer' })).not.toBeInTheDocument()
  })

  it('selecting a doc button updates the document viewer', () => {
    render(<RoadmapPage view={roadmapPopulated} />)
    const surveysDoc = screen.getByRole('button', { name: 'Surveys UX' })
    fireEvent.click(surveysDoc)
    expect(surveysDoc).toHaveAttribute('aria-pressed', 'true')
    const viewer = screen.getByRole('article', { name: 'Document viewer' })
    expect(within(viewer).getByRole('heading', { name: 'Surveys UX' })).toBeInTheDocument()
    expect(within(viewer).getByText('docs/design/surveys-ux.md')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Web UI design' }))
    expect(screen.getByRole('button', { name: 'Web UI design' })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
    expect(surveysDoc).toHaveAttribute('aria-pressed', 'false')
    expect(within(viewer).getByRole('heading', { name: 'Web UI design' })).toBeInTheDocument()
    expect(
      within(viewer).getByText('docs/design/vite-react-storybook-web-ui.md'),
    ).toBeInTheDocument()
    expect(within(viewer).queryByText('docs/design/surveys-ux.md')).not.toBeInTheDocument()
  })

  it('shows the read-only notice for a read-only roadmap', () => {
    render(<RoadmapPage view={{ ...roadmapPopulated, ReadOnly: true }} />)
    expect(screen.getByText('Read-only mode: roadmaps cannot be changed here.')).toBeInTheDocument()
  })

  it('shows the empty state when no roadmaps are published', () => {
    render(<RoadmapPage view={roadmapEmpty} />)
    expect(screen.getByText('No published roadmaps')).toBeInTheDocument()
  })
})

describe('routes load live data', () => {
  it('fetches /v1/ui/roadmap and renders the roadmap entries', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(jsonResponse(roadmapPopulated))
    render(
      <MemoryRouter initialEntries={['/roadmap']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByText('Ship Storybook workbench')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/roadmap')
  })
})
