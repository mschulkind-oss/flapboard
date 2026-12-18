import type { Meta, StoryObj } from '@storybook/react-vite'
import {
  BarInline,
  Badge,
  CmdCopy,
  Disclosure,
  EmptyState,
  HonestValue,
  Notice,
  ReplyPill,
  type Tone,
} from './Primitives'

const TONES: Tone[] = ['neutral', 'ok', 'warn', 'danger', 'info']

const meta = {
  title: 'Design System/Primitives',
  component: Badge,
  args: { children: 'bug' },
} satisfies Meta<typeof Badge>

export default meta

/* Fixed comparison examples (static, for side-by-side reference). */

export const Badges: StoryObj<typeof Badge> = {
  render: () => (
    <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
      <Badge>neutral</Badge>
      <Badge tone="ok">ok</Badge>
      <Badge tone="warn">warn</Badge>
      <Badge tone="danger">danger</Badge>
      <Badge tone="info">info</Badge>
      <Badge tone="ok">a very long badge label that must not wrap the row</Badge>
    </div>
  ),
}

/* Args-backed playgrounds: changing Storybook controls changes the rendered primitive. */

export const BadgePlayground: StoryObj<typeof Badge> = {
  args: { tone: 'ok', children: 'ok' },
  argTypes: { tone: { control: 'select', options: TONES } },
  render: (args) => <Badge {...args} />,
}

export const RepliesExamples: StoryObj<typeof ReplyPill> = {
  render: () => (
    <div style={{ display: 'flex', gap: 8 }}>
      <ReplyPill count={0} />
      <ReplyPill count={1} />
      <ReplyPill count={27} />
      <ReplyPill count={null} />
    </div>
  ),
}

export const ReplyPillPlayground: StoryObj<typeof ReplyPill> = {
  args: { count: 3 },
  argTypes: { count: { control: { type: 'number' } } },
  render: (args) => <ReplyPill {...args} />,
}

export const Bars: StoryObj<typeof BarInline> = {
  render: () => (
    <div style={{ display: 'grid', gap: 8 }}>
      <BarInline value={7} max={10} label="half-full" />
      <BarInline value={0} max={10} label="zero" />
      <BarInline value={null} max={10} label="unknown" />
      <BarInline value={99} max={10} label="over max clamps" />
    </div>
  ),
}

export const BarInlinePlayground: StoryObj<typeof BarInline> = {
  args: { value: 6, max: 10, label: 'playground' },
  argTypes: {
    value: { control: { type: 'number' } },
    max: { control: { type: 'number' } },
  },
  render: (args) => <BarInline {...args} />,
}

/** Narrow examples: constrained to a 390px-wide column without locking the viewport toolbar. */
export const NarrowBars: StoryObj<typeof BarInline> = {
  render: () => (
    <div style={{ width: 390, display: 'grid', gap: 8 }}>
      <BarInline value={7} max={10} label="half-full" />
      <BarInline value={null} max={10} label="unknown" />
    </div>
  ),
}

export const HonestValues: StoryObj<typeof HonestValue> = {
  render: () => (
    <table className="dense-table" style={{ tableLayout: 'fixed' }}>
      <colgroup>
        <col style={{ width: '160px' }} />
        <col style={{ width: '160px' }} />
      </colgroup>
      <tbody>
        <tr>
          <td>zero</td>
          <td>
            <HonestValue value={0} />
          </td>
        </tr>
        <tr>
          <td>unknown</td>
          <td>
            <HonestValue value={null} />
          </td>
        </tr>
        <tr>
          <td>not applicable</td>
          <td>
            <HonestValue value={null} inapplicable />
          </td>
        </tr>
      </tbody>
    </table>
  ),
}

export const HonestValuePlayground: StoryObj<typeof HonestValue> = {
  args: { value: 0, inapplicable: false },
  argTypes: {
    value: { control: { type: 'text' } },
    inapplicable: { control: 'boolean' },
  },
  render: (args) => <HonestValue {...args} />,
}

export const Commands: StoryObj<typeof CmdCopy> = {
  render: () => (
    <div style={{ display: 'grid', gap: 8, maxWidth: 520 }}>
      <CmdCopy command="flapboard auth browser" />
      <CmdCopy command="flapboard file --project beacon-cli --kind task --title 'A very long command that must clip inside the code box rather than overflow the panel'" />
    </div>
  ),
}

export const CmdCopyPlayground: StoryObj<typeof CmdCopy> = {
  args: { command: 'flapboard auth browser' },
  argTypes: { command: { control: 'text' } },
  render: (args) => (
    <div style={{ maxWidth: 520 }}>
      <CmdCopy {...args} />
    </div>
  ),
}

export const Notices: StoryObj<typeof Notice> = {
  render: () => (
    <div>
      <Notice>Read-only session: approvals are locked.</Notice>
      <Notice tone="warn">Connection is reconnecting.</Notice>
      <Notice tone="danger">Token scope refused this action.</Notice>
    </div>
  ),
}

export const NoticePlayground: StoryObj<typeof Notice> = {
  args: { tone: 'warn', children: 'Connection is reconnecting.' },
  argTypes: { tone: { control: 'select', options: TONES } },
  render: (args) => <Notice {...args} />,
}

export const Empty: StoryObj<typeof EmptyState> = {
  render: () => (
    <EmptyState title="Nothing waiting on other lines">
      Filed dispatches that depend on another siding appear here.
    </EmptyState>
  ),
}

export const EmptyStatePlayground: StoryObj<typeof EmptyState> = {
  args: { title: 'Nothing here yet', children: 'Rows appear once work is filed.' },
  argTypes: { title: { control: 'text' }, children: { control: 'text' } },
  render: (args) => <EmptyState {...args} />,
}

export const Disclosures: StoryObj<typeof Disclosure> = {
  render: () => (
    <div>
      <Disclosure summary="GitHub upstream">Filing requires an admin human session.</Disclosure>
      <Disclosure summary="Open by default" defaultOpen>
        Visible immediately.
      </Disclosure>
    </div>
  ),
}

export const DisclosurePlayground: StoryObj<typeof Disclosure> = {
  args: { summary: 'GitHub upstream', defaultOpen: false, children: 'Details body.' },
  argTypes: { summary: { control: 'text' }, defaultOpen: { control: 'boolean' } },
  render: (args) => <Disclosure {...args} />,
}
