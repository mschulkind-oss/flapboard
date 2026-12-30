import { useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router-dom'
import { MarkdownView } from '../components/MarkdownView'
import { AppShell, Band, Badge, CmdCopy, DenseTable, EmptyState, Notice } from '../design-system'
import type { DenseColumn } from '../design-system'
import { NAV_LINES } from './nav'
import { useUIView } from './uiFetch'
import type {
  RoadmapDoc,
  RoadmapEntry,
  RoadmapProjectNav,
  RoadmapSectionView,
  RoadmapView,
} from './uiTypes'
import './RoadmapPage.css'
import { safeExternalHref } from '../api/safeUrl'

/** Empty or Go zero-time (`0001-01-01…`) timestamps mean the value was never set. */
function publishedLabel(raw: string | null | undefined): string {
  const v = (raw ?? '').trim()
  if (v === '' || v.startsWith('0001-01-01')) return 'no data'
  return v
}

/** Entry fields the server adds beyond the shared `RoadmapEntry` shape (source tickets the reader may read). */
type RoadmapEntryView = RoadmapEntry & { OriginatingTicketIDs?: string[] | null }

/** Audience version card fields (pending versions; present only for owners with an admin session). */
interface RoadmapAudienceCardView {
  Slug: string
  Audience: string
  ContentHash: string
  PublishedAt: string
}

/** Section fields the server adds beyond the shared `RoadmapSectionView` shape. */
type RoadmapSectionExtras = {
  ViewLabel?: string
  AudienceCards?: RoadmapAudienceCardView[] | null
}

export interface RoadmapPageProps {
  view: RoadmapView
}

/** The CLI command that fills an empty roadmap section, pre-filled with that section's project slug. */
export function emptyEntriesCommand(slug: string): string {
  return `flapboard roadmap sync --project ${slug}`
}

function verificationTone(status: string): 'ok' | 'danger' | 'neutral' {
  if (status === 'verified') return 'ok'
  if (status === 'failed') return 'danger'
  return 'neutral'
}

function DocsViewer({ doc }: { doc: RoadmapDoc | null }) {
  if (!doc) return <EmptyState title="Select a document" />
  return (
    <article className="roadmap-doc-viewer" aria-label="Document viewer">
      <h3>{doc.Title || doc.RepoPath}</h3>
      <p>
        <code>{doc.RepoPath}</code> <Badge>{doc.Visibility || 'no data'}</Badge>
      </p>
      {doc.Body ? (
        <MarkdownView source={doc.Body} className="markdown-body" />
      ) : (
        <p>No document body is indexed for this file.</p>
      )}
    </article>
  )
}

interface EntryRow {
  key: string
  entry: RoadmapEntryView
}

interface DocRow {
  doc: RoadmapDoc
  selected: boolean
  onSelect: () => void
}

const ENTRY_COLUMNS: DenseColumn<EntryRow>[] = [
  {
    key: 'title',
    header: 'ENTRY',
    width: 220,
    render: ({ entry: e }) =>
      e.TicketID ? <Link to={`/tickets/${e.TicketID}`}>{e.Title}</Link> : <span>{e.Title}</span>,
  },
  {
    key: 'status',
    header: 'STATUS',
    width: 110,
    render: ({ entry: e }) => <Badge>{e.Status || 'no data'}</Badge>,
  },
  { key: 'section', header: 'SECTION', width: 120, render: ({ entry: e }) => e.Section || '—' },
  {
    key: 'milestone',
    header: 'MILESTONE',
    width: 120,
    render: ({ entry: e }) => e.Milestone || '—',
  },
  { key: 'priority', header: 'PRIORITY', width: 90, render: ({ entry: e }) => e.Priority || '—' },
  {
    key: 'origin',
    header: 'ORIGIN',
    width: 140,
    render: ({ entry: e }) =>
      (e.OriginatingTicketIDs ?? []).length > 0 ? (
        <span>
          {(e.OriginatingTicketIDs ?? []).map((id) => (
            <Link key={id} to={`/tickets/${id}`}>
              from {id}
            </Link>
          ))}
        </span>
      ) : (
        '—'
      ),
  },
  {
    key: 'visibility',
    header: 'VISIBILITY',
    width: 100,
    render: ({ entry: e }) => e.Visibility || '—',
  },
]

function docColumns(): DenseColumn<DocRow>[] {
  return [
    {
      key: 'title',
      header: 'DOCUMENT',
      width: 200,
      render: ({ doc, selected, onSelect }) => (
        <button
          type="button"
          className={selected ? 'btn btn-primary' : 'btn btn-muted'}
          aria-pressed={selected}
          onClick={onSelect}
        >
          {doc.Title || doc.RepoPath}
        </button>
      ),
    },
    {
      key: 'path',
      header: 'PATH',
      width: 220,
      render: ({ doc }) => <code>{doc.RepoPath}</code>,
    },
    {
      key: 'visibility',
      header: 'VISIBILITY',
      width: 100,
      render: ({ doc }) => doc.Visibility || 'no data',
    },
  ]
}

function SectionCard({ section: base }: { section: RoadmapSectionView }) {
  const section = base as RoadmapSectionView & RoadmapSectionExtras
  const docs = section.Docs ?? []
  const entries = section.Entries ?? []
  const [selected, setSelected] = useState<string | null>(null)
  const doc = docs.find((d) => d.RepoPath === selected) ?? null
  const v = section.Verification
  const audiences = section.AudienceCards ?? []
  const entryRows: EntryRow[] = entries.map((entry, i) => ({
    key: `${entry.Title}-${i}`,
    entry,
  }))
  const docRows: DocRow[] = docs.map((d) => ({
    doc: d,
    selected: d.RepoPath === selected,
    onSelect: () => setSelected(d.RepoPath),
  }))
  return (
    <section aria-label={`Roadmap ${section.DisplayName || section.Slug}`}>
      <h2>{section.DisplayName || section.Slug}</h2>
      {section.ViewLabel ? <p className="ds-cli-hint">Viewing: {section.ViewLabel}</p> : null}
      <dl className="roadmap-strip">
        <dt>Published</dt>
        <dd>{publishedLabel(section.PublishedAt)}</dd>
        <dt>Content hash</dt>
        <dd>
          <code>{section.ContentHash || 'no data'}</code>
        </dd>
        <dt>Verification</dt>
        <dd>
          <Badge tone={verificationTone(v.Status)}>{v.Status || 'unverified'}</Badge>
          {v.VerifiedAt && v.Status === 'verified' ? ` verified ${v.VerifiedAt}` : ''}
          {v.VerifiedAt && v.Status === 'failed' ? ` failed ${v.VerifiedAt}` : ''}
          {v.SourceURL ? (
            <>
              {' · '}
              <a href={safeExternalHref(v.SourceURL)} target="_blank" rel="noopener noreferrer">
                source
              </a>
            </>
          ) : null}
          {v.Reason ? ` ${v.Reason}` : ''}
        </dd>
      </dl>
      {audiences.length > 0 ? (
        <Band title="Pending audience versions">
          <ul className="roadmap-audiences">
            {audiences.map((c) => (
              <li key={`${c.Slug}-${c.Audience}-${c.ContentHash}`}>
                <Badge>{c.Audience}</Badge> <code>{c.ContentHash}</code>{' '}
                {publishedLabel(c.PublishedAt)}
              </li>
            ))}
          </ul>
          <p className="ds-cli-hint">Approve audience versions on the CLI (see above).</p>
        </Band>
      ) : null}
      <div className="roadmap-tables">
        <div>
          <h3>Entries</h3>
          {section.EntriesUnavailable ? <Notice tone="warn">Entries unavailable.</Notice> : null}
          {entries.length === 0 ? (
            <EmptyState title="No roadmap entries">
              Sync this project&apos;s roadmap from its checkout:{' '}
              <CmdCopy command={emptyEntriesCommand(section.Slug)} />
            </EmptyState>
          ) : (
            <DenseTable<EntryRow>
              caption={`Roadmap entries for ${section.DisplayName || section.Slug}`}
              rows={entryRows}
              rowKey={(r) => r.key}
              columns={ENTRY_COLUMNS}
              wrap
            />
          )}
        </div>
        <Band title="Registered docs">
          {section.DocsUnavailable ? <Notice tone="warn">Docs unavailable.</Notice> : null}
          {docs.length === 0 ? (
            <EmptyState title="No registered docs" />
          ) : (
            <DenseTable<DocRow>
              caption={`Registered docs for ${section.DisplayName || section.Slug}`}
              rows={docRows}
              rowKey={(r) => r.doc.RepoPath}
              columns={docColumns()}
              wrap
            />
          )}
          <DocsViewer doc={doc} />
        </Band>
      </div>
    </section>
  )
}

/** Max projects shown inline in the Roadmap ProjectPicker; the rest fold into a details disclosure. */
export const ROADMAP_PICKER_INLINE_LIMIT = 8

/**
 * ProjectPicker links each visible project to its own roadmap; the current project is marked.
 * At most ROADMAP_PICKER_INLINE_LIMIT projects render inline (active project, then projects with a
 * published section, then the rest in sidebar order); any remainder sits in a collapsed disclosure.
 */
function ProjectPicker({
  current,
  sectionSlugs,
  sidebar,
}: {
  current: string
  sectionSlugs: Set<string>
  sidebar: RoadmapView['Sidebar']
}) {
  const seen = new Set<string>()
  const projects: RoadmapProjectNav[] = [
    ...(sidebar?.AdoptedProjects ?? []),
    ...(sidebar?.TopProjects ?? []),
    ...(sidebar?.OtherProjects ?? []),
  ].filter((p) => {
    if (!p.Slug || seen.has(p.Slug)) return false
    seen.add(p.Slug)
    return true
  })
  if (projects.length === 0) return null
  const prioritized = [
    ...projects.filter((p) => current !== '' && p.Slug === current),
    ...projects.filter((p) => sectionSlugs.has(p.Slug) && p.Slug !== current),
    ...projects.filter((p) => p.Slug !== current && !sectionSlugs.has(p.Slug)),
  ].slice(0, ROADMAP_PICKER_INLINE_LIMIT)
  const inlineSlugs = new Set(prioritized.map((p) => p.Slug))
  const inlineProjects = projects.filter((p) => inlineSlugs.has(p.Slug))
  const overflowProjects = projects.filter((p) => !inlineSlugs.has(p.Slug))
  const projectLink = (p: RoadmapProjectNav) => (
    <Link
      key={p.Slug}
      to={`/projects/${encodeURIComponent(p.Slug)}/roadmap`}
      className="seg-btn"
      aria-current={p.Slug === current ? 'page' : undefined}
    >
      {p.DisplayName || p.Slug}
    </Link>
  )
  return (
    <nav aria-label="Roadmap projects" className="seg-bar roadmap-picker">
      <Link to="/roadmap" className="seg-btn" aria-current={current === '' ? 'page' : undefined}>
        All projects
      </Link>
      {inlineProjects.map(projectLink)}
      {overflowProjects.length > 0 ? (
        <details className="roadmap-picker-more">
          <summary className="seg-btn roadmap-picker-summary">
            {`+${overflowProjects.length} more projects`}
          </summary>
          <div className="roadmap-picker-overflow">{overflowProjects.map(projectLink)}</div>
        </details>
      ) : null}
    </nav>
  )
}

/**
 * RoadmapPage: compartment-scoped roadmaps with publication metadata, a separate verification
 * record, entries, and a registered docs viewer. Read-only by design.
 */
export function RoadmapPage({ view }: RoadmapPageProps) {
  const sections = view.Sections ?? []
  return (
    <div className="ds-page roadmap-page" aria-label="Roadmap">
      <h1>Roadmap{view.ProjectSlug ? ` · ${view.ProjectSlug}` : ''}</h1>
      <ProjectPicker
        current={view.ProjectSlug ?? ''}
        sectionSlugs={new Set(sections.map((s) => s.Slug))}
        sidebar={view.Sidebar}
      />
      <p className="ds-cli-hint">
        Review roadmaps here; approve and publish them on the CLI:{' '}
        <CmdCopy command="flapboard roadmap-version verify" />{' '}
        <CmdCopy command="flapboard roadmap-version publish" />
      </p>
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
    </div>
  )
}

/** Route container: reads ?project= and loads /v1/ui/roadmap for it. An empty ?project= never overrides :slug. */
export function RoadmapRoute() {
  const [params] = useSearchParams()
  const { slug } = useParams()
  const project = (params.get('project') ?? '').trim() || (slug ?? '')
  const path = project ? `/v1/ui/roadmap?project=${encodeURIComponent(project)}` : '/v1/ui/roadmap'
  const { data, error, loading } = useUIView<RoadmapView>(path)
  const crumbs = project
    ? [{ label: 'roadmap', href: '/roadmap' }, { label: project }]
    : [{ label: 'roadmap' }]
  return (
    <AppShell
      lines={NAV_LINES}
      station={{ dev: data?.DevMode, readOnly: data?.ReadOnly }}
      crumbs={crumbs}
    >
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
