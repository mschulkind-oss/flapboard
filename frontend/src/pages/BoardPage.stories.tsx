import type { Meta, StoryObj } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { BoardContent } from './BoardPage'
import { BOARD_VIEW, BOARD_VIEW_EMPTY, BOARD_VIEW_FRESH } from './boardFixtures'

const meta: Meta<typeof BoardContent> = {
  title: 'Pages/Concourse board',
  component: BoardContent,
  decorators: [
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  args: {
    live: 'LIVE',
    filters: {
      q: '',
      project: '',
      status: '',
      kind: '',
      window: '',
      priority: '',
      severity: '',
      topic: '',
      label: '',
    },
    onFiltersChange: () => {},
    view: BOARD_VIEW,
  },
}
export default meta

type Story = StoryObj<typeof BoardContent>

export const Populated: Story = {}

// The server applies q, so the filtered fixture carries only the matching rows.
const q = 'sparkline'
export const Filtered: Story = {
  args: {
    filters: {
      q,
      project: 'alpha',
      status: '',
      kind: '',
      window: '7d',
      priority: '',
      severity: '',
      topic: '',
      label: '',
    },
    view: {
      ...BOARD_VIEW,
      Tickets: (BOARD_VIEW.Tickets ?? []).filter((r) => r.Ticket.title.toLowerCase().includes(q)),
    },
  },
}

export const Empty: Story = {
  args: { view: BOARD_VIEW_EMPTY, live: 'RECONNECTING' },
}

export const FreshStore: Story = {
  args: { view: BOARD_VIEW_FRESH },
}

export const FilterMiss: Story = {
  args: {
    filters: {
      q: 'nothing-matches',
      project: '',
      status: '',
      kind: '',
      window: '',
      priority: '',
      severity: '',
      topic: '',
      label: '',
    },
    view: BOARD_VIEW_EMPTY,
  },
}

export const Dark: Story = {
  globals: { theme: 'dark' },
}

export const Light: Story = {
  globals: { theme: 'light' },
}
