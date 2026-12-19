import { useState } from 'react'
import { AppShell, Band, Badge, EmptyState, Notice } from '../design-system'
import { NAV_LINES } from './nav'
import { useUIView } from './uiFetch'
import type { RoadmapDoc, RoadmapSectionView, RoadmapView } from './uiTypes'
import { useParams, useSearchParams } from 'react-router-dom'

export interface RoadmapPageProps {
  view: RoadmapView
}

function verificationTone(status: string): 'ok' | 'danger' | 'neutral' {
  if (status === 'verified') return 'ok'
  if (status === 'failed') return 'danger'
  return 'neutral'
}

function DocsViewer({ doc }: { doc: RoadmapDoc | null }) {
  if (!doc) return <EmptyState title="Select a document" />
  return (
    <article aria-label="Document viewer" style={{ overflowWrap: 'anywhere' }}>
      <h3>{doc.Title || doc.RepoPath}</h3>
      <p>
        <code>{doc.RepoPath}</code> <Badge>{doc.Visibility || 'no data'}</Badge>
      </p>
    </article>
  )
}

function SectionCard({ section }: { section: RoadmapSectionView }) {
  const docs = section.Docs ?? []
  const entries = section.Entries ?? []
  const [selected, setSelected] = useState<string | null>(null)
  const doc = docs.find((d) => d.RepoPath === selected) ?? null
  const v = section.Verification
  return (
    <section aria-label={`Roadmap ${section.DisplayName || section.Slug}`}>
      <h2>{section.DisplayName || section.Slug}</h2>
      <p>
        Published {section.PublishedAt ?? 'no data'} · hash{' '}
        <code>{section.ContentHash || 'no data'}</code> ·{' '}
        <Badge tone={verificationTone(v.Status)}>{v.Status || 'unverified'}</Badge>
        {v.VerifiedAt && v.Status === 'verified' ? ` verified ${v.VerifiedAt}` : ''}
        {v.VerifiedAt && v.Status === 'failed' ? ` failed ${v.VerifiedAt}` : ''}
        {v.SourceURL ? (
          <>
            {' · '}
            <a href={v.SourceURL} target="_blank" rel="noopener noreferrer">
              source
            </a>
          </>
        ) : null}
        {v.Reason ? ` ${v.Reason}` : ''}
      </p>
      {section.EntriesUnavailable ? <Notice tone="warn">Entries unavailable.</Notice> : null}
      {entries.length === 0 ? (
        <EmptyState title="No roadmap entries" />
      ) : (
        <ul>
          {entries.map((e, i) => (
            <li key={`${e.Title}-${i}`} style={{ overflowWrap: 'anywhere' }}>
              {e.TicketID ? (
                <a href={`/tickets/${e.TicketID}`}>{e.Title}</a>
              ) : (
                <span>{e.Title}</span>
              )}{' '}
              <Badge>{e.Status || 'no data'}</Badge> {e.Milestone}
            </li>
          ))}
        </ul>
      )}
      <Band title="Registered docs">
        {section.DocsUnavailable ? <Notice tone="warn">Docs unavailable.</Notice> : null}
        {docs.length === 0 ? (
          <EmptyState title="No registered docs" />
        ) : (
          <ul>
            {docs.map((d) => (
              <li key={d.RepoPath}>
                <button
                  type="button"
                  aria-pressed={selected === d.RepoPath}
                  onClick={() => setSelected(d.RepoPath)}
                >
                  {d.Title || d.RepoPath}
                </button>
              </li>
            ))}
          </ul>
        )}
        <DocsViewer doc={doc} />
      </Band>
    </section>
  )
}

/**
 * RoadmapPage: compartment-scoped roadmaps with publication metadata, a separate verification
 * record, entries, and a registered docs viewer. Read-only by design.
 */
export function RoadmapPage({ view }: RoadmapPageProps) {
  const sections = view.Sections ?? []
  return (
    <main aria-label="Roadmap">
      <h1>Roadmap{view.ProjectSlug ? ` · ${view.ProjectSlug}` : ''}</h1>
      {view.ReadOnly ? (
        <Notice tone="warn">Read-only mode: roadmaps cannot be changed here.</Notice>
      ) : null}
      {view.SummariesUnavailable ? (
        <Notice tone="warn">Roadmap summaries unavailable.</Notice>
      ) : null}
      {sections.length === 0 ? (
        <EmptyState title="No published roadmaps">
          Roadmaps appear once a project publishes one.
        </EmptyState>
      ) : (
        sections.map((s) => <SectionCard key={s.Slug} section={s} />)
      )}
    </main>
  )
}

/** Route container: reads ?project= and loads /v1/ui/roadmap for it. */
export function RoadmapRoute() {
  const [params] = useSearchParams()
  const { slug } = useParams()
  const project = params.get('project') ?? slug ?? ''
  const path = project ? `/v1/ui/roadmap?project=${encodeURIComponent(project)}` : '/v1/ui/roadmap'
  const { data, error, loading } = useUIView<RoadmapView>(path)
  return (
    <AppShell lines={NAV_LINES}>
      {loading && !data ? (
        <p role="status" aria-busy="true">
          Loading roadmap…
        </p>
      ) : null}
      {error ? <Notice tone="danger">Roadmap unavailable: {error}</Notice> : null}
      {data ? <RoadmapPage view={data} /> : null}
    </AppShell>
  )
}
