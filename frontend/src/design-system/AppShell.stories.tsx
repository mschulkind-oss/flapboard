import type { Meta, StoryObj } from '@storybook/react-vite'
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
    return <AppShell key={theme} {...args} initialTheme={theme} />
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
