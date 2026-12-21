import type { Meta, StoryObj } from '@storybook/react-vite'
import { fn } from 'storybook/test'
import { OutboxPage } from './OutboxPage'
import { outboxEmpty, outboxLocked, outboxPopulated } from './fixtures'
import { FLEET_OUTBOX_VIEW, FLEET_SIDEBAR_UNAVAILABLE } from './fleetStoryFixtures'
import { withAppShell } from './storyShell'

const meta = {
  title: 'Pages/Outbox',
  component: OutboxPage,
  decorators: [withAppShell()],
  args: { view: outboxPopulated, onAction: fn() },
} satisfies Meta<typeof OutboxPage>

export default meta
type Story = StoryObj<typeof meta>

export const Unlocked: Story = {}
export const Locked: Story = { args: { view: outboxLocked } }
export const ReadOnly: Story = { args: { view: { ...outboxPopulated, ReadOnly: true } } }
export const Empty: Story = { args: { view: outboxEmpty } }

/** A Gate 3 card with an agent build judgment request attached (Approve Build / Defer / Decline). */
export const BuildRequestAttached: Story = {
  args: {
    view: {
      ...outboxPopulated,
      BuildApprovalItems: (outboxPopulated.BuildApprovalItems ?? []).map((t) => ({
        ...t,
        PendingBuildRequest: {
          id: 'JR-3',
          action: 'build',
          status: 'pending',
          requester: 'participant:worker',
          summary: 'Ready to build: the design is settled and tests are scoped.',
          recommendation: 'Approve build for FB-31.',
          requested_at: '2026-12-21T12:00:00Z',
        },
      })),
    },
  },
}

/** A standalone design judgment request (Approve Design / Defer / Decline; never build). */
export const DesignRequestStandalone: Story = {
  args: {
    view: {
      ...outboxEmpty,
      DesignJudgmentItems: [
        {
          Ticket: (outboxPopulated.BuildApprovalItems ?? [])[0].Ticket,
          DisplayID: 'FB-31',
          Request: {
            id: 'JR-4',
            action: 'design',
            status: 'pending',
            requester: 'participant:worker',
            summary: 'Choose the sync backend shape before any build work.',
            recommendation: 'Approve design; build still needs separate approval.',
            requested_at: '2026-12-21T12:00:00Z',
          },
        },
      ],
    },
  },
}

/** Full shell with six-plus pending approvals across public replies, quarantine, gates, and policy. */
export const FullShellFleet: Story = { args: { view: FLEET_OUTBOX_VIEW } }
export const Desktop1280: Story = {
  args: { view: FLEET_OUTBOX_VIEW },
  parameters: { viewport: { defaultViewport: 'desktop1280' } },
}
export const Mobile390: Story = {
  args: { view: FLEET_OUTBOX_VIEW },
  parameters: { viewport: { defaultViewport: 'mobile390' } },
}
export const Dark: Story = { args: { view: FLEET_OUTBOX_VIEW }, globals: { theme: 'dark' } }
export const Light: Story = { args: { view: FLEET_OUTBOX_VIEW }, globals: { theme: 'light' } }
export const FullShellUnavailable: Story = {
  args: { view: { ...FLEET_OUTBOX_VIEW, ProposalsUnavailable: true, TicketsUnavailable: true } },
  parameters: { fullShell: { sidebar: FLEET_SIDEBAR_UNAVAILABLE } },
}
