import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ActorLink, actorSlug, githubAuthor, shortActorName } from './ActorLink'
import type { ProjectDirectory } from './MarkdownView'

const directory: ProjectDirectory = {
  tillr: {
    slug: 'tillr',
    display_name: 'Tillr',
    type: 'Concourse',
    board_url: '/?project=tillr',
    open_count: 1,
    total_count: 3,
    topics: [],
  },
}

describe('actorSlug', () => {
  it('extracts the slug from project actors only', () => {
    expect(actorSlug('project:tillr/agent')).toBe('tillr')
    expect(actorSlug('  project:tillr/agent  ')).toBe('tillr')
    expect(actorSlug('project:tillr')).toBe('tillr')
    expect(actorSlug('human:matt')).toBe('')
    expect(actorSlug('')).toBe('')
    expect(actorSlug(undefined)).toBe('')
    expect(actorSlug('project:/agent')).toBe('')
  })
})

describe('shortActorName', () => {
  it('trims whitespace and strips the project prefix and agent suffix', () => {
    expect(shortActorName('  project:tillr/agent ')).toBe('tillr')
    expect(shortActorName('project:tillr')).toBe('tillr')
    expect(shortActorName('tillr/agent')).toBe('tillr')
    expect(shortActorName('human:matt')).toBe('human:matt')
    expect(shortActorName('constructor')).toBe('constructor')
    expect(shortActorName(null)).toBe('')
  })
})

describe('githubAuthor', () => {
  it('strips a leading @ and returns empty when absent', () => {
    expect(githubAuthor({ context: { author: '@octocat' } })).toBe('octocat')
    expect(githubAuthor({ context: { author: '  octocat ' } })).toBe('octocat')
    expect(githubAuthor({ context: { author: '' } })).toBe('')
    expect(githubAuthor({ context: null })).toBe('')
    expect(githubAuthor({})).toBe('')
  })

  it('ignores inherited prototype keys', () => {
    expect(githubAuthor({ context: {} })).toBe('')
    expect(
      githubAuthor({ context: Object.create({ author: '@ghost' }) as Record<string, string> }),
    ).toBe('')
  })
})

describe('ActorLink', () => {
  it('renders a directory-known project actor as a board link with data attributes', () => {
    render(
      <ActorLink
        actor="project:tillr/agent"
        label="tillr"
        className="inspector-actor"
        projects={directory}
      />,
    )
    const link = screen.getByRole('link', { name: 'tillr' })
    expect(link).toHaveClass('inspector-actor', 'project-ref')
    expect(link).toHaveAttribute('href', '/?project=tillr')
    expect(link).toHaveAttribute('data-project-slug', 'tillr')
    expect(link).toHaveAttribute('data-actor', 'project:tillr/agent')
    fireEvent.focus(link)
    expect(screen.getByTestId('project-card')).toBeInTheDocument()
  })

  it('uses the full actor as the label when none is given', () => {
    render(<ActorLink actor="project:tillr/agent" projects={directory} />)
    expect(screen.getByRole('link', { name: 'project:tillr/agent' })).toBeInTheDocument()
  })

  it('renders unknown project actors and human actors as titled spans', () => {
    const { rerender } = render(
      <ActorLink
        actor="project:ghost/agent"
        label="ghost"
        className="label"
        projects={directory}
      />,
    )
    const ghost = screen.getByText('ghost')
    expect(ghost.tagName).toBe('SPAN')
    expect(ghost).toHaveClass('label')
    expect(ghost).toHaveAttribute('title', 'project:ghost/agent')
    expect(screen.queryByRole('link')).toBeNull()

    rerender(<ActorLink actor="  human:matt " projects={undefined} />)
    const human = screen.getByText('human:matt')
    expect(human.tagName).toBe('SPAN')
    expect(human).toHaveAttribute('title', 'human:matt')
  })

  it('does not match prototype keys such as constructor', () => {
    render(<ActorLink actor="project:constructor/agent" label="constructor" projects={directory} />)
    expect(screen.queryByRole('link')).toBeNull()
    expect(screen.getByText('constructor')).toHaveAttribute('title', 'project:constructor/agent')
  })
})
