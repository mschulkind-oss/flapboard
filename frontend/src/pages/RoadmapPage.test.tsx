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

describe('RoadmapPage verification display', () => {
  function withVerification(v: {
    Status: string
    VerifiedAt: string | null
    Reason: string
    SourceURL?: string
  }) {
    const sections = roadmapPopulated.Sections ?? []
    return {
      ...roadmapPopulated,
      Sections: [{ ...sections[0], Verification: v }, ...sections.slice(1)],
    }
  }

  it('omits the verified date when no verification time was recorded', () => {
    const { container } = render(
      <RoadmapPage
        view={withVerification({ Status: 'unverified', VerifiedAt: null, Reason: '' })}
      />,
    )
    expect(container.textContent).not.toMatch(/verified \d/)
    expect(container.textContent).not.toMatch(/0001-01-01/)
  })

  it('shows the verified date and source link only for a verified record', () => {
    const { container } = render(
      <RoadmapPage
        view={withVerification({
          Status: 'verified',
          VerifiedAt: '2026-05-01T00:00:00Z',
          Reason: '',
          SourceURL: 'https://github.com/acme/beta/blob/main/docs/roadmap.md',
        })}
      />,
    )
    expect(container.textContent).toContain('verified 2026-05-01T00:00:00Z')
    expect(screen.getByRole('link', { name: 'source' })).toHaveAttribute(
      'href',
      'https://github.com/acme/beta/blob/main/docs/roadmap.md',
    )
  })
})
