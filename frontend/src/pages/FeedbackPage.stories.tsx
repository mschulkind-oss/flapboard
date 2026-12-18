import type { Meta, StoryObj } from '@storybook/react-vite'
import { fn } from 'storybook/test'
import { FeedbackPage } from './FeedbackPage'
import { feedbackEmpty, feedbackLocked, feedbackReady } from './fixtures'

const meta = {
  title: 'Pages/Feedback',
  component: FeedbackPage,
  args: { view: feedbackReady, onSubmit: fn() },
} satisfies Meta<typeof FeedbackPage>

export default meta
type Story = StoryObj<typeof meta>

export const Ready: Story = {}
export const Locked: Story = { args: { view: feedbackLocked } }
export const Empty: Story = { args: { view: feedbackEmpty } }
