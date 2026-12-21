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
