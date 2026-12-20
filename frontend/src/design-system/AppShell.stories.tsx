import type { Meta, StoryObj } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { AppShell } from './AppShell'

const lines = [
  { label: 'Concourse board', href: '/' },
  { label: 'Sidings', href: '/sidings' },
  { label: 'Surveys', href: '/surveys' },
  { label: 'Outbox', href: '/outbox' },
  { label: 'Roadmap', href: '/roadmap' },
  { label: 'Feedback', href: '/feedback' },
]

const meta = {
  title: 'Design System/AppShell',
  component: AppShell,
  args: { lines, children: <p>Page content</p> },
  // Follow the Storybook toolbar theme. `key` remounts the shell when the toolbar changes.
  render: (args, context) => {
    const theme = context.globals.theme === 'light' ? 'light' : 'dark'
    return (
      <MemoryRouter>
        <AppShell key={theme} {...args} initialTheme={theme} />
      </MemoryRouter>
    )
  },
} satisfies Meta<typeof AppShell>

export default meta
type Story = StoryObj<typeof meta>

export const Normal: Story = {}
export const LongLines: Story = {
  args: {
    lines: [
      ...lines,
      {
        label:
          'A very long siding name that wraps across the narrow sidebar column without breaking layout',
        href: '/x',
      },
    ],
  },
}
export const Narrow: Story = {
  globals: { viewport: 'mobile390' },
}

export const AutoThemeWithLiveCounts: Story = {
  args: {
    sidebar: {
      OutboxCount: 4,
      ActiveSurveyCount: 2,
      RoadmapCount: 1,
      InboxItem: { Slug: 'inbox', DisplayName: 'Inbox', OpenCount: 3, TotalCount: 9 },
      TopProjects: [
        { Slug: 'flapboard', DisplayName: 'flapboard', OpenCount: 7, TotalCount: 24 },
        { Slug: 'tillr', DisplayName: 'tillr', OpenCount: 2, TotalCount: 15 },
      ],
    },
  },
  render: (args) => (
    <MemoryRouter initialEntries={['/?project=flapboard']}>
      <AppShell {...args} initialTheme="auto" />
    </MemoryRouter>
  ),
}

export const ActiveInbox: Story = {
  args: {
    sidebar: {
      OutboxCount: 2,
      InboxItem: { Slug: 'inbox', DisplayName: 'Inbox', OpenCount: 5, TotalCount: 8 },
      TopProjects: [{ Slug: 'flapboard', DisplayName: 'flapboard', OpenCount: 4, TotalCount: 12 }],
    },
  },
  render: (args) => (
    <MemoryRouter initialEntries={['/?project=inbox']}>
      <AppShell {...args} />
    </MemoryRouter>
  ),
}
