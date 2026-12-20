import { render, screen, fireEvent, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { RoadmapPage } from './RoadmapPage'
import { roadmapEmpty, roadmapPopulated } from './fixtures'
import type { RoadmapView } from './uiTypes'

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
  it('shows copyable CLI verify and publish commands without browser approval controls', () => {
    render(<RoadmapPage view={roadmapPopulated} />)
    expect(screen.getByText('flapboard roadmap-version verify')).toBeInTheDocument()
    expect(screen.getByText('flapboard roadmap-version publish')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /approve|publish/i })).not.toBeInTheDocument()
  })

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

describe('RoadmapPage document body and project picker', () => {
  it('shows the indexed body of the selected doc', () => {
    render(<RoadmapPage view={roadmapPopulated} />)
    fireEvent.click(screen.getByRole('button', { name: 'Web UI design' }))
    const viewer = screen.getByRole('article', { name: 'Document viewer' })
    expect(within(viewer).getByText(/The SPA renders JSON view models/)).toBeInTheDocument()
  })

  it('says when a doc has no indexed body', () => {
    render(<RoadmapPage view={roadmapPopulated} />)
    fireEvent.click(screen.getByRole('button', { name: 'Surveys UX' }))
    expect(screen.getByText('No document body is indexed for this file.')).toBeInTheDocument()
  })

  it('links each visible project to its roadmap and marks the current one', () => {
    render(
      <RoadmapPage
        view={{
          ...roadmapPopulated,
          Sidebar: {
            AdoptedProjects: [
              { Slug: 'flapboard', DisplayName: 'Flapboard' },
              { Slug: 'beta', DisplayName: 'Beta' },
            ],
          },
        }}
      />,
    )
    const nav = screen.getByRole('navigation', { name: 'Roadmap projects' })
    expect(within(nav).getByRole('link', { name: 'Beta' })).toHaveAttribute(
      'href',
      '/projects/beta/roadmap',
    )
    expect(within(nav).getByRole('link', { name: 'Flapboard' })).toHaveAttribute(
      'aria-current',
      'page',
    )
  })

  it('does not let an empty ?project= override the route slug', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(jsonResponse(roadmapPopulated))
    render(
      <MemoryRouter initialEntries={['/projects/beta/roadmap?project=']}>
        <App />
      </MemoryRouter>,
    )
    await screen.findByText('Ship Storybook workbench')
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/roadmap?project=beta')
  })
})

describe('RoadmapPage publication metadata and landmarks', () => {
  it('renders publication metadata as a definition list', () => {
    render(<RoadmapPage view={roadmapPopulated} />)
    const dl = document.querySelector('dl')
    expect(dl).not.toBeNull()
    expect(within(dl as HTMLElement).getByText('Published').tagName).toBe('DT')
    expect(within(dl as HTMLElement).getByText('Content hash').tagName).toBe('DT')
    expect(within(dl as HTMLElement).getByText('Verification').tagName).toBe('DT')
  })

  it('keeps the shell main as the only main landmark', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse(roadmapPopulated))
    const { container } = render(
      <MemoryRouter initialEntries={['/roadmap']}>
        <App />
      </MemoryRouter>,
    )
    await screen.findByText('Ship Storybook workbench')
    expect(screen.getAllByRole('main')).toHaveLength(1)
    expect(container.querySelector('main .ds-page')).not.toBeNull()
  })
})

describe('RoadmapPage empty-entries CLI snippet', () => {
  function emptyEntriesView(slugs: string[]): RoadmapView {
    const base = roadmapPopulated.Sections?.[0]
    return {
      ...roadmapPopulated,
      Sections: slugs.map((slug) => ({ ...base, Slug: slug, DisplayName: slug, Entries: [] })),
    } as RoadmapView
  }

  it('pre-fills each section with its own project slug in a copyable command', () => {
    render(<RoadmapPage view={emptyEntriesView(['gamma', 'delta'])} />)
    expect(screen.getByText('flapboard roadmap sync --project gamma')).toBeInTheDocument()
    expect(screen.getByText('flapboard roadmap sync --project delta')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Copy' })).toHaveLength(4)
  })

  it('never shows the hardcoded alpha example for a non-alpha section', () => {
    const { container } = render(<RoadmapPage view={emptyEntriesView(['gamma'])} />)
    expect(container.textContent).not.toContain('--project alpha')
  })
})
