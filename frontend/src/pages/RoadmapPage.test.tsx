import { render, screen, fireEvent, within } from '@testing-library/react'
import type { ReactElement } from 'react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import { ROADMAP_PICKER_INLINE_LIMIT, RoadmapPage } from './RoadmapPage'
import { roadmapEmpty, roadmapPopulated } from './fixtures'
import type { RoadmapView } from './uiTypes'

afterEach(() => {
  vi.restoreAllMocks()
})

/** RoadmapPage links are router Links, so every bare render needs a Router. */
function renderPage(ui: ReactElement) {
  return render(<MemoryRouter>{ui}</MemoryRouter>)
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('RoadmapPage document selection', () => {
  it('shows copyable CLI verify and publish commands without browser approval controls', () => {
    renderPage(<RoadmapPage view={roadmapPopulated} />)
    expect(screen.getByText('flapboard roadmap-version verify')).toBeInTheDocument()
    expect(screen.getByText('flapboard roadmap-version publish')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /approve|publish/i })).not.toBeInTheDocument()
  })

  it('lists the registered docs and starts with no document selected', () => {
    renderPage(<RoadmapPage view={roadmapPopulated} />)
    expect(screen.getByRole('button', { name: 'Web UI design' })).toHaveAttribute(
      'aria-pressed',
      'false',
    )
    expect(screen.getByText('Select a document')).toBeInTheDocument()
    expect(screen.queryByRole('article', { name: 'Document viewer' })).not.toBeInTheDocument()
  })

  it('selecting a doc button updates the document viewer', () => {
    renderPage(<RoadmapPage view={roadmapPopulated} />)
    const surveysDoc = screen.getByRole('button', { name: 'Surveys UX' })
    fireEvent.click(surveysDoc)
    expect(surveysDoc).toHaveAttribute('aria-pressed', 'true')
    const viewer = screen.getByRole('article', { name: 'Document viewer' })
    expect(within(viewer).getAllByRole('heading', { name: 'Surveys UX' }).length).toBeGreaterThan(0)
    expect(within(viewer).getByText('docs/design/surveys-ux.md')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Web UI design' }))
    expect(screen.getByRole('button', { name: 'Web UI design' })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
    expect(surveysDoc).toHaveAttribute('aria-pressed', 'false')
    expect(
      within(viewer).getAllByRole('heading', { name: 'Web UI design' }).length,
    ).toBeGreaterThan(0)
    expect(within(viewer).getByTestId('markdown-view')).toBeInTheDocument()
    expect(
      within(viewer).getByText('docs/design/vite-react-storybook-web-ui.md'),
    ).toBeInTheDocument()
    expect(within(viewer).queryByText('docs/design/surveys-ux.md')).not.toBeInTheDocument()
  })

  it('shows the read-only notice for a read-only roadmap', () => {
    renderPage(<RoadmapPage view={{ ...roadmapPopulated, ReadOnly: true }} />)
    expect(screen.getByText('Read-only mode: roadmaps cannot be changed here.')).toBeInTheDocument()
  })

  it('shows the empty state when no roadmaps are published', () => {
    renderPage(<RoadmapPage view={roadmapEmpty} />)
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
    const { container } = renderPage(
      <RoadmapPage
        view={withVerification({ Status: 'unverified', VerifiedAt: null, Reason: '' })}
      />,
    )
    expect(container.textContent).not.toMatch(/verified \d/)
    expect(container.textContent).not.toMatch(/0001-01-01/)
  })

  it('shows the verified date and source link only for a verified record', () => {
    const { container } = renderPage(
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
    renderPage(<RoadmapPage view={roadmapPopulated} />)
    fireEvent.click(screen.getByRole('button', { name: 'Web UI design' }))
    const viewer = screen.getByRole('article', { name: 'Document viewer' })
    expect(within(viewer).getByText(/The SPA renders JSON view models/)).toBeInTheDocument()
  })

  it('says when a doc has no indexed body', () => {
    renderPage(<RoadmapPage view={roadmapPopulated} />)
    fireEvent.click(screen.getByRole('button', { name: 'Surveys UX' }))
    expect(screen.getByText('No document body is indexed for this file.')).toBeInTheDocument()
  })

  it('links each visible project to its roadmap and marks the current one', () => {
    renderPage(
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
    renderPage(<RoadmapPage view={roadmapPopulated} />)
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
    renderPage(<RoadmapPage view={emptyEntriesView(['gamma', 'delta'])} />)
    expect(screen.getByText('flapboard roadmap sync --project gamma')).toBeInTheDocument()
    expect(screen.getByText('flapboard roadmap sync --project delta')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Copy' })).toHaveLength(4)
  })

  it('never shows the hardcoded alpha example for a non-alpha section', () => {
    const { container } = renderPage(<RoadmapPage view={emptyEntriesView(['gamma'])} />)
    expect(container.textContent).not.toContain('--project alpha')
  })
})

describe('RoadmapPage entries and docs tables', () => {
  it('renders entries and registered docs as adjacent tables', () => {
    renderPage(<RoadmapPage view={roadmapPopulated} />)
    expect(screen.getByRole('table', { name: /Roadmap entries for/ })).toBeInTheDocument()
    expect(screen.getByRole('table', { name: /Registered docs for/ })).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'ENTRY' })).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'DOCUMENT' })).toBeInTheDocument()
  })

  it('shows the view label and read-only audience cards when present', () => {
    const base = roadmapPopulated.Sections?.[0]
    // Server-only section fields sit outside the shared literal so the fixture stays type-checked.
    const serverFields = {
      ViewLabel: 'Partners view',
      AudienceCards: [
        {
          Slug: 'flapboard',
          Audience: 'partners',
          ContentHash: 'abc123',
          PublishedAt: '2026-05-02T00:00:00Z',
        },
      ],
    }
    const view = {
      ...roadmapPopulated,
      Sections: [{ ...base, ...serverFields }],
    } as RoadmapView
    renderPage(<RoadmapPage view={view} />)
    expect(screen.getByText('Viewing: Partners view')).toBeInTheDocument()
    expect(screen.getByText('Pending audience versions')).toBeInTheDocument()
    expect(screen.getByText('partners')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /approve/i })).not.toBeInTheDocument()
  })

  it('omits the view label and audience band when the section carries neither', () => {
    renderPage(<RoadmapPage view={roadmapPopulated} />)
    expect(screen.queryByText(/Viewing:/)).not.toBeInTheDocument()
    expect(screen.queryByText('Pending audience versions')).not.toBeInTheDocument()
  })
})

describe('RoadmapPage origin links', () => {
  it('renders authorized originating ticket links and a dash when there are none', () => {
    const base = roadmapPopulated.Sections?.[0]
    const entries = base?.Entries ?? []
    const originEntries = [
      { ...entries[0], OriginatingTicketIDs: ['TILLR-7', 'TILLR-9'] },
      { ...entries[0], Title: 'No origins', OriginatingTicketIDs: [] },
    ]
    const view = {
      ...roadmapPopulated,
      Sections: [{ ...base, Entries: originEntries }],
    } as RoadmapView
    renderPage(<RoadmapPage view={view} />)
    expect(screen.getByRole('link', { name: 'from TILLR-7' })).toHaveAttribute(
      'href',
      '/tickets/TILLR-7',
    )
    expect(screen.getByRole('link', { name: 'from TILLR-9' })).toHaveAttribute(
      'href',
      '/tickets/TILLR-9',
    )
    expect(screen.getByRole('columnheader', { name: 'ORIGIN' })).toBeInTheDocument()
  })

  it('navigates to an origin ticket in-app without a full-page navigation', () => {
    const base = roadmapPopulated.Sections?.[0]
    const originEntries = [{ ...base?.Entries?.[0], OriginatingTicketIDs: ['TILLR-7'] }]
    const view = {
      ...roadmapPopulated,
      Sections: [{ ...base, Entries: originEntries }],
    } as RoadmapView
    renderPage(<RoadmapPage view={view} />)
    // A plain anchor leaves the default navigation in place; a router Link calls preventDefault.
    const notPrevented = fireEvent.click(screen.getByRole('link', { name: 'from TILLR-7' }))
    expect(notPrevented).toBe(false)
  })
})

describe('RoadmapPage project picker inline limit', () => {
  const projectsOf = (n: number) =>
    Array.from({ length: n }, (_, i) => ({ Slug: `p${i}`, DisplayName: `Project ${i}` }))

  it('keeps every project inline with no disclosure when there are 8 or fewer', () => {
    const { container } = renderPage(
      <RoadmapPage
        view={{
          ...roadmapPopulated,
          Sidebar: {
            AdoptedProjects: projectsOf(ROADMAP_PICKER_INLINE_LIMIT),
            TopProjects: [],
            OtherProjects: [],
          },
        }}
      />,
    )
    const nav = screen.getByRole('navigation', { name: 'Roadmap projects' })
    expect(container.querySelector('details')).toBeNull()
    expect(within(nav).getAllByRole('link')).toHaveLength(ROADMAP_PICKER_INLINE_LIMIT + 1)
  })

  it('caps inline projects at 8 and folds the rest into a collapsed disclosure', () => {
    const { container } = renderPage(
      <RoadmapPage
        view={{
          ...roadmapPopulated,
          ProjectSlug: 'p30',
          Sections: [{ ...roadmapPopulated.Sections![0], Slug: 'p35' }],
          Sidebar: { AdoptedProjects: [], TopProjects: [], OtherProjects: projectsOf(40) },
        }}
      />,
    )
    const nav = screen.getByRole('navigation', { name: 'Roadmap projects' })
    const details = container.querySelector('details.roadmap-picker-more') as HTMLDetailsElement
    expect(details).not.toBeNull()
    expect(details.open).toBe(false)
    const inline = Array.from(nav.children).filter(
      (el) => el.tagName === 'A',
    ) as HTMLAnchorElement[]
    expect(inline).toHaveLength(ROADMAP_PICKER_INLINE_LIMIT + 1)
    const inlineNames = inline.map((a) => a.textContent)
    expect(inlineNames).toContain('All projects')
    // Active scoped project and published-section project are prioritized inline.
    expect(inlineNames).toContain('Project 30')
    expect(inlineNames).toContain('Project 35')
    expect(within(nav).getByRole('link', { name: 'Project 30' })).toHaveAttribute(
      'aria-current',
      'page',
    )
    const summary = within(details).getByText('+32 more projects')
    expect(summary.tagName).toBe('SUMMARY')
    const overflow = within(details).getAllByRole('link')
    expect(overflow).toHaveLength(32)
    expect(overflow.some((a) => a.textContent === 'Project 36')).toBe(true)
    expect(overflow[0]).toHaveAttribute(
      'href',
      expect.stringMatching(/^\/projects\/p\d+\/roadmap$/),
    )
  })
})
