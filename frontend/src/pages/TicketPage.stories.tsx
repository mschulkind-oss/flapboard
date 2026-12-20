import type { Meta, StoryObj } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { TicketDetail, TicketState } from './TicketPage'
import {
  activeView,
  deepThreadedView,
  emptySurveyView,
  linkedView,
  longMetadataView,
  partialDependencyView,
  quarantinedView,
  surveyView,
  syncTipView,
  sidingNotAuthenticatedView,
  sidingNotEnabledView,
  sidingNotInstalledView,
  sidingReadOnlyView,
  sidingView,
  prActionsReadOnlyView,
  prActionsView,
  actorCommentView,
  actorWatchersView,
  githubSyncedView,
  humanReporterView,
  localContextAuthorView,
  projectActorView,
  unknownProjectActorView,
  shellActiveView,
  shellCollapsedView,
  shellReadOnlyView,
  shellUnavailableView,
} from './ticketFixtures'

const meta = {
  title: 'Pages/Ticket',
  component: TicketDetail,
  decorators: [
    (Story) => (
      <MemoryRouter initialEntries={['/tickets/FLAP-14']}>
        <Story />
      </MemoryRouter>
    ),
  ],
  args: { view: activeView },
} satisfies Meta<typeof TicketDetail>

export default meta
type Story = StoryObj<typeof meta>

export const Active: Story = {}
export const ProjectActorReporter: Story = { args: { view: projectActorView } }
export const UnknownProjectActorReporter: Story = { args: { view: unknownProjectActorView } }
export const HumanReporter: Story = { args: { view: humanReporterView } }
export const GitHubSyncedAuthor: Story = { args: { view: githubSyncedView } }
export const NonGitHubContextAuthor: Story = { args: { view: localContextAuthorView } }
export const ActorWatchers: Story = { args: { view: actorWatchersView } }
export const ActorCommentAuthors: Story = { args: { view: actorCommentView } }
export const Linked: Story = { args: { view: linkedView } }
export const Quarantined: Story = { args: { view: quarantinedView } }
export const DeepThreaded: Story = { args: { view: deepThreadedView } }
export const Survey: Story = { args: { view: surveyView } }
export const SurveyNoTargets: Story = { args: { view: emptySurveyView } }
export const PartialDependency: Story = { args: { view: partialDependencyView } }
export const UpstreamSyncTip: Story = { args: { view: syncTipView } }
export const StickyInspector: Story = {
  args: { view: longMetadataView },
  parameters: { layout: 'fullscreen' },
}

/** Route-level states: the page renders these before (or instead of) a ticket view. */
export const Loading: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'loading' }} />,
}
export const NotFound: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-404" load={{ state: 'missing' }} />,
}
export const LoadError: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'error', message: 'HTTP 500' }} />,
}
export const SidingFilingReady: Story = { args: { view: sidingView } }
export const SidingFilingReadOnly: Story = { args: { view: sidingReadOnlyView } }
export const SidingFilingNotInstalled: Story = { args: { view: sidingNotInstalledView } }
export const SidingFilingNotAuthenticated: Story = { args: { view: sidingNotAuthenticatedView } }
export const SidingFilingNotEnabled: Story = { args: { view: sidingNotEnabledView } }
export const PRActions: Story = { args: { view: prActionsView } }
export const PRActionsReadOnly: Story = { args: { view: prActionsReadOnlyView } }

/** Full shell: topbar (brand, breadcrumb, badges, operator controls) and the Station Lines rail. */
export const ShellPopulated: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState id="FLAP-14" load={{ state: 'ready', view: shellActiveView }} live="LIVE" />
  ),
}
export const ShellCollapsedLines: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'ready', view: shellCollapsedView }} />,
}
/** Unverified operator (unlock command with --url), read-only, Docs: Vantage. */
export const ShellUnverifiedReadOnly: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'ready', view: shellReadOnlyView }} />,
}
export const ShellNoData: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'ready', view: shellUnavailableView }} />,
}
export const ShellDarkTheme: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-14"
      load={{ state: 'ready', view: shellActiveView }}
      live="LIVE"
      initialTheme="dark"
    />
  ),
}
export const ShellLightTheme: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-14"
      load={{ state: 'ready', view: shellActiveView }}
      live="LIVE"
      initialTheme="light"
    />
  ),
}
export const ShellMobile390: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'ready', view: shellCollapsedView }} />,
  parameters: { viewport: { defaultViewport: 'mobile390' } },
}
export const ShellLoadingFallback: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'loading' }} />,
}
