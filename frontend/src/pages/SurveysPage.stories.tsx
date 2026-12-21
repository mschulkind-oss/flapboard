import type { Meta, StoryObj } from '@storybook/react-vite'
import { SurveysPage } from './SurveysPage'
import { surveysEmpty, surveysPopulated } from './fixtures'
import { FLEET_SIDEBAR_UNAVAILABLE, FLEET_SURVEYS_VIEW } from './fleetStoryFixtures'
import { withAppShell } from './storyShell'

const meta = {
  title: 'Pages/Surveys',
  component: SurveysPage,
  decorators: [withAppShell()],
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

/** Full shell with four fleet surveys spanning responded, acked, pending, and skipped targets. */
export const FullShellFleet: Story = { args: { view: FLEET_SURVEYS_VIEW } }
export const Desktop1280: Story = {
  args: { view: FLEET_SURVEYS_VIEW },
  parameters: { viewport: { defaultViewport: 'desktop1280' } },
}
export const Mobile390: Story = {
  args: { view: FLEET_SURVEYS_VIEW },
  parameters: { viewport: { defaultViewport: 'mobile390' } },
}
export const FullShellReadOnly: Story = {
  args: { view: { ...FLEET_SURVEYS_VIEW, ReadOnly: true } },
}
export const FullShellUnavailable: Story = {
  args: { view: { ...FLEET_SURVEYS_VIEW, CommentsUnavailable: true, Surveys: null } },
  parameters: { fullShell: { sidebar: FLEET_SIDEBAR_UNAVAILABLE } },
}
