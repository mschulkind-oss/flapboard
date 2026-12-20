import type { Meta, StoryObj } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { SurveysPage } from './SurveysPage'
import { surveysEmpty, surveysPopulated } from './fixtures'

const meta = {
  title: 'Pages/Surveys',
  component: SurveysPage,
  decorators: [
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  args: { view: surveysPopulated },
} satisfies Meta<typeof SurveysPage>

export default meta
type Story = StoryObj<typeof meta>

export const Active: Story = {}
export const ReadOnly: Story = { args: { view: { ...surveysPopulated, ReadOnly: true } } }
export const Empty: Story = { args: { view: surveysEmpty } }
export const Dark: Story = { globals: { theme: 'dark' } }
export const Light: Story = { globals: { theme: 'light' } }
export const Unavailable: Story = {
  args: { view: { ...surveysPopulated, CommentsUnavailable: true, Surveys: null } },
}
