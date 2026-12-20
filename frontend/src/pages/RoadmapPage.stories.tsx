import type { Meta, StoryObj } from '@storybook/react-vite'
import { RoadmapPage } from './RoadmapPage'
import { roadmapEmpty, roadmapPopulated } from './fixtures'

const meta = {
  title: 'Pages/Roadmap',
  component: RoadmapPage,
  args: { view: roadmapPopulated },
} satisfies Meta<typeof RoadmapPage>

export default meta
type Story = StoryObj<typeof meta>

export const Published: Story = {}
export const ReadOnly: Story = { args: { view: { ...roadmapPopulated, ReadOnly: true } } }
export const Empty: Story = { args: { view: roadmapEmpty } }
export const Dark: Story = { globals: { theme: 'dark' } }
export const Light: Story = { globals: { theme: 'light' } }
