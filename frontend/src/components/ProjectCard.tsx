import { useEffect, useId, useState, type ReactNode } from 'react'
import { safeLinkHref } from '../api/safeUrl'
import type { ProjectDirectory, ProjectInfo } from './MarkdownView'
import './ProjectCard.css'

/**
 * lookupProjectInfo resolves a slug against the directory by lower-cased own property only,
 * so prototype keys such as `constructor` never resolve as metadata.
 */
export function lookupProjectInfo(
  projects: ProjectDirectory | undefined,
  slug: string,
): ProjectInfo | undefined {
  if (!projects) return undefined
  const key = slug.toLowerCase()
  if (!Object.prototype.hasOwnProperty.call(projects, key)) return undefined
  return projects[key] ?? undefined
}

export interface ProjectCardLinkProps {
  slug: string
  projects?: ProjectDirectory
  href: string
  className?: string
  title?: string
  actor?: string
  children: ReactNode
}

/**
 * ProjectCardLink is a chip link with a Go-parity `.project-card` tooltip. The card opens on
 * pointer hover and keyboard focus, closes on leave/blur or Escape, and is omitted entirely
 * (with no aria-describedby) when the slug has no directory metadata.
 */
export function ProjectCardLink({
  slug,
  projects,
  href,
  className,
  title,
  actor,
  children,
}: ProjectCardLinkProps) {
  const [open, setOpen] = useState(false)
  const cardId = useId()
  const info = lookupProjectInfo(projects, slug)
  const showCard = open && info !== undefined

  useEffect(() => {
    if (!showCard) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [showCard])

  return (
    <span
      className="project-card-link"
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
      onFocus={() => setOpen(true)}
      onBlur={() => setOpen(false)}
      onKeyDown={(e) => {
        if (e.key === 'Escape') setOpen(false)
      }}
    >
      <a
        href={safeLinkHref(href, '/')}
        className={className}
        title={title}
        data-project-slug={slug}
        data-actor={actor}
        aria-describedby={showCard ? cardId : undefined}
      >
        {children}
      </a>
      {showCard && info && (
        <div id={cardId} role="tooltip" className="project-card" data-testid="project-card">
          <div className="pc-head">
            <strong className="pc-name">{info.display_name || info.slug}</strong>
            <span className="pc-slug">{`@${info.slug}`}</span>
            {info.type && <span className={`pc-type pc-type-${info.type}`}>{info.type}</span>}
          </div>
          {actor && <div className="pc-actor">{`Actor: ${actor}`}</div>}
          {info.description && <div className="pc-desc">{info.description}</div>}
          <div className="pc-counts">{`${info.open_count} open · ${info.total_count} total`}</div>
          {info.repo && <div className="pc-repo">{info.repo}</div>}
          {info.topics && info.topics.length > 0 && (
            <div className="pc-topics">
              {info.topics.map((topic) => (
                <span key={topic} className="pc-topic">
                  {topic}
                </span>
              ))}
            </div>
          )}
        </div>
      )}
    </span>
  )
}
