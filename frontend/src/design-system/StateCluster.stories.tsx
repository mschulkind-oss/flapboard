import type { Meta, StoryObj } from '@storybook/react-vite'
import { StateCluster } from './StateCluster'

const meta = {
  title: 'Design System/StateCluster',
  component: StateCluster,
  args: {
    states: [
      { state: 'open', count: 12 },
      { state: 'blocked', count: 3 },
      { state: 'cleared', count: 0 },
      { state: 'unreachable', count: null },
    ],
  },
} satisfies Meta<typeof StateCluster>

export default meta
type Story = StoryObj<typeof meta>

export const Normal: Story = {}
export const AllNoData: Story = {
  args: {
    states: [
      { state: 'open', count: null },
      { state: 'blocked', count: undefined },
    ],
  },
}
export const Long: Story = {
  args: {
    states: Array.from({ length: 12 }, (_, i) => ({
      state: `state-${i}-with-a-long-name`,
      count: i,
    })),
  },
}
export const Narrow: Story = {
  globals: { viewport: 'mobile390' },
}
