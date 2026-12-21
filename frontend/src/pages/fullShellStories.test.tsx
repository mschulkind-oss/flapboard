import { composeStories } from '@storybook/react-vite'
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as BoardStories from './BoardPage.stories'
import * as FeedbackStories from './FeedbackPage.stories'
import * as OutboxStories from './OutboxPage.stories'
import * as RoadmapStories from './RoadmapPage.stories'
import * as SidingsStories from './SidingsPage.stories'
import * as SurveysStories from './SurveysPage.stories'
import * as TicketStories from './TicketPage.stories'

/** Full-shell stories: the shell is present once, with the topbar, rail, and one `main`. */
const SUITES = {
  Board: BoardStories,
  Feedback: FeedbackStories,
  Outbox: OutboxStories,
  Roadmap: RoadmapStories,
  Sidings: SidingsStories,
  Surveys: SurveysStories,
  Ticket: TicketStories,
} as const

const SHELL_STORY = /^(FullShell|Desktop1280|Mobile390)/

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('full-shell stories', () => {
  for (const [suite, mod] of Object.entries(SUITES)) {
    const stories = composeStories(mod as Parameters<typeof composeStories>[0])
    const names = Object.keys(stories).filter((name) => SHELL_STORY.test(name))

    it(`${suite} exports at least one full-shell story`, () => {
      expect(names.length).toBeGreaterThan(0)
    })

    for (const name of names) {
      it(`${suite}/${name} renders one shell with no unexpected console errors`, () => {
        const errors = vi.spyOn(console, 'error').mockImplementation(() => {})
        const Story = stories[name as keyof typeof stories] as React.ComponentType
        const { container, unmount } = render(<Story />)

        expect(container.querySelectorAll('.ds-shell')).toHaveLength(1)
        expect(container.querySelectorAll('header.ds-topbar')).toHaveLength(1)
        expect(container.querySelectorAll('nav.ds-sidebar')).toHaveLength(1)
        expect(container.querySelectorAll('main.ds-main')).toHaveLength(1)
        expect(container.querySelectorAll('main')).toHaveLength(1)

        const unexpected = errors.mock.calls.filter(
          (args) => !String(args[0]).includes('not wrapped in act'),
        )
        expect(unexpected).toEqual([])
        unmount()
      })
    }
  }
})
