import type { Meta, StoryObj } from '@storybook/react-vite'
import { DependencyGraph, type GraphNode } from './DependencyGraph'

const center = {
  display_id: 'FLAP-14',
  title: 'Ship the ticket detail page',
  project: 'flapboard',
  status: 'active',
}

const meta = {
  title: 'Components/DependencyGraph',
  component: DependencyGraph,
  args: { center, dependsOn: [], blocks: [] },
} satisfies Meta<typeof DependencyGraph>

export default meta
type Story = StoryObj<typeof meta>

const normalDeps: GraphNode[] = [
  {
    id: 'FLAP-9',
    display_id: 'FLAP-9-sse-reconnect',
    project: 'flapboard',
    status: 'done',
    title: 'SSE reconnect backoff',
    relation: 'depends_on',
  },
  {
    id: 'FLAP-11',
    display_id: 'FLAP-11-design-tokens',
    project: 'flapboard',
    status: 'open',
    title: 'Design tokens',
    relation: 'depends_on',
  },
]

const normalBlocks: GraphNode[] = [
  {
    id: 'FLAP-20',
    display_id: 'FLAP-20-outbox',
    project: 'flapboard',
    status: 'blocked',
    title: 'Outbox page',
    relation: 'blocks',
  },
]

/** Normal: a ticket with one or two direct dependencies and one blocked ticket. */
export const Normal: Story = {
  args: { dependsOn: normalDeps, blocks: normalBlocks },
}

/** DeepNested: a dependency chain several levels deep; indentation caps but depth stays visible. */
function chain(depth: number): GraphNode | undefined {
  if (depth === 0) return undefined
  const node: GraphNode = {
    id: `FLAP-${100 + depth}`,
    display_id: `FLAP-${100 + depth}-level-${depth}`,
    project: 'flapboard',
    status: depth % 2 ? 'open' : 'done',
    title: `Level ${depth} prerequisite`,
    relation: 'depends_on',
  }
  const next = chain(depth - 1)
  if (next) node.children = [next]
  return node
}

export const DeepNested: Story = {
  args: {
    dependsOn: [chain(8) as GraphNode],
    maxIndentDepth: 3,
  },
}

/** Siding: dependencies that come from an external (GitHub-backed) siding project. */
export const Siding: Story = {
  args: {
    center: { ...center, project: 'external-gh', status: 'siding' },
    dependsOn: [
      {
        id: 'GH-88',
        display_id: 'GH-88-upstream-review',
        project: 'external-gh',
        status: 'open',
        title: 'Upstream review requested',
        relation: 'depends_on',
      },
    ],
    blocks: [],
  },
}

/** MultiProject: dependencies grouped across several projects. */
export const MultiProject: Story = {
  args: {
    dependsOn: [
      ...normalDeps,
      {
        id: 'OPS-3',
        display_id: 'OPS-3-deploy',
        project: 'ops',
        status: 'done',
        title: 'Deploy pipeline',
        relation: 'depends_on',
      },
    ],
    blocks: [
      {
        id: 'DOCS-2',
        display_id: 'DOCS-2-user-guide',
        project: 'docs',
        status: 'open',
        title: 'User guide',
        relation: 'blocks',
      },
    ],
  },
}

/** Partial: dependency summaries could not be loaded; the graph says so and does not guess. */
export const Partial: Story = {
  args: { dependsOn: [], blocks: [], unavailable: true },
}

/** Inaccessible: some refs are outside the viewer's scope and appear as restricted placeholders. */
export const Inaccessible: Story = {
  args: {
    dependsOn: [
      {
        id: '',
        display_id: '',
        project: '',
        status: '',
        title: '',
        relation: 'depends_on',
        restricted: true,
      },
      ...normalDeps.slice(0, 1),
    ],
    blocks: [],
  },
}

export const Empty: Story = { args: { dependsOn: [], blocks: [] } }
