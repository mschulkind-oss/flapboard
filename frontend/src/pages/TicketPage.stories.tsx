import type { Meta, StoryObj } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { TicketDetail, TicketState, type TicketView } from './TicketPage'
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
  populatedSidebar,
} from './ticketFixtures'
import { FLEET_SIDEBAR_UNAVAILABLE, FLEET_TICKET_VIEW } from './fleetStoryFixtures'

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

/**
 * Delivery 3a placement fixture (§10.2): a long multi-paragraph body with populated PR panels and
 * dependency edges, so the 1280×800 story proves the graph stays above the fold.
 */
const longBody = Array.from(
  { length: 12 },
  (_, i) =>
    `Paragraph ${i + 1}. ${'Lorem ipsum dolor sit amet, consectetur adipiscing elit. '.repeat(6)}`,
).join('\n\n')
const longPanelsView: TicketView = {
  ...prActionsView,
  Ticket: { ...prActionsView.Ticket, body: longBody },
  DependsOnRefs: linkedView.DependsOnRefs,
  BlocksRefs: linkedView.BlocksRefs,
}

/** 1280×800 long-body + PR panels + dependencies, dark theme: graph sits above the fold. */
export const Desktop1280LongBodyDark: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-14"
      load={{ state: 'ready', view: longPanelsView }}
      live="LIVE"
      initialTheme="dark"
    />
  ),
  parameters: { viewport: { defaultViewport: 'desktop1280' } },
}
/** 1280×800 long-body + PR panels + dependencies, light theme. */
export const Desktop1280LongBodyLight: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-14"
      load={{ state: 'ready', view: longPanelsView }}
      live="LIVE"
      initialTheme="light"
    />
  ),
  parameters: { viewport: { defaultViewport: 'desktop1280' } },
}
/** 390×844 long-body + PR panels + dependencies: stacks with no horizontal overflow. */
export const Mobile390LongBody: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'ready', view: longPanelsView }} />,
  parameters: { viewport: { defaultViewport: 'mobile390' } },
}

/**
 * Full shell with fleet fixtures: 12+ station lines, long body, dependency edges, threaded comments.
 * TicketState mounts its own AppShell with the view's sidebar, so it needs no shell decorator.
 */
export const FullShellFleet: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState id="FLAP-101" load={{ state: 'ready', view: FLEET_TICKET_VIEW }} live="LIVE" />
  ),
}
export const FullShellDark: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-101"
      load={{ state: 'ready', view: FLEET_TICKET_VIEW }}
      live="LIVE"
      initialTheme="dark"
    />
  ),
}
export const FullShellLight: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-101"
      load={{ state: 'ready', view: FLEET_TICKET_VIEW }}
      live="LIVE"
      initialTheme="light"
    />
  ),
}
export const FullShellDesktop1280: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState id="FLAP-101" load={{ state: 'ready', view: FLEET_TICKET_VIEW }} live="LIVE" />
  ),
  parameters: { viewport: { defaultViewport: 'desktop1280' } },
}
export const FullShellMobile390: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-101" load={{ state: 'ready', view: FLEET_TICKET_VIEW }} />,
  parameters: { viewport: { defaultViewport: 'mobile390' } },
}
export const FullShellUnavailable: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-101"
      load={{ state: 'ready', view: { ...FLEET_TICKET_VIEW, Sidebar: FLEET_SIDEBAR_UNAVAILABLE } }}
    />
  ),
}
export const FullShellReadOnly: StoryObj<typeof TicketState> = {
  render: () => (
    <TicketState
      id="FLAP-101"
      load={{ state: 'ready', view: { ...FLEET_TICKET_VIEW, ReadOnly: true } }}
      live="LIVE"
    />
  ),
}

// Request-panel states on a self-filed request ticket, each in light and dark. Populated is writable
// and authenticated; empty has no discussion yet; error is the route-level load failure.
const requestView = (type: string, withComments: boolean): TicketView => ({
  ...activeView,
  Ticket: {
    ...activeView.Ticket,
    request: { type, requester: 'participant:rep', filed_at: '2026-12-01T10:00:00Z' },
    self_filed: true,
    human_rank: 1,
  },
  CommentCount: withComments ? activeView.CommentCount : 0,
  CommentTree: withComments ? activeView.CommentTree : null,
  ReadOnly: false,
  Sidebar: populatedSidebar,
})
export const RequestPopulatedDark: Story = {
  args: { view: requestView('decision', true) },
  globals: { theme: 'dark' },
}
export const RequestPopulatedLight: Story = {
  args: { view: requestView('approval', true) },
  globals: { theme: 'light' },
}
export const RequestEmptyDark: Story = {
  args: { view: requestView('action', false) },
  globals: { theme: 'dark' },
}
export const RequestEmptyLight: Story = {
  args: { view: requestView('action', false) },
  globals: { theme: 'light' },
}
export const RequestErrorDark: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'error', message: 'HTTP 500' }} />,
  globals: { theme: 'dark' },
}
export const RequestErrorLight: StoryObj<typeof TicketState> = {
  render: () => <TicketState id="FLAP-14" load={{ state: 'error', message: 'HTTP 500' }} />,
  globals: { theme: 'light' },
}
