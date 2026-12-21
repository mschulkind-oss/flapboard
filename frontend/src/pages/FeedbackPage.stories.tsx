import type { Meta, StoryObj } from '@storybook/react-vite'
import { fn } from 'storybook/test'
import { FeedbackPage } from './FeedbackPage'
import { feedbackEmpty, feedbackLocked, feedbackReady } from './fixtures'
import { withAppShell } from './storyShell'

const meta = {
  title: 'Pages/Feedback',
  component: FeedbackPage,
  decorators: [withAppShell()],
  args: { view: feedbackReady, onSubmit: fn() },
} satisfies Meta<typeof FeedbackPage>

export default meta
type Story = StoryObj<typeof meta>

export const Ready: Story = {}
export const Locked: Story = { args: { view: feedbackLocked } }
export const Empty: Story = { args: { view: feedbackEmpty } }

// Route-level shell comes from the decorator (FeedbackRoute supplies it in production).
export const Dark: Story = { globals: { theme: 'dark' } }
export const Light: Story = { globals: { theme: 'light' } }
export const Desktop1280: Story = { parameters: { viewport: { defaultViewport: 'desktop1280' } } }
export const Mobile390: Story = { parameters: { viewport: { defaultViewport: 'mobile390' } } }
export const FullShellReadOnly: Story = {
  args: { view: { ...feedbackReady, ReadOnly: true } },
}
export const FullShellUnavailable: Story = {
  args: { view: { ...feedbackReady, ExternalSummaryUnavailable: true } },
}
