import type { Meta, StoryObj } from '@storybook/react-vite'
import { SplitFlapTicker } from './SplitFlapTicker'

const meta = {
  title: 'Design System/SplitFlapTicker',
  component: SplitFlapTicker,
  args: { text: 'FLAPBOARD OK', cells: 16 },
} satisfies Meta<typeof SplitFlapTicker>

export default meta
type Story = StoryObj<typeof meta>

export const Normal: Story = {}
export const Clipped: Story = {
  args: { text: 'a message much longer than the cell count clips', cells: 12 },
}
export const Empty: Story = { args: { text: '', cells: 8 } }
export const Narrow: Story = {
  globals: { viewport: 'mobile390' },
}
