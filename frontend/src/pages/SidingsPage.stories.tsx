import type { Meta, StoryObj } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { SidingsContent, type SidingsWireView } from './SidingsPage'
import { SIDINGS_VIEW, SIDINGS_VIEW_EMPTY } from './boardFixtures'

const meta: Meta<typeof SidingsContent> = {
  title: 'Pages/Sidings',
  component: SidingsContent,
  decorators: [
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  args: {
    live: 'LIVE',
    filters: { q: '', source: '', status: '' },
    onFiltersChange: () => {},
    view: SIDINGS_VIEW,
  },
}
export default meta

type Story = StoryObj<typeof SidingsContent>

/** Unfiltered queue: six DispatchTable columns including LINE, counted status segments. */
export const Populated: Story = {}

/** Scoped to one siding: LINE is hidden and the Clear control is visible. */
export const Scoped: Story = {
  args: {
    filters: { q: '', source: 'partner-api', status: '' },
    view: {
      ...SIDINGS_VIEW,
      Tickets: (SIDINGS_VIEW.Tickets ?? []).filter((r) => r.Ticket.project === 'partner-api'),
    },
  },
}

/** The server applies q, so the filtered fixture carries only the matching rows. */
const q = 'webhook'
export const Filtered: Story = {
  args: {
    filters: { q, source: 'partner-api', status: 'resolved' },
    view: {
      ...SIDINGS_VIEW,
      Tickets: (SIDINGS_VIEW.Tickets ?? []).filter((r) => r.Ticket.title.toLowerCase().includes(q)),
    },
  },
}

/** Zero sidings: the onboarding empty state stays visible above the queue. */
export const Empty: Story = {
  args: { view: SIDINGS_VIEW_EMPTY, live: 'RECONNECTING' },
}

/** Source directory and summary are unavailable; the page states it honestly. */
export const Unavailable: Story = {
  args: {
    view: {
      ...SIDINGS_VIEW,
      SourcesUnavailable: true,
      SummaryUnavailable: true,
      CommentCountsUnavailable: true,
    } as SidingsWireView,
  },
}

/** Host readiness is off, so the upstream disclosure carries the CLI rungs when expanded. */
export const UpstreamOff: Story = {
  args: {
    view: {
      ...SIDINGS_VIEW,
      GitHubStatus: {
        gh_installed: true,
        gh_authenticated: true,
        upstream_enabled: false,
        ready: false,
        read_only: true,
      },
    } as SidingsWireView,
  },
}

export const Dark: Story = {
  globals: { theme: 'dark' },
}

export const Light: Story = {
  globals: { theme: 'light' },
}

export const Mobile390: Story = {
  globals: { viewport: 'mobile390' },
}
