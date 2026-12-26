import type { Meta, StoryObj } from '@storybook/react-vite'
import { BoardContent } from './BoardPage'
import { BOARD_VIEW, BOARD_VIEW_EMPTY, BOARD_VIEW_FRESH } from './boardFixtures'
import { FLEET_BOARD_VIEW, FLEET_SIDEBAR_UNAVAILABLE } from './fleetStoryFixtures'
import { EMPTY_NEEDS_YOU, NEEDS_YOU_ROWS } from './needsYouFixtures'
import { populatedSidebar } from './ticketFixtures'
import { withAppShell } from './storyShell'

const meta: Meta<typeof BoardContent> = {
  title: 'Pages/Concourse board',
  component: BoardContent,
  decorators: [withAppShell()],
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

/** Full shell with fleet-scale fixtures: 12+ station lines, 17 dispatch rows, 12 waiting projects. */
export const FullShellFleet: Story = {
  args: { view: FLEET_BOARD_VIEW },
}
export const Desktop1280: Story = {
  args: { view: FLEET_BOARD_VIEW },
  parameters: { viewport: { defaultViewport: 'desktop1280' } },
}
export const Mobile390: Story = {
  args: { view: FLEET_BOARD_VIEW },
  parameters: { viewport: { defaultViewport: 'mobile390' } },
}
export const FullShellReadOnly: Story = {
  args: { view: { ...FLEET_BOARD_VIEW, ReadOnly: true } },
}
export const FullShellEmpty: Story = {
  args: { view: { ...BOARD_VIEW_EMPTY, Sidebar: undefined }, live: 'RECONNECTING' },
}
/** Every count unavailable: the rail shows lines without numbers, and the board says so. */
export const FullShellUnavailable: Story = {
  args: {
    view: {
      ...FLEET_BOARD_VIEW,
      FlowUnavailable: true,
      ExternalSummaryUnavailable: true,
      RecentlyClearedUnavailable: true,
      CommentCountsUnavailable: true,
    },
  },
  parameters: { fullShell: { sidebar: FLEET_SIDEBAR_UNAVAILABLE } },
}

// Needs You strip states, each in light and dark. The populated view is writable and authenticated.
const needsYouWritable = { ...BOARD_VIEW, ReadOnly: false, Sidebar: populatedSidebar }
export const NeedsYouPopulatedDark: Story = {
  args: { view: { ...needsYouWritable, NeedsYou: NEEDS_YOU_ROWS } },
  globals: { theme: 'dark' },
}
export const NeedsYouPopulatedLight: Story = {
  args: { view: { ...needsYouWritable, NeedsYou: NEEDS_YOU_ROWS } },
  globals: { theme: 'light' },
}
export const NeedsYouEmptyDark: Story = {
  args: { view: { ...needsYouWritable, ...EMPTY_NEEDS_YOU } },
  globals: { theme: 'dark' },
}
export const NeedsYouEmptyLight: Story = {
  args: { view: { ...needsYouWritable, ...EMPTY_NEEDS_YOU } },
  globals: { theme: 'light' },
}
export const NeedsYouErrorDark: Story = {
  args: { view: { ...needsYouWritable, NeedsYou: null, NeedsYouUnavailable: true } },
  globals: { theme: 'dark' },
}
export const NeedsYouErrorLight: Story = {
  args: { view: { ...needsYouWritable, NeedsYou: null, NeedsYouUnavailable: true } },
  globals: { theme: 'light' },
}
