import type { Meta, StoryObj } from '@storybook/react-vite'
import { Band } from './Band'

const meta = {
  title: 'Design System/Band',
  component: Band,
  args: { title: 'Waiting on other lines', children: <p>3 dispatches blocked on siding FE-4.</p> },
} satisfies Meta<typeof Band>

export default meta
type Story = StoryObj<typeof meta>

export const Normal: Story = {}
export const LongWrapped: Story = {
  args: {
    title:
      'A band title that is quite long and must wrap inside the uppercase header without overflowing',
    children: <p style={{ overflowWrap: 'anywhere' }}>{'long-token-'.repeat(40)}</p>,
  },
}
export const Empty: Story = { args: { children: <p>no data</p> } }
export const Narrow: Story = {
  globals: { viewport: 'mobile390' },
}
