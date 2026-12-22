import type { Meta, StoryObj } from '@storybook/react-vite'
import { RoadmapPage } from './RoadmapPage'
import { roadmapEmpty, roadmapPopulated } from './fixtures'
import { FLEET_ROADMAP_VIEW, FLEET_SIDEBAR_UNAVAILABLE } from './fleetStoryFixtures'
import { withAppShell } from './storyShell'

const meta = {
  title: 'Pages/Roadmap',
  component: RoadmapPage,
  decorators: [withAppShell()],
  args: { view: roadmapPopulated },
} satisfies Meta<typeof RoadmapPage>

export default meta
type Story = StoryObj<typeof meta>

export const Published: Story = {}
export const ReadOnly: Story = { args: { view: { ...roadmapPopulated, ReadOnly: true } } }
export const Empty: Story = { args: { view: roadmapEmpty } }
export const Dark: Story = { globals: { theme: 'dark' } }
export const Light: Story = { globals: { theme: 'light' } }

/** Full shell with two fleet projects, multi-entry sections, registered docs, and verification. */
export const FullShellFleet: Story = { args: { view: FLEET_ROADMAP_VIEW } }
export const Desktop1280: Story = {
  args: { view: FLEET_ROADMAP_VIEW },
  parameters: { viewport: { defaultViewport: 'desktop1280' } },
}
export const Mobile390: Story = {
  args: { view: FLEET_ROADMAP_VIEW },
  parameters: { viewport: { defaultViewport: 'mobile390' } },
}
export const FullShellReadOnly: Story = {
  args: { view: { ...FLEET_ROADMAP_VIEW, ReadOnly: true } },
}
export const FullShellUnavailable: Story = {
  args: { view: { ...FLEET_ROADMAP_VIEW, SummariesUnavailable: true, Sections: null } },
  parameters: { fullShell: { sidebar: FLEET_SIDEBAR_UNAVAILABLE } },
}

/** More than ROADMAP_PICKER_INLINE_LIMIT fleet projects: the picker folds the remainder into a disclosure. */
const FLEET_PICKER_PROJECTS = Array.from({ length: 12 }, (_, i) => ({
  Slug: `fleet-${i + 1}`,
  DisplayName: `Fleet ${i + 1}`,
}))
export const FleetProjectPicker: Story = {
  args: {
    view: {
      ...FLEET_ROADMAP_VIEW,
      Sidebar: {
        AdoptedProjects: FLEET_ROADMAP_VIEW.Sidebar?.AdoptedProjects ?? [],
        TopProjects: [],
        OtherProjects: FLEET_PICKER_PROJECTS,
      },
    },
  },
}
