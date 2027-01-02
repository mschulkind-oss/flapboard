import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  DAG_NODE_HEIGHT,
  DAG_NODE_WIDTH,
  TicketDAG,
  classifyDAG,
  layoutDAG,
  type TicketGraphData,
  type TicketGraphNode,
} from './TicketDAG'

function makeNode(overrides: Partial<TicketGraphNode> & { id: string }): TicketGraphNode {
  return {
    display_id: `${overrides.id}-slug`,
    project: 'fb',
    title: `Ticket ${overrides.id}`,
    kind: 'task',
    status: 'open',
    fulfillment: 'outstanding',
    upstream_count: 0,
    downstream_count: 0,
    upstream_expanded: true,
    downstream_expanded: true,
    all_dependencies_fulfilled: true,
    ...overrides,
  }
}

function makeRichGraph(): TicketGraphData {
  return {
    root_id: 'FB-3',
    scope: 'transitive',
    complete: true,
    upstream_scan_complete: true,
    nodes: [
      makeNode({
        id: 'FB-1',
        title: 'Base schema landed',
        status: 'done',
        fulfillment: 'fulfilled',
      }),
      makeNode({
        id: 'FB-2',
        title: 'Approve migration window',
        status: 'open',
        fulfillment: 'outstanding',
        request: { type: 'approval', requester: 'project:fb/agent' },
        self_filed: true,
        all_dependencies_fulfilled: true,
      }),
      makeNode({
        id: 'FB-3',
        title: 'Run rollout job',
        status: 'blocked',
        fulfillment: 'outstanding',
        is_root: true,
        all_dependencies_fulfilled: false,
      }),
      makeNode({
        id: 'FB-4',
        title: 'Verify metrics',
        status: 'open',
        fulfillment: 'outstanding',
        all_dependencies_fulfilled: false,
      }),
      makeNode({
        id: 'FB-5',
        title: 'Parallel docs update',
        status: 'in_progress',
        fulfillment: 'outstanding',
        all_dependencies_fulfilled: true,
      }),
      makeNode({
        id: 'FB-6',
        title: 'Legacy cleanup',
        status: 'wontfix',
        fulfillment: 'declined',
        all_dependencies_fulfilled: true,
      }),
      makeNode({
        id: 'FB-7',
        title: 'Downstream of declined',
        status: 'blocked',
        fulfillment: 'outstanding',
        all_dependencies_fulfilled: false,
      }),
    ],
    edges: [
      { from: 'FB-1', to: 'FB-2' },
      { from: 'FB-2', to: 'FB-3' },
      { from: 'FB-3', to: 'FB-4' },
      { from: 'FB-1', to: 'FB-5' },
      { from: 'FB-6', to: 'FB-7' },
    ],
  }
}

function mockGraphFetch(data: unknown, status = 200) {
  return vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    new Response(JSON.stringify(data), {
      status,
      headers: { 'Content-Type': 'application/json' },
    }),
  )
}

function renderDAG(ticketId = 'FB-3', refreshKey?: string) {
  return render(
    <MemoryRouter>
      <TicketDAG ticketId={ticketId} refreshKey={refreshKey} />
    </MemoryRouter>,
  )
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('classifyDAG', () => {
  it('classifies done, declined, needs_you, blocked_by_you, blocked, and ready nodes', () => {
    const classified = classifyDAG(makeRichGraph())

    expect(classified.byId.get('FB-1')?.state).toBe('done')
    expect(classified.byId.get('FB-1')?.why).toBe('Done (done)')

    expect(classified.byId.get('FB-2')?.state).toBe('needs_you')
    expect(classified.byId.get('FB-2')?.downstreamIds).toEqual(['FB-3', 'FB-4'])
    expect(classified.byId.get('FB-2')?.why).toBe('Approval needed · blocks 2 downstream')

    expect(classified.byId.get('FB-3')?.state).toBe('blocked_by_you')
    expect(classified.byId.get('FB-3')?.blockingYouIds).toEqual(['FB-2'])
    expect(classified.byId.get('FB-3')?.why).toBe('Waiting on you: FB-2')

    expect(classified.byId.get('FB-4')?.state).toBe('blocked_by_you')
    expect(classified.byId.get('FB-4')?.blockingYouIds).toEqual(['FB-2'])

    expect(classified.byId.get('FB-5')?.state).toBe('ready')
    expect(classified.byId.get('FB-5')?.why).toBe('In progress · deps done')

    expect(classified.byId.get('FB-6')?.state).toBe('declined')
    expect(classified.byId.get('FB-6')?.why).toBe('Declined (wontfix)')

    expect(classified.byId.get('FB-7')?.state).toBe('blocked')
    expect(classified.byId.get('FB-7')?.why).toBe('Waiting on 0 upstream')

    expect(classified.doneCount).toBe(1)
    expect(classified.declinedCount).toBe(1)
    expect(classified.readyCount).toBe(1)
    expect(classified.blockedCount).toBe(3)
    expect(classified.needsYouNodes.map((n) => n.node.id)).toEqual(['FB-2'])
  })

  it('explains direct pending upstream blockers for blocked nodes', () => {
    const graph: TicketGraphData = {
      root_id: 'FB-10',
      scope: 'transitive',
      complete: true,
      upstream_scan_complete: true,
      nodes: [
        makeNode({ id: 'FB-8', status: 'open', fulfillment: 'outstanding' }),
        makeNode({ id: 'FB-9', status: 'open', fulfillment: 'outstanding' }),
        makeNode({
          id: 'FB-10',
          status: 'blocked',
          fulfillment: 'outstanding',
          is_root: true,
          all_dependencies_fulfilled: false,
        }),
        makeNode({
          id: 'FB-11',
          status: 'blocked',
          fulfillment: 'outstanding',
          all_dependencies_fulfilled: false,
        }),
      ],
      edges: [
        { from: 'FB-8', to: 'FB-10' },
        { from: 'FB-9', to: 'FB-10' },
        { from: 'FB-8', to: 'FB-11' },
      ],
    }

    const classified = classifyDAG(graph)
    expect(classified.byId.get('FB-10')?.why).toBe('Waiting on 2 upstream')
    expect(classified.byId.get('FB-11')?.why).toBe('Waiting on FB-8')
  })

  it('labels a root needs_you node with no downstream as "this ticket"', () => {
    const graph: TicketGraphData = {
      root_id: 'FB-20',
      scope: 'transitive',
      complete: true,
      upstream_scan_complete: true,
      nodes: [
        makeNode({ id: 'FB-19', status: 'done', fulfillment: 'fulfilled' }),
        makeNode({
          id: 'FB-20',
          status: 'open',
          fulfillment: 'outstanding',
          is_root: true,
          request: { type: 'decision' },
        }),
      ],
      edges: [{ from: 'FB-19', to: 'FB-20' }],
    }

    const classified = classifyDAG(graph)
    expect(classified.byId.get('FB-20')?.why).toBe('Decision needed · this ticket')
  })
})

describe('layoutDAG', () => {
  it('lays out multi-hop graphs with top-left coordinates and SVG edge paths', () => {
    const graph = makeRichGraph()
    const lr = layoutDAG(graph, 'LR')
    const tb = layoutDAG(graph, 'TB')

    expect(lr.nodes).toHaveLength(graph.nodes.length)
    expect(lr.edges).toHaveLength(graph.edges.length)
    expect(lr.width).toBeGreaterThan(DAG_NODE_WIDTH)
    expect(lr.height).toBeGreaterThan(DAG_NODE_HEIGHT)

    const n1 = lr.nodes.find((n) => n.node.id === 'FB-1')!
    const n2 = lr.nodes.find((n) => n.node.id === 'FB-2')!
    const n3 = lr.nodes.find((n) => n.node.id === 'FB-3')!
    expect(n1.x).toBeLessThan(n2.x)
    expect(n2.x).toBeLessThan(n3.x)

    const t1 = tb.nodes.find((n) => n.node.id === 'FB-1')!
    const t2 = tb.nodes.find((n) => n.node.id === 'FB-2')!
    expect(t1.y).toBeLessThan(t2.y)

    for (const edge of lr.edges) {
      expect(edge.path.startsWith('M ')).toBe(true)
    }
  })
})

describe('TicketDAG component', () => {
  it('renders loading, then multi-hop nodes, edges, summary chips, and Waiting on you callout', async () => {
    mockGraphFetch(makeRichGraph())
    renderDAG('FB-3')

    expect(screen.getByText('Loading dependency DAG…')).toBeInTheDocument()

    const callout = await screen.findByRole('region', { name: 'Waiting on you' })
    expect(within(callout).getByText('FB-2')).toBeInTheDocument()
    expect(within(callout).getByText('approval')).toBeInTheDocument()
    expect(within(callout).getByText('self-filed')).toBeInTheDocument()
    expect(within(callout).getByText('blocks 2 downstream: FB-3, FB-4')).toBeInTheDocument()
    expect(within(callout).getByRole('link', { name: /FB-2/ })).toHaveAttribute(
      'href',
      '/tickets/FB-2-slug',
    )

    expect(screen.getByText('1/7 done')).toBeInTheDocument()
    expect(screen.getByText('1 waiting on you')).toBeInTheDocument()
    expect(screen.getByText('3 blocked')).toBeInTheDocument()
    expect(screen.getByText('1 ready')).toBeInTheDocument()

    const viewport = screen.getByTestId('dag-viewport')
    expect(viewport.querySelectorAll('.dag-node')).toHaveLength(7)
    expect(viewport.querySelectorAll('.dag-edge')).toHaveLength(5)
    expect(viewport.querySelector('.dag-node[data-current="true"]')).toHaveAttribute(
      'data-node-id',
      'FB-3',
    )
    expect(within(viewport).getByText('HERE')).toBeInTheDocument()
  })

  it('toggles TB/LR layout direction and zooms in, out, and reset', async () => {
    mockGraphFetch(makeRichGraph())
    renderDAG('FB-3')

    const viewport = await screen.findByTestId('dag-viewport')
    const canvas = viewport.querySelector('.dag-canvas')!
    expect(canvas).toHaveAttribute('data-direction', 'TB')
    expect(canvas).toHaveAttribute('data-zoom', '1')

    const lrBtn = screen.getByRole('button', { name: 'LR' })
    fireEvent.click(lrBtn)
    expect(lrBtn).toHaveAttribute('aria-pressed', 'true')
    expect(canvas).toHaveAttribute('data-direction', 'LR')

    const tbBtn = screen.getByRole('button', { name: 'TB' })
    fireEvent.click(tbBtn)
    expect(tbBtn).toHaveAttribute('aria-pressed', 'true')
    expect(canvas).toHaveAttribute('data-direction', 'TB')

    const zoomIn = screen.getByRole('button', { name: 'Zoom in' })
    const zoomOut = screen.getByRole('button', { name: 'Zoom out' })
    const reset = screen.getByRole('button', { name: 'Reset zoom' })

    fireEvent.click(zoomIn)
    expect(canvas).toHaveAttribute('data-zoom', '1.2')
    fireEvent.click(zoomIn)
    expect(canvas).toHaveAttribute('data-zoom', '1.4')
    expect(zoomIn).toBeDisabled()

    fireEvent.click(reset)
    expect(canvas).toHaveAttribute('data-zoom', '1')

    fireEvent.click(zoomOut)
    fireEvent.click(zoomOut)
    expect(canvas).toHaveAttribute('data-zoom', '0.6')
    expect(zoomOut).toBeDisabled()
  })

  it('shows partial graph notice when graph is incomplete', async () => {
    mockGraphFetch({
      ...makeRichGraph(),
      complete: false,
      incomplete_reasons: ['node_limit'],
    })
    renderDAG('FB-3')

    expect(await screen.findByText('Partial graph: node_limit')).toBeInTheDocument()
  })

  it('returns null for a single isolated node with no edges', async () => {
    mockGraphFetch({
      root_id: 'FB-1',
      scope: 'transitive',
      complete: true,
      upstream_scan_complete: true,
      nodes: [makeNode({ id: 'FB-1', is_root: true })],
      edges: [],
    })
    const { container } = renderDAG('FB-1')

    await waitFor(() => {
      expect(screen.queryByText('Loading dependency DAG…')).not.toBeInTheDocument()
    })
    expect(container.firstChild).toBeNull()
  })

  it('handles non-200, undefined fetch response, rejected fetch, and invalid JSON gracefully', async () => {
    mockGraphFetch({ error: 'nope' }, 500)
    const { unmount } = renderDAG('FB-1')
    expect(await screen.findByText('Could not load full dependency DAG.')).toBeInTheDocument()
    unmount()

    vi.spyOn(globalThis, 'fetch').mockResolvedValue(undefined as unknown as Response)
    const r2 = renderDAG('FB-1')
    expect(await screen.findByText('Could not load full dependency DAG.')).toBeInTheDocument()
    r2.unmount()

    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('network down'))
    const r3 = renderDAG('FB-1')
    expect(await screen.findByText('Could not load full dependency DAG.')).toBeInTheDocument()
    r3.unmount()

    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response('not-json', { status: 200, headers: { 'Content-Type': 'application/json' } }),
    )
    renderDAG('FB-1')
    expect(await screen.findByText('Could not load full dependency DAG.')).toBeInTheDocument()
  })

  it('refetches when refreshKey changes', async () => {
    const spy = mockGraphFetch(makeRichGraph())
    const { rerender } = render(
      <MemoryRouter>
        <TicketDAG ticketId="FB-3" refreshKey="t1" />
      </MemoryRouter>,
    )

    await screen.findByTestId('dag-viewport')
    expect(spy).toHaveBeenCalledTimes(1)

    rerender(
      <MemoryRouter>
        <TicketDAG ticketId="FB-3" refreshKey="t2" />
      </MemoryRouter>,
    )

    await waitFor(() => {
      expect(spy).toHaveBeenCalledTimes(2)
    })
  })

  it('gives long project ticket IDs room without crowding the state badge', async () => {
    expect(DAG_NODE_WIDTH).toBeGreaterThanOrEqual(300)
    expect(DAG_NODE_HEIGHT).toBeGreaterThanOrEqual(120)
    mockGraphFetch({
      root_id: 'POTATO-MUSIC-LAB-10',
      scope: 'visible_only',
      complete: true,
      upstream_scan_complete: true,
      nodes: [
        makeNode({
          id: 'POTATO-MUSIC-LAB-9',
          title: 'Reconstruct piano research and experiments',
          status: 'resolved',
          fulfillment: 'fulfilled',
        }),
        makeNode({
          id: 'POTATO-MUSIC-LAB-10',
          title: 'Review reconstructed piano history and approve Neon campaign',
          status: 'open',
          fulfillment: 'outstanding',
          request: { type: 'approval', requester: 'project:potato-music-lab/agent' },
          is_root: true,
          all_dependencies_fulfilled: true,
        }),
        makeNode({
          id: 'POTATO-MUSIC-LAB-11',
          title: 'Run approved Neon research implementation comparison',
          status: 'triaged',
          fulfillment: 'outstanding',
          all_dependencies_fulfilled: false,
        }),
      ],
      edges: [
        { from: 'POTATO-MUSIC-LAB-9', to: 'POTATO-MUSIC-LAB-10' },
        { from: 'POTATO-MUSIC-LAB-10', to: 'POTATO-MUSIC-LAB-11' },
      ],
    })
    renderDAG('POTATO-MUSIC-LAB-10')
    const viewport = await screen.findByTestId('dag-viewport')
    const node = viewport.querySelector('.dag-node[data-node-id="POTATO-MUSIC-LAB-10"]')!
    expect(node).toBeInTheDocument()
    expect(within(node as HTMLElement).getByText('needs you')).toBeInTheDocument()
    expect(within(node as HTMLElement).getByText('HERE')).toBeInTheDocument()
    expect(within(node as HTMLElement).getByText('POTATO-MUSIC-LAB-10')).toBeInTheDocument()
    expect(
      within(node as HTMLElement).getByText('Approval needed · blocks 1 downstream'),
    ).toBeInTheDocument()
  })
})
