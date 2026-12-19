import type { Meta, StoryObj } from '@storybook/react-vite'
import { fn } from 'storybook/test'
import { MemoryRouter } from 'react-router-dom'
import { OutboxPage } from './OutboxPage'
import { outboxEmpty, outboxLocked, outboxPopulated } from './fixtures'

const meta = {
  title: 'Pages/Outbox',
  component: OutboxPage,
  decorators: [
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  args: { view: outboxPopulated, onAction: fn() },
} satisfies Meta<typeof OutboxPage>

export default meta
type Story = StoryObj<typeof meta>

export const Unlocked: Story = {}
export const Locked: Story = { args: { view: outboxLocked } }
export const ReadOnly: Story = { args: { view: { ...outboxPopulated, ReadOnly: true } } }
export const Empty: Story = { args: { view: outboxEmpty } }
