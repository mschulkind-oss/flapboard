import type { Meta, StoryObj } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { SidingsContent } from './SidingsPage'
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

export const Populated: Story = {}

// The server applies q, so the filtered fixture carries only the matching rows.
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

export const Empty: Story = {
  args: { view: SIDINGS_VIEW_EMPTY, live: 'RECONNECTING' },
}

export const Dark: Story = {
  globals: { theme: 'dark' },
}

export const Light: Story = {
  globals: { theme: 'light' },
}
