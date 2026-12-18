import { lookupProjectInfo, ProjectCardLink } from './ProjectCard'
import type { ProjectDirectory } from './MarkdownView'

/**
 * actorSlug extracts `<slug>` from `project:<slug>/...`, or '' when the actor is not a project
 * actor. Mirrors Go `ActorSlug` (internal/web/links.go).
 */
export function actorSlug(actor: string | null | undefined): string {
  const a = (actor ?? '').trim()
  if (!a.startsWith('project:')) return ''
  const rest = a.slice('project:'.length)
  const i = rest.indexOf('/')
  return i >= 0 ? rest.slice(0, i) : rest
}

/**
 * shortActorName trims an actor and strips the `project:` prefix and `/agent` suffix. Mirrors Go
 * `shortActorName` (internal/web/embed.go).
 */
export function shortActorName(actor: string | null | undefined): string {
  let a = (actor ?? '').trim()
  if (a.startsWith('project:')) a = a.slice('project:'.length)
  if (a.endsWith('/agent')) a = a.slice(0, -'/agent'.length)
  return a
}

/** GitHubTicketLike is the subset of a ticket that GitHub author attribution reads. */
export interface GitHubTicketLike {
  context?: Record<string, string> | null
}

/**
 * githubAuthor returns `context.author` trimmed with a leading `@` stripped, or '' when absent.
 * Mirrors Go `githubAuthor` (internal/web/embed.go).
 */
export function githubAuthor(ticket: GitHubTicketLike): string {
  const ctx = ticket.context
  if (!ctx || !Object.prototype.hasOwnProperty.call(ctx, 'author')) return ''
  const raw = typeof ctx.author === 'string' ? ctx.author : ''
  const trimmed = raw.trim()
  return trimmed.startsWith('@') ? trimmed.slice(1) : trimmed
}

export interface ActorLinkProps {
  actor: string
  label?: string
  className?: string
  projects?: ProjectDirectory
}

/**
 * ActorLink mirrors Go `LinkContext.ActorLink`: a `project:<slug>/...` actor whose slug is in the
 * directory renders as a board link with a project card; any other actor renders a titled span.
 */
export function ActorLink({ actor, label, className, projects }: ActorLinkProps) {
  const shown = label === undefined || label === '' ? actor : label
  const cls = className ?? ''
  const slug = actorSlug(actor)
  const info = slug ? lookupProjectInfo(projects, slug) : undefined
  if (!slug || !info) {
    return (
      <span className={cls} title={actor.trim()}>
        {shown}
      </span>
    )
  }
  return (
    <ProjectCardLink
      slug={info.slug}
      projects={projects}
      href={info.board_url}
      className={`${cls} project-ref`.trim()}
      actor={actor.trim()}
    >
      {shown}
    </ProjectCardLink>
  )
}
