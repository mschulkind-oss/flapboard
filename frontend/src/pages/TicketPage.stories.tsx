import type { Meta, StoryObj } from '@storybook/react-vite'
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
} from './ticketFixtures'

const meta = {
  title: 'Pages/Ticket',
  component: TicketDetail,
  args: { view: activeView },
} satisfies Meta<typeof TicketDetail>

export default meta
type Story = StoryObj<typeof meta>

export const Active: Story = {}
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
