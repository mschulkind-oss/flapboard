import type { Meta, StoryObj } from '@storybook/react-vite'
import { DenseTable, type DenseColumn, type DenseTableProps } from './DenseTable'
import { HonestValue, Badge } from './Primitives'

interface Row {
  id: string
  title: string
  state: string
  replies: number | null
  parent: string | null
}

const columns: DenseColumn<Row>[] = [
  { key: 'id', header: 'ID', width: 110, render: (r) => r.id },
  { key: 'title', header: 'Title', width: 320, render: (r) => r.title },
  {
    key: 'state',
    header: 'State',
    width: 120,
    render: (r) => <Badge tone="info">{r.state}</Badge>,
  },
  {
    key: 'replies',
    header: 'Replies',
    width: 90,
    render: (r) => <HonestValue value={r.replies} />,
  },
  {
    key: 'parent',
    header: 'Parent',
    width: 110,
    render: (r) => <HonestValue value={r.parent} inapplicable={r.parent === null} />,
  },
]

const rows: Row[] = [
  { id: 'FB-1', title: 'Normal dispatch row', state: 'open', replies: 2, parent: 'FB-0' },
  { id: 'FB-2', title: 'Zero replies stay visibly zero', state: 'open', replies: 0, parent: null },
  {
    id: 'FB-3',
    title: 'Unknown reply count shows no data',
    state: 'queued',
    replies: null,
    parent: 'FB-1',
  },
  {
    id: 'FB-4',
    title:
      'A very long title that is clipped with an ellipsis rather than stretching the fixed-width column past its px budget',
    state: 'blocked',
    replies: 14,
    parent: null,
  },
]

const meta: Meta<DenseTableProps<Row>> = {
  title: 'Design System/DenseTable',
  component: DenseTable as never,
  args: { columns, rows, rowKey: (r: Row) => r.id, caption: 'Dispatch table' },
}

export default meta
type Story = StoryObj<DenseTableProps<Row>>

export const Normal: Story = {}
export const Wrapped: Story = { args: { wrap: true } }
export const Clipped: Story = {
  args: {
    columns: columns.map((c) => (c.key === 'title' ? { ...c, width: 160 } : c)),
  },
}
export const Narrow: Story = {
  globals: { viewport: 'mobile390' },
}
export const Empty: Story = { args: { rows: [] } }
