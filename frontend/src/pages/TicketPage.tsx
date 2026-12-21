import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useLocation, useParams } from 'react-router-dom'
import { useEventStream, type LiveStatus } from '../api/sse'
import { REFRESH_DEBOUNCE_MS } from '../api/useLiveView'
import { Badge, Band, CmdCopy, EmptyState, HonestValue, Notice, type Tone } from '../design-system'
import { AppShell, type StationIndicators, type ThemePref } from '../design-system/AppShell'
import { CommentThread, type ThreadNode } from '../components/CommentThread'
import { RelativeTime } from '../components/RelativeTime'
import { DependencyGraph, type GraphNode } from '../components/DependencyGraph'
import { MarkdownView, type ProjectDirectory } from '../components/MarkdownView'
import { ProjectCardLink } from '../components/ProjectCard'
import { ActorLink, githubAuthor, shortActorName } from '../components/ActorLink'
import {
  PRActionsPanel,
  PRMetaStrip,
  UpstreamFilingPanel,
  type GitHubStatusData,
  type UpstreamCommentOption,
} from '../components/UpstreamFiling'
import { NAV_LINES } from './nav'
import { UIError, getUIView } from './uiFetch'
import type { PRActionCard, SidebarData } from './uiTypes'
import { StaleBanner } from './viewUtil'
import './TicketPage.css'

/** TicketData mirrors model.Ticket JSON (snake_case keys). */
export interface TicketData {
  id: string
  slug?: string
  aliases?: string[] | null
  project: string
  kind: string
  title: string
  body?: string
  status: string
  priority?: string
  proposed_priority?: string
  severity?: string
  proposed_severity?: string
  labels?: string[] | null
  topics?: string[] | null
  watchers?: string[] | null
  reporter?: string
  trust?: string
  provenance?: string
  sensitivity?: string
  source_ref?: string
  targets?: string[] | null
  lifecycle_state?: string
  context?: Record<string, string> | null
  external_ref?: ExternalRefData | null
  created_at: string
  updated_at: string
}

export interface ExternalRefData {
  adapter?: string
  kind?: string
  key?: string
  url?: string
  state?: string
  direction?: string
  head_sha?: string
  ci_sha?: string
}

/** SurveyStatus mirrors model.SurveyStatus JSON. */
export interface SurveyStatusData {
  responded: string[] | null
  acked: string[] | null
  pending: string[] | null
  skipped?: string[] | null
}

/** SurveyProgress mirrors web.SurveyProgress (Go field names, no tags). */
export interface SurveyProgressData {
  RespondedCount: number
  AckedCount: number
  PendingCount: number
  SkippedCount: number
  TotalTargets: number
  RespondedPct: number
  AckedPct: number
  PendingPct: number
}

/** ProjectNavItem subset used for the project links (Go field names, no tags). */
export interface ProjectLinksData {
  Slug: string
  DisplayName: string
  Repo: string
  RepoURL: string
  VantageURL: string
}

/** TicketView mirrors web.TicketPageData as served by GET /v1/ui/tickets/{id}. */
export interface TicketView {
  Ticket: TicketData
  DevMode?: boolean
  DisplayID: string
  ProjectInfo: ProjectLinksData | null
  ProjectDirectoryJSON: string
  SurveyStatus: SurveyStatusData | null
  SurveyProgress: SurveyProgressData
  SurveyRespondedChips: { Project: string; CommentID: string }[] | null
  SurveyFollowups: { Ticket: TicketData; DisplayID: string }[] | null
  FromSurvey: { ID: string; DisplayID: string; Status: string; Title: string } | null
  DependsOnRefs: DependencyRefData[] | null
  BlocksRefs: DependencyRefData[] | null
  CommentCount: number
  CommentTree: ThreadNode[] | null
  ShowUpstreamSyncTip: boolean
  ReadOnly: boolean
  IsSidingTicket?: boolean
  SidingRepo: string
  ShowFileOnGitHubPanel: boolean
  CanReviewUpstream: boolean
  UpstreamTitle: string
  UpstreamBody: string
  UpstreamComments: UpstreamCommentOption[] | null
  FallbackIssueURL: string
  GitHubStatus: GitHubStatusData | null
  PRActions: PRActionCard[] | null
  PRActionsUnavailable?: boolean
  SummariesUnavailable?: boolean
  FromSurveyUnavailable?: boolean
  FollowupsUnavailable?: boolean
  DependenciesUnavailable?: boolean
  /** Station Lines and topbar data (web.SidebarData); absent renders the NAV_LINES fallback. */
  Sidebar?: SidebarData | null
}

export interface DependencyRefData {
  id: string
  display_id: string
  project: string
  status: string
  title: string
}

/** TicketLoad is the route-level load state; `missing` covers hidden and absent tickets alike. */
export type TicketLoad =
  | { state: 'loading' }
  | { state: 'missing' }
  | { state: 'error'; message: string }
  | { state: 'ready'; view: TicketView }

/** One load generation: its abort controller plus the single-flight state for its requests. */
interface TicketRun {
  ctl: AbortController
  path: string
  busy: boolean
  again: boolean
}

/**
 * eventConcernsTicket reports whether a /v1/events payload may change the viewed ticket: a
 * matching ticket or comment id, a dependency edge to it, a global resync, or a payload with no
 * ticket at all. Unrelated ticket events return false so they never trigger a reload.
 */
function eventConcernsTicket(data: unknown, ids: ReadonlySet<string>): boolean {
  if (!data || typeof data !== 'object') return true
  const ev = data as { type?: unknown; ticket_id?: unknown; display_id?: unknown }
  if (ev.type === 'resync_required' || ev.type === 'store.reindexed') return true
  const tid = typeof ev.ticket_id === 'string' ? ev.ticket_id : ''
  if (tid === '') return true
  if (ids.has(tid.toUpperCase())) return true
  return typeof ev.display_id === 'string' && ids.has(ev.display_id.toUpperCase())
}

/** ticketIDSet collects every identifier that names the viewed ticket or one of its edges. */
function ticketIDSet(routeID: string | undefined, view: TicketView | null): Set<string> {
  const ids = new Set<string>()
  const add = (s: string | undefined | null) => {
    if (s) ids.add(s.toUpperCase())
  }
  add(routeID)
  if (view) {
    add(view.Ticket.id)
    add(view.DisplayID)
    for (const a of view.Ticket.aliases ?? []) add(a)
    for (const r of [...(view.DependsOnRefs ?? []), ...(view.BlocksRefs ?? [])]) {
      add(r.id)
      add(r.display_id)
    }
  }
  return ids
}

/**
 * useTicketView loads the ticket view model and keeps it live. Background refreshes triggered by
 * /v1/events (matching events, resync, or a reconnect) are single-flight and burst-coalesced, keep
 * the loaded view on screen, and report transient failures as refreshError. A 404 becomes missing.
 */
export function useTicketView(
  id: string | undefined,
  opts: { eventSourceFactory?: (url: string) => EventSource } = {},
): { load: TicketLoad; live: LiveStatus; refreshError: string | null; reload: () => void } {
  const [load, setLoad] = useState<TicketLoad>({ state: 'loading' })
  const [refreshError, setRefreshError] = useState<string | null>(null)
  // readyRef mirrors the last good view synchronously, so async callbacks never read stale state.
  const readyRef = useRef<TicketView | null>(null)
  const runRef = useRef<TicketRun | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  // Start a request for the current generation, or queue one follow-up if one is running.
  const runLoad = useCallback(() => {
    const run = runRef.current
    if (!run || run.ctl.signal.aborted) return
    if (run.busy) {
      run.again = true
      return
    }
    run.busy = true
    run.again = false
    getUIView<TicketView>(run.path, run.ctl.signal)
      .then((view) => {
        if (run.ctl.signal.aborted) return
        readyRef.current = view
        setRefreshError(null)
        setLoad({ state: 'ready', view })
      })
      .catch((err: unknown) => {
        if (run.ctl.signal.aborted) return
        if (err instanceof UIError && err.status === 404) {
          readyRef.current = null
          setRefreshError(null)
          return setLoad({ state: 'missing' })
        }
        const message = err instanceof Error ? err.message : 'request failed'
        if (readyRef.current) setRefreshError(message)
        else setLoad({ state: 'error', message })
      })
      .finally(() => {
        run.busy = false
        if (run.ctl.signal.aborted) return
        if (run.again) runLoad()
      })
  }, [])

  // A new :id starts a fresh generation: abort the old one, drop its timers, show Loading once.
  useEffect(() => {
    readyRef.current = null
    setRefreshError(null)
    if (!id) {
      setLoad({ state: 'missing' })
      return
    }
    const ctl = new AbortController()
    runRef.current = {
      ctl,
      path: `/v1/ui/tickets/${encodeURIComponent(id)}`,
      busy: false,
      again: false,
    }
    setLoad({ state: 'loading' })
    runLoad()
    return () => {
      ctl.abort()
      if (timer.current) clearTimeout(timer.current)
      timer.current = undefined
    }
  }, [id, runLoad])

  // Throttle, not debounce: the first event in a burst arms one timer and the rest join it.
  const bump = useCallback(() => {
    if (timer.current) return
    timer.current = setTimeout(() => {
      timer.current = undefined
      runLoad()
    }, REFRESH_DEBOUNCE_MS)
  }, [runLoad])

  const live = useEventStream({
    onEvent: (data) => {
      if (eventConcernsTicket(data, ticketIDSet(id, readyRef.current))) bump()
    },
    // Every open reconciles: edits made before subscribing or while disconnected are picked up.
    onReconnect: bump,
    eventSourceFactory: opts.eventSourceFactory,
    // Ticket tabs share one /v1/events connection per browser profile, as the Go ticket view does.
    shared: true,
  })

  const reload = useCallback(() => runLoad(), [runLoad])
  return { load, live, refreshError, reload }
}

/** parseDirectory decodes the server's ProjectDirectoryJSON; malformed input yields no directory. */
export function parseDirectory(raw: string | undefined): ProjectDirectory | undefined {
  if (!raw) return undefined
  try {
    const parsed: unknown = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? (parsed as ProjectDirectory) : undefined
  } catch {
    return undefined
  }
}

/** externalBadge matches model.Ticket.ExternalBadge (adapter, PR marker, issue number). */
export function externalBadge(ref: ExternalRefData): string {
  if (!ref.adapter) return ''
  let label = ref.adapter.toUpperCase()
  if (ref.kind === 'pr') label += ' PR'
  const hash = ref.key?.lastIndexOf('#') ?? -1
  if (ref.key && hash >= 0) label += ` #${ref.key.slice(hash + 1)}`
  return label
}

function statusTone(status: string): Tone {
  switch (status) {
    case 'done':
    case 'closed':
    case 'resolved':
      return 'ok'
    case 'blocked':
    case 'open':
      return 'warn'
    case 'cancelled':
    case 'wontfix':
      return 'danger'
    case '':
      return 'neutral'
    default:
      return 'info'
  }
}

const isHTTP = (v: string) => /^https?:\/\//.test(v)

/** Accepted renders a priority or severity: proposed vs accepted when they differ. */
function Accepted({
  kind,
  value,
  proposed,
  status,
}: {
  kind: 'priority' | 'severity'
  value?: string
  proposed?: string
  status: string
}) {
  const chip = (v: string) => (
    <span className={kind === 'priority' ? `priority-chip prio-${v}` : `sev-chip sev-${v}`}>
      {v}
    </span>
  )
  if (proposed && proposed !== value) {
    return (
      <>
        <span className="muted">Proposed:</span> {chip(proposed)}
        {value ? (
          <>
            {' '}
            <span className="muted">→ Accepted:</span> {chip(value)}
          </>
        ) : (
          <>
            {' '}
            <span className="muted">→ Accepted:</span> <HonestValue value={null} />
          </>
        )}
      </>
    )
  }
  if (value) {
    return (
      <>
        {chip(value)}
        {proposed && (
          <>
            {' '}
            <span className="muted">
              {status === 'open' ? '(proposed by filer)' : '(accepted)'}
            </span>
          </>
        )}
      </>
    )
  }
  return <HonestValue value={null} />
}

function Field({ label, title, children }: { label: string; title?: string; children: ReactNode }) {
  return (
    <>
      <dt>{label}</dt>
      <dd title={title}>{children}</dd>
    </>
  )
}

/**
 * ReporterView mirrors Go `renderReporterHTML`: GitHub-synced tickets with a `context.author`
 * link to that GitHub profile with a `(via GitHub sync)` note; everything else renders the
 * shortened reporter as an actor link.
 */
function ReporterView({ t, projects }: { t: TicketData; projects?: ProjectDirectory }) {
  const author = t.external_ref?.adapter === 'github' ? githubAuthor(t) : ''
  if (author) {
    return (
      <>
        <a
          className="inspector-actor"
          href={`https://github.com/${encodeURIComponent(author)}`}
          target="_blank"
          rel="noopener noreferrer"
        >
          @{author}
        </a>{' '}
        <span className="muted">(via GitHub sync)</span>
      </>
    )
  }
  return (
    <ActorLink
      actor={t.reporter ?? ''}
      label={shortActorName(t.reporter)}
      className="inspector-actor"
      projects={projects}
    />
  )
}

function toGraphNodes(refs: DependencyRefData[] | null, relation: GraphNode['relation']) {
  return (refs ?? []).map<GraphNode>((r) => ({ ...r, relation, restricted: r.id === '' }))
}

function RelItem({
  rel,
  ref_,
}: {
  rel: string
  ref_: { id: string; display_id: string; status: string; title: string }
}) {
  const fullId = ref_.display_id || ref_.id
  const shortId = ref_.id || ref_.display_id
  return (
    <li className="inspector-rel-item">
      <div className="inspector-rel-head">
        <span className="inspector-rel-kind">{rel}</span>
        {ref_.id && ref_.display_id ? (
          <a
            className="inspector-rel-id"
            href={`/tickets/${encodeURIComponent(fullId)}`}
            title={fullId}
          >
            {shortId}
          </a>
        ) : (
          <span className="muted">hidden</span>
        )}
        <Badge tone={statusTone(ref_.status)}>{ref_.status || 'no status'}</Badge>
      </div>
      <div className="inspector-rel-title" title={ref_.title || undefined}>
        {ref_.title || 'untitled'}
      </div>
    </li>
  )
}

/** SurveyScorecard: metrics, a segmented progress bar (honest "no data" without targets), and chips. */
function SurveyScorecard({ view, projects }: { view: TicketView; projects?: ProjectDirectory }) {
  const ss = view.SurveyStatus
  if (!ss) return null
  const responded = ss.responded ?? []
  const acked = ss.acked ?? []
  const pending = ss.pending ?? []
  const skipped = ss.skipped ?? []
  const p = view.SurveyProgress
  const total = p.TotalTargets
  return (
    <section className="card survey-scorecard" aria-label="Survey responses">
      <h2>Survey Scorecard</h2>
      <table className="dense-table survey-metrics" aria-label="Survey metrics">
        <thead>
          <tr>
            <th>RESPONDED</th>
            <th>ACKED</th>
            <th>PENDING</th>
            <th>SKIPPED</th>
            <th>PROGRESS</th>
          </tr>
        </thead>
        <tbody>
          <tr>
            <td className="num-col">{responded.length}</td>
            <td className="num-col">{acked.length}</td>
            <td className="num-col">{pending.length}</td>
            <td className="num-col">{skipped.length}</td>
            <td>
              {total > 0 ? (
                <span
                  className="bar-inline"
                  role="progressbar"
                  aria-label="Survey progress"
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={p.RespondedPct}
                  title={`${responded.length} responded, ${acked.length} acked, ${pending.length} pending`}
                >
                  {p.RespondedPct > 0 && (
                    <i className="sp-seg sp-responded" style={{ width: `${p.RespondedPct}%` }} />
                  )}
                  {p.AckedPct > 0 && (
                    <i className="sp-seg sp-acked" style={{ width: `${p.AckedPct}%` }} />
                  )}
                  {p.PendingPct > 0 && (
                    <i className="sp-seg sp-pending" style={{ width: `${p.PendingPct}%` }} />
                  )}
                </span>
              ) : (
                <span className="val-nodata">no data</span>
              )}
            </td>
          </tr>
        </tbody>
      </table>
      <div className="survey-buckets">
        {(view.SurveyRespondedChips ?? []).length > 0 && (
          <div className="survey-bucket">
            <span className="survey-bucket-label survey-responded">Responded</span>
            <span className="survey-chips">
              {(view.SurveyRespondedChips ?? []).map((c) => (
                <ProjectCardLink
                  key={c.Project}
                  slug={c.Project}
                  projects={projects}
                  href={
                    c.CommentID ? `#${c.CommentID}` : `/?project=${encodeURIComponent(c.Project)}`
                  }
                  className="chip chip-responded"
                  title={
                    c.CommentID ? `Jump to ${c.Project}'s response (#${c.CommentID})` : undefined
                  }
                >
                  {c.Project}
                </ProjectCardLink>
              ))}
            </span>
          </div>
        )}
        {acked.length > 0 && (
          <div className="survey-bucket">
            <span className="survey-bucket-label survey-acked">Acked (no feedback)</span>
            <span className="survey-chips">
              {acked.map((s) => (
                <ProjectCardLink
                  key={s}
                  slug={s}
                  projects={projects}
                  href={`/?project=${encodeURIComponent(s)}`}
                  className="chip chip-acked"
                >
                  {s}
                </ProjectCardLink>
              ))}
            </span>
          </div>
        )}
        {pending.length > 0 && (
          <div className="survey-bucket">
            <span className="survey-bucket-label survey-pending">Pending</span>
            <span className="survey-chips">
              {pending.map((s) => (
                <ProjectCardLink
                  key={s}
                  slug={s}
                  projects={projects}
                  href={`/?project=${encodeURIComponent(s)}`}
                  className="chip chip-pending"
                >
                  {s}
                </ProjectCardLink>
              ))}
            </span>
          </div>
        )}
      </div>
    </section>
  )
}

function RelationshipsAndContext({ view }: { view: TicketView }) {
  const t = view.Ticket
  const deps = view.DependsOnRefs ?? []
  const blocks = view.BlocksRefs ?? []
  const followups = view.SurveyFollowups ?? []
  const ctxKeys = Object.keys(t.context ?? {})
    .filter((k) => !(k === 'survey' && view.FromSurvey))
    .sort()
  const hasRel = !!view.FromSurvey || deps.length > 0 || blocks.length > 0 || followups.length > 0
  const project = view.ProjectInfo
  if (!hasRel && ctxKeys.length === 0 && !project) return null
  return (
    <section className="inspector-section inspector-rel" aria-label="Relationships and context">
      <h3 className="inspector-h">Relationships &amp; Context</h3>
      {view.FromSurveyUnavailable && (
        <Notice tone="warn">Survey link unavailable (partial data).</Notice>
      )}
      {view.DependenciesUnavailable && (
        <Notice tone="warn">Dependency data unavailable (partial).</Notice>
      )}
      {view.FollowupsUnavailable && (
        <Notice tone="warn">Follow-up data unavailable (partial).</Notice>
      )}
      {hasRel && (
        <ul className="inspector-rel-list" aria-label="Relationships">
          {view.FromSurvey && (
            <RelItem
              rel="From Survey"
              ref_={{
                id: view.FromSurvey.ID,
                display_id: view.FromSurvey.DisplayID,
                status: view.FromSurvey.Status,
                title: view.FromSurvey.Title,
              }}
            />
          )}
          {deps.map((d) => (
            <RelItem key={`dep-${d.id}`} rel="Depends on" ref_={d} />
          ))}
          {blocks.map((b) => (
            <RelItem key={`blk-${b.id}`} rel="Blocks" ref_={b} />
          ))}
          {followups.map((f) => (
            <RelItem
              key={`fu-${f.Ticket.id}`}
              rel="Follow-up"
              ref_={{
                id: f.Ticket.id,
                display_id: f.DisplayID,
                status: f.Ticket.status,
                title: f.Ticket.title,
              }}
            />
          ))}
        </ul>
      )}
      {ctxKeys.length > 0 && (
        <dl className="inspector-dl inspector-ctx">
          {ctxKeys.map((k) => {
            const v = t.context?.[k] ?? ''
            return (
              <Field key={k} label={k}>
                <span className="context-val">
                  {isHTTP(v) ? (
                    <a href={v} target="_blank" rel="noopener noreferrer">
                      {v}
                    </a>
                  ) : (
                    v
                  )}
                </span>
              </Field>
            )
          })}
        </dl>
      )}
      {project && (
        <div className="inspector-links">
          {project.VantageURL && (
            <a
              className="ext-btn ext-vantage"
              href={project.VantageURL}
              target="_blank"
              rel="noopener"
            >
              Open in Vantage ↗
            </a>
          )}
          {project.RepoURL && (
            <a className="ext-btn ext-github" href={project.RepoURL} target="_blank" rel="noopener">
              {project.Repo} ↗
            </a>
          )}
        </div>
      )}
    </section>
  )
}

/**
 * Inspector is the Ticket Info aside. It is `position: sticky` (see TicketPage.css), so it stays
 * in view while the discussion scrolls.
 */
function Inspector({
  view,
  onChanged,
  projects,
}: {
  view: TicketView
  onChanged?: () => void
  projects?: ProjectDirectory
}) {
  const t = view.Ticket
  const ext = t.external_ref ?? null
  return (
    <aside className="ticket-inspector" aria-label="Ticket info" data-sticky="true">
      <h2>Ticket info</h2>
      <dl className="inspector-dl">
        <Field label="Project">
          <a href={`/?project=${encodeURIComponent(t.project)}`}>@{t.project}</a>
        </Field>
        <Field label="Kind">{t.kind || <HonestValue value={null} />}</Field>
        <Field label="Status">
          <Badge tone={statusTone(t.status)}>{t.status || 'no status'}</Badge>
        </Field>
        <Field label="Priority">
          <Accepted
            kind="priority"
            value={t.priority}
            proposed={t.proposed_priority}
            status={t.status}
          />
        </Field>
        <Field label="Severity">
          <Accepted
            kind="severity"
            value={t.severity}
            proposed={t.proposed_severity}
            status={t.status}
          />
        </Field>
        <Field label="Reporter" title={t.reporter ?? ''}>
          {t.reporter ? <ReporterView t={t} projects={projects} /> : <HonestValue value={null} />}
        </Field>
        {t.trust && (
          <Field label="Trust">
            <Badge tone="neutral">{`trust ${t.trust}`}</Badge>
          </Field>
        )}
        {t.provenance && (
          <Field label="Provenance">
            <Badge tone="neutral">{`provenance ${t.provenance}`}</Badge>
          </Field>
        )}
        {t.sensitivity && (
          <Field label="Sensitivity">
            <Badge tone="warn">{`sensitivity ${t.sensitivity}`}</Badge>
          </Field>
        )}
        <Field label="Created">
          <RelativeTime value={t.created_at} />
        </Field>
        <Field label="Updated">
          <RelativeTime value={t.updated_at} />
        </Field>
        {t.aliases && t.aliases.length > 0 && (
          <Field label="Formerly">
            {t.aliases.map((a) => (
              <span key={a} className="alias-tag">
                {a}{' '}
              </span>
            ))}
          </Field>
        )}
        {t.topics && t.topics.length > 0 && (
          <Field label="Topics">
            {t.topics.map((tp) => (
              <a key={tp} href={`/?topic=${encodeURIComponent(tp)}`} className="topic-chip">
                <Badge>#{tp}</Badge>
              </a>
            ))}
          </Field>
        )}
        {t.labels && t.labels.length > 0 && (
          <Field label="Labels">
            {t.labels.map((l) => (
              <Badge key={l}>{l}</Badge>
            ))}
          </Field>
        )}
        {t.watchers && t.watchers.length > 0 && (
          <Field label="Watchers">
            {t.watchers.map((wa, i) => (
              <span key={wa}>
                {i > 0 && ', '}
                <ActorLink
                  actor={wa}
                  label={shortActorName(wa)}
                  className="label"
                  projects={projects}
                />
              </span>
            ))}
          </Field>
        )}
        {(ext?.url || ext?.key) && (
          <Field label="External">
            {ext?.url ? (
              <a href={ext.url} target="_blank" rel="noopener noreferrer">
                {ext.key || 'GitHub'} ↗
              </a>
            ) : (
              <span>{ext?.key}</span>
            )}
            {ext?.state && (
              <>
                {' '}
                <Badge tone="info">{`GitHub ${ext.state}`}</Badge>
              </>
            )}
          </Field>
        )}
      </dl>
      <RelationshipsAndContext view={view} />
      {view.ShowFileOnGitHubPanel ? (
        <UpstreamFilingPanel view={view} onChanged={onChanged} />
      ) : null}
    </aside>
  )
}

/** TicketDetail is the pure render of a ticket view model (two columns: main + sticky inspector). */
export function TicketDetail({ view, onChanged }: { view: TicketView; onChanged?: () => void }) {
  const t = view.Ticket
  const projects = useMemo(
    () => parseDirectory(view.ProjectDirectoryJSON),
    [view.ProjectDirectoryJSON],
  )
  const isGitHub = t.external_ref?.adapter === 'github'
  const badge = t.external_ref ? externalBadge(t.external_ref) : ''
  const comments = view.CommentTree ?? []
  // Dependencies sit directly under the header whenever they exist or are unavailable, so the graph
  // stays above the 1280×800 fold ahead of PR panels, the body, and the survey scorecard (§10.2).
  const hasDeps = (view.DependsOnRefs?.length ?? 0) > 0 || (view.BlocksRefs?.length ?? 0) > 0
  const depsFirst = hasDeps || Boolean(view.DependenciesUnavailable)
  const deps = (
    <Band title="Dependencies">
      <DependencyGraph
        center={{
          display_id: view.DisplayID,
          title: t.title,
          project: t.project,
          status: t.status,
        }}
        dependsOn={toGraphNodes(view.DependsOnRefs, 'depends_on')}
        blocks={toGraphNodes(view.BlocksRefs, 'blocks')}
        unavailable={view.DependenciesUnavailable}
      />
    </Band>
  )
  return (
    <article className="ticket-detail" data-testid="ticket-detail" aria-labelledby="ticket-title">
      <div className="ticket-layout">
        <div className="ticket-main">
          <header className="ticket-header detail-head">
            <p className="ticket-kicker detail-id-row">
              <code className="detail-id">{t.id}</code>
              {t.slug && <span className="detail-slug">{t.slug}</span>}
              <Badge tone={statusTone(t.status)}>{t.status || 'no status'}</Badge>
              <Badge tone="neutral">{t.kind}</Badge>
              {badge && t.external_ref?.url && (
                <a
                  className="external-badge"
                  href={t.external_ref.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  title={t.external_ref.key || undefined}
                >
                  {badge}
                </a>
              )}
              {badge && !t.external_ref?.url && (
                <span className="external-badge" title={t.external_ref?.key || undefined}>
                  {badge}
                </span>
              )}
              {view.SurveyStatus && <span className="survey-pill">SURVEY</span>}
              {t.lifecycle_state === 'quarantined' && <Badge tone="danger">QUARANTINED</Badge>}
              {t.trust && <Badge tone="neutral">{`trust ${t.trust}`}</Badge>}
              {t.sensitivity && <Badge tone="warn">{`sensitivity ${t.sensitivity}`}</Badge>}
              {t.provenance && <Badge tone="neutral">{`provenance ${t.provenance}`}</Badge>}
            </p>
            <h1 id="ticket-title">{t.title}</h1>
          </header>
          {depsFirst && deps}
          <PRMetaStrip
            direction={t.external_ref?.direction}
            headSHA={t.external_ref?.head_sha}
            ciStatus={t.context?.ci_status}
            sourceRef={t.source_ref}
          />
          <PRActionsPanel
            actions={view.PRActions}
            unavailable={view.PRActionsUnavailable}
            readOnly={view.ReadOnly}
            onChanged={onChanged ?? (() => undefined)}
          />
          <section className="detail-body" aria-label="Body">
            {t.body && t.body.trim() !== '' ? (
              <MarkdownView source={t.body} projects={projects} className="markdown-body" />
            ) : (
              <p className="muted">
                <em>No description provided.</em>
              </p>
            )}
          </section>
          {!depsFirst && deps}
          {view.ShowUpstreamSyncTip && (
            <div className="upstream-sync-tip" role="note">
              <strong>Tip:</strong> This issue is linked to GitHub. Enable Phase 1{' '}
              <code>sync.github</code> in <code>{t.project}/project.yaml</code> with the snippet
              below to sync replies back into Flapboard.
              <div className="upstream-sync-snippet">
                <CmdCopy command="sync: {github: {issues: true}}" />
              </div>
            </div>
          )}
          <SurveyScorecard view={view} projects={projects} />
          <Band title={`Discussion (${view.CommentCount ?? comments.length})`}>
            {isGitHub && (
              <p className="comments-note muted">
                Internal notes stay local; public replies wait in <a href="/outbox">Outbox</a>.
              </p>
            )}
            <CommentThread
              nodes={comments}
              external={isGitHub}
              projects={projects}
              outbox={isGitHub ? { ticketId: t.id, readOnly: view.ReadOnly, onChanged } : undefined}
            />
          </Band>
        </div>
        <Inspector view={view} onChanged={onChanged} projects={projects} />
      </div>
    </article>
  )
}

/** HumanAuthControl: a certified human badge, or the calm unlock disclosure for unverified sessions. */
function HumanAuthControl({ sidebar }: { sidebar?: SidebarData | null }) {
  if (sidebar?.HumanAuthenticated) {
    return (
      <span
        className="human-auth-badge human-verified"
        title="Valid host-signed human browser session"
      >
        Certified Human
      </span>
    )
  }
  const origin = sidebar?.HumanAuthOrigin?.trim() ?? ''
  const command = origin ? `flapboard auth browser --url ${origin}` : 'flapboard auth browser'
  return (
    <details className="human-auth-badge human-unverified">
      <summary title="Human approval locked — click for unlock command">
        Allegedly a Bot (unverified)
      </summary>
      <div className="human-auth-hint">
        <p>Human approvals require a host-signed session cookie. Run on the host:</p>
        <CmdCopy command={command} />
      </div>
    </details>
  )
}

/**
 * TicketChrome is the ticket route's header inside the shared AppShell: the breadcrumb trail, the
 * mode and link-target badges, human-auth status, and the back link to the project line.
 */
function TicketChrome({
  ticket,
  sidebar,
}: {
  ticket: { id: string; project: string }
  sidebar?: SidebarData | null
}) {
  return (
    <header className="ticket-topbar-page">
      <nav className="ticket-crumbs" aria-label="Breadcrumb">
        <a href="/">concourse</a> /{' '}
        <a href={`/?project=${encodeURIComponent(ticket.project)}`}>{ticket.project}</a> /{' '}
        <strong>{ticket.id}</strong>
      </nav>
      <div className="ticket-topbar-group">
        <HumanAuthControl sidebar={sidebar} />
        <a href={`/?project=${encodeURIComponent(ticket.project)}`} className="ds-btn">
          ← {ticket.project}
        </a>
      </div>
    </header>
  )
}

/**
 * TicketState renders every route state inside the shared AppShell (topbar + Lines rail + the single
 * `<main>`): the ready detail, or the loading, not-found, and error states. The shell's sidebar
 * data comes from the ready view only; the other states fall back to NAV_LINES.
 */
export function TicketState({
  id,
  load,
  onChanged,
  live,
  refreshError,
  initialTheme,
}: {
  id?: string
  load: TicketLoad
  onChanged?: () => void
  live?: LiveStatus
  /** Set when a background refresh failed; the last loaded view stays on screen. */
  refreshError?: string | null
  /** Storybook / fixture override of the stored Dark/Light theme. */
  initialTheme?: ThemePref
}) {
  if (load.state === 'ready') {
    const view = load.view
    return (
      <AppShell
        lines={NAV_LINES}
        sidebar={view.Sidebar}
        station={{ dev: view.DevMode, readOnly: view.ReadOnly, live }}
        initialTheme={initialTheme}
      >
        <div className="ds-page ticket-page">
          <TicketChrome
            ticket={{ id: view.Ticket.id, project: view.Ticket.project }}
            sidebar={view.Sidebar}
          />
          {refreshError && <StaleBanner error={refreshError} onRetry={() => onChanged?.()} />}
          <TicketDetail view={view} onChanged={onChanged} />
        </div>
      </AppShell>
    )
  }
  let body: ReactNode
  if (load.state === 'loading') {
    body = (
      <p role="status" aria-busy="true">
        Loading ticket…
      </p>
    )
  } else if (load.state === 'missing') {
    body = (
      <EmptyState title="Ticket not found">
        No ticket matches <code>{id ?? ''}</code>, or it is not visible to you.
      </EmptyState>
    )
  } else {
    body = <Notice tone="danger">Could not load this ticket ({load.message}).</Notice>
  }
  // The live indicator is omitted while loading: the loading text owns the only status role there.
  const station: StationIndicators = { live: load.state === 'loading' ? undefined : live }
  return (
    <AppShell lines={NAV_LINES} station={station} initialTheme={initialTheme}>
      <div className="ds-page ticket-page">{body}</div>
    </AppShell>
  )
}

/** TicketPage is the /tickets/:id route: loads the view model and renders it with honest states. */
export default function TicketPage() {
  const { id } = useParams()
  // Keyed by :id so navigating to another ticket remounts: the old stream and timers close.
  return <TicketRoute key={id ?? ''} id={id} />
}

/** BASE_TITLE is the document title when no ticket is shown. */
const BASE_TITLE = 'Flapboard'

/**
 * formatTicketTitle mirrors the Go ticket page's <title>: a [DEV] or [RO] prefix (DEV wins), then
 * `<ID>: <Title> · Flapboard`.
 */
export function formatTicketTitle(view: TicketView): string {
  const prefix = view.DevMode ? '[DEV] ' : view.ReadOnly ? '[RO] ' : ''
  return `${prefix}${view.Ticket.id}: ${view.Ticket.title} · ${BASE_TITLE}`
}

/** fragmentID decodes a location hash to an element id, falling back to the raw text when malformed. */
function fragmentID(hash: string): string {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash
  try {
    return decodeURIComponent(raw)
  } catch {
    return raw
  }
}

/**
 * arriveAt scrolls the element with the given id into view and focuses its permalink. A comment
 * target scrolls its `.comment-node` and focuses the `#<cid>` anchor. Unknown ids are a no-op.
 */
function arriveAt(id: string) {
  if (!id) return
  const el = document.getElementById(id)
  if (!el) return
  const node = el.closest<HTMLElement>('.comment-node') ?? el
  const focusEl = node === el ? el : (node.querySelector<HTMLElement>('a.comment-id') ?? node)
  if (typeof node.scrollIntoView === 'function') node.scrollIntoView({ block: 'start' })
  node.setAttribute('data-arrived', 'true')
  if (
    !focusEl.hasAttribute('tabindex') &&
    !focusEl.matches('a[href], button, input, textarea, select')
  ) {
    focusEl.tabIndex = -1
  }
  focusEl.focus({ preventScroll: true })
}

/**
 * useFragmentArrival arrives at the URL fragment once the ticket view is ready (the comment targets
 * are mounted by then). It runs once per distinct hash: live refreshes of the same view do not.
 */
function useFragmentArrival(hash: string, ready: boolean) {
  const handled = useRef<string | null>(null)
  useEffect(() => {
    if (!ready || handled.current === hash) return
    handled.current = hash
    arriveAt(fragmentID(hash))
  }, [hash, ready])
}

function TicketRoute({ id }: { id: string | undefined }) {
  const { load, live, refreshError, reload } = useTicketView(id)
  useFragmentArrival(useLocation().hash, load.state === 'ready')
  // Title follows the loaded ticket (including live title changes) and resets off the ready state.
  useEffect(() => {
    document.title = load.state === 'ready' ? formatTicketTitle(load.view) : BASE_TITLE
    return () => {
      document.title = BASE_TITLE
    }
  }, [load])
  return (
    <TicketState id={id} load={load} onChanged={reload} live={live} refreshError={refreshError} />
  )
}
