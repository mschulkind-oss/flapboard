import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import dagre from '@dagrejs/dagre'
import './TicketDAG.css'

export interface TicketGraphRequest {
  type: string
  requester?: string
  filed_at?: string
  latest_outcome?: string
}

export interface TicketGraphNode {
  id: string
  display_id: string
  project: string
  title: string
  kind: string
  status: string
  duplicate_of?: string
  fulfillment: string
  request?: TicketGraphRequest | null
  upstream_count: number
  downstream_count: number
  upstream_expanded: boolean
  downstream_expanded: boolean
  is_root?: boolean
  human_rank?: number
  self_filed?: boolean
  all_dependencies_fulfilled: boolean
}

export interface TicketGraphEdge {
  from: string
  to: string
  attribution?: {
    principal?: string
    actor?: string
    declared_at?: string
  }
}

export interface TicketGraphData {
  root_id: string
  scope: string
  complete: boolean
  incomplete_reasons?: string[]
  upstream_scan_complete: boolean
  nodes: TicketGraphNode[]
  edges: TicketGraphEdge[]
  declined_prerequisites?: { id: string; depth: number }[]
  issues?: { kind: string; from: string; to: string }[]
  pagination?: {
    direction: string
    limit: number
    has_more: boolean
    next_cursor?: string
  }
}

export type DAGNodeState =
  'done' | 'declined' | 'needs_you' | 'blocked_by_you' | 'blocked' | 'ready'

export interface ClassifiedDAGNode {
  node: TicketGraphNode
  state: DAGNodeState
  downstreamCount: number
  downstreamIds: string[]
  blockingYouIds: string[]
  pendingUpstreamIds: string[]
  why: string
}

export interface ClassifiedDAG {
  byId: Map<string, ClassifiedDAGNode>
  needsYouNodes: ClassifiedDAGNode[]
  doneCount: number
  blockedCount: number
  readyCount: number
  declinedCount: number
  total: number
}

export interface LayoutNode {
  x: number
  y: number
  width: number
  height: number
  node: TicketGraphNode
}

export interface LayoutEdge {
  from: string
  to: string
  path: string
  kind: 'done' | 'needs_you' | 'blocked' | 'declined' | 'ready'
}

export interface DAGLayout {
  nodes: LayoutNode[]
  edges: LayoutEdge[]
  width: number
  height: number
}

export interface TicketDAGProps {
  ticketId: string
  refreshKey?: string
}

export const DAG_NODE_WIDTH = 236
export const DAG_NODE_HEIGHT = 96

const MIN_ZOOM = 0.6
const MAX_ZOOM = 1.4
const ZOOM_STEP = 0.2

function capitalize(value: string): string {
  if (!value) return 'Request'
  return value.charAt(0).toUpperCase() + value.slice(1)
}

function stateLabel(state: DAGNodeState): string {
  switch (state) {
    case 'done':
      return 'done'
    case 'declined':
      return 'declined'
    case 'needs_you':
      return 'needs you'
    case 'blocked_by_you':
      return 'blocked by you'
    case 'blocked':
      return 'blocked'
    case 'ready':
      return 'ready'
  }
}

function ticketHref(node: TicketGraphNode): string {
  return `/tickets/${encodeURIComponent(node.display_id || node.id)}`
}

/**
 * Classifies every node in a dependency graph into an actionable state and computes upstream/
 * downstream impact explanations so the user can see what blocks what and what needs attention.
 */
export function classifyDAG(graph: TicketGraphData): ClassifiedDAG {
  const nodeById = new Map<string, TicketGraphNode>()
  for (const node of graph.nodes) {
    nodeById.set(node.id, node)
  }

  const upstream = new Map<string, string[]>()
  const downstream = new Map<string, string[]>()
  for (const node of graph.nodes) {
    upstream.set(node.id, [])
    downstream.set(node.id, [])
  }

  const seenEdge = new Set<string>()
  for (const edge of graph.edges) {
    if (!nodeById.has(edge.from) || !nodeById.has(edge.to)) continue
    const key = `${edge.from}\0${edge.to}`
    if (seenEdge.has(key)) continue
    seenEdge.add(key)
    downstream.get(edge.from)!.push(edge.to)
    upstream.get(edge.to)!.push(edge.from)
  }

  const isOpen = (node: TicketGraphNode): boolean =>
    node.fulfillment !== 'fulfilled' && node.fulfillment !== 'declined'

  const isNeedsYou = (node: TicketGraphNode): boolean => isOpen(node) && Boolean(node.request)

  const findNearestBlockingYou = (startId: string): string[] => {
    const visited = new Set<string>([startId])
    const queue: string[] = [...(upstream.get(startId) ?? [])]
    const found: string[] = []
    const foundSet = new Set<string>()

    while (queue.length > 0) {
      const id = queue.shift()!
      if (visited.has(id)) continue
      visited.add(id)
      const upNode = nodeById.get(id)
      if (!upNode) continue
      if (isNeedsYou(upNode)) {
        if (!foundSet.has(id)) {
          foundSet.add(id)
          found.push(id)
        }
        continue
      }
      for (const next of upstream.get(id) ?? []) {
        if (!visited.has(next)) queue.push(next)
      }
    }
    return found
  }

  const findPendingDownstream = (startId: string): string[] => {
    const visited = new Set<string>([startId])
    const queue: string[] = [...(downstream.get(startId) ?? [])]
    const pending: string[] = []

    while (queue.length > 0) {
      const id = queue.shift()!
      if (visited.has(id)) continue
      visited.add(id)
      const downNode = nodeById.get(id)
      if (!downNode) continue
      if (isOpen(downNode)) {
        pending.push(downNode.id)
      }
      for (const next of downstream.get(id) ?? []) {
        if (!visited.has(next)) queue.push(next)
      }
    }
    return pending
  }

  const byId = new Map<string, ClassifiedDAGNode>()
  const needsYouNodes: ClassifiedDAGNode[] = []
  let doneCount = 0
  let blockedCount = 0
  let readyCount = 0
  let declinedCount = 0

  for (const node of graph.nodes) {
    const downstreamIds = findPendingDownstream(node.id)
    const downstreamCount = downstreamIds.length
    const pendingUpstreamIds = (upstream.get(node.id) ?? []).filter((upId) => {
      const upNode = nodeById.get(upId)
      return upNode ? isOpen(upNode) : false
    })
    const blockingYouIds = isOpen(node) && !isNeedsYou(node) ? findNearestBlockingYou(node.id) : []

    let state: DAGNodeState
    if (node.fulfillment === 'fulfilled') {
      state = 'done'
      doneCount += 1
    } else if (node.fulfillment === 'declined') {
      state = 'declined'
      declinedCount += 1
    } else if (isNeedsYou(node)) {
      state = 'needs_you'
    } else if (blockingYouIds.length > 0) {
      state = 'blocked_by_you'
      blockedCount += 1
    } else if (!node.all_dependencies_fulfilled || pendingUpstreamIds.length > 0) {
      state = 'blocked'
      blockedCount += 1
    } else {
      state = 'ready'
      readyCount += 1
    }

    let why: string
    switch (state) {
      case 'done':
        why = `Done (${node.status})`
        break
      case 'declined':
        why = `Declined (${node.status})`
        break
      case 'needs_you': {
        const prefix = `${capitalize(node.request?.type || 'request')} needed`
        if (downstreamCount > 0) {
          why = `${prefix} · blocks ${downstreamCount} downstream`
        } else if (node.is_root) {
          why = `${prefix} · this ticket`
        } else {
          why = prefix
        }
        break
      }
      case 'blocked_by_you':
        why = `Waiting on you: ${blockingYouIds.slice(0, 2).join(', ')}`
        break
      case 'blocked':
        why =
          pendingUpstreamIds.length === 1
            ? `Waiting on ${pendingUpstreamIds[0]}`
            : `Waiting on ${pendingUpstreamIds.length} upstream`
        break
      case 'ready':
        why = node.status === 'in_progress' ? 'In progress · deps done' : 'Ready · deps done'
        break
    }

    const classified: ClassifiedDAGNode = {
      node,
      state,
      downstreamCount,
      downstreamIds,
      blockingYouIds,
      pendingUpstreamIds,
      why,
    }
    byId.set(node.id, classified)
    if (state === 'needs_you') needsYouNodes.push(classified)
  }

  needsYouNodes.sort((a, b) => {
    if (Boolean(a.node.is_root) !== Boolean(b.node.is_root)) {
      return a.node.is_root ? -1 : 1
    }
    if (a.downstreamCount !== b.downstreamCount) {
      return b.downstreamCount - a.downstreamCount
    }
    return a.node.id.localeCompare(b.node.id)
  })

  return {
    byId,
    needsYouNodes,
    doneCount,
    blockedCount,
    readyCount,
    declinedCount,
    total: graph.nodes.length,
  }
}

function buildSmoothPath(points: { x: number; y: number }[]): string {
  if (points.length === 0) return ''
  if (points.length === 1) return `M ${points[0]!.x} ${points[0]!.y}`
  if (points.length === 2) {
    return `M ${points[0]!.x} ${points[0]!.y} L ${points[1]!.x} ${points[1]!.y}`
  }

  const parts: string[] = [`M ${points[0]!.x} ${points[0]!.y}`]
  for (let i = 1; i < points.length - 1; i += 1) {
    const curr = points[i]!
    const next = points[i + 1]!
    const midX = (curr.x + next.x) / 2
    const midY = (curr.y + next.y) / 2
    parts.push(`Q ${curr.x} ${curr.y} ${midX} ${midY}`)
  }
  const last = points[points.length - 1]!
  parts.push(`L ${last.x} ${last.y}`)
  return parts.join(' ')
}

function edgeKindFromState(state: DAGNodeState | undefined): LayoutEdge['kind'] {
  switch (state) {
    case 'done':
      return 'done'
    case 'declined':
      return 'declined'
    case 'needs_you':
    case 'blocked_by_you':
      return 'needs_you'
    case 'ready':
      return 'ready'
    default:
      return 'blocked'
  }
}

/**
 * Computes a deterministic layered layout for the dependency graph using dagre and returns
 * top-left positioned node coordinates alongside smooth SVG edge paths.
 */
export function layoutDAG(graph: TicketGraphData, direction: 'LR' | 'TB' = 'LR'): DAGLayout {
  const g = new dagre.graphlib.Graph()
  g.setGraph({
    rankdir: direction,
    nodesep: 28,
    ranksep: 56,
    marginx: 20,
    marginy: 20,
  })
  g.setDefaultEdgeLabel(() => ({}))

  const nodeById = new Map<string, TicketGraphNode>()
  for (const node of graph.nodes) {
    nodeById.set(node.id, node)
    g.setNode(node.id, { width: DAG_NODE_WIDTH, height: DAG_NODE_HEIGHT })
  }

  const seenEdge = new Set<string>()
  for (const edge of graph.edges) {
    if (!nodeById.has(edge.from) || !nodeById.has(edge.to)) continue
    const key = `${edge.from}\0${edge.to}`
    if (seenEdge.has(key)) continue
    seenEdge.add(key)
    g.setEdge(edge.from, edge.to)
  }

  dagre.layout(g)

  const classified = classifyDAG(graph)

  const nodes: LayoutNode[] = []
  let maxX = 0
  let maxY = 0
  for (const node of graph.nodes) {
    const pos = g.node(node.id)
    if (!pos) continue
    const x = pos.x - DAG_NODE_WIDTH / 2
    const y = pos.y - DAG_NODE_HEIGHT / 2
    nodes.push({
      x,
      y,
      width: DAG_NODE_WIDTH,
      height: DAG_NODE_HEIGHT,
      node,
    })
    maxX = Math.max(maxX, x + DAG_NODE_WIDTH)
    maxY = Math.max(maxY, y + DAG_NODE_HEIGHT)
  }

  const edges: LayoutEdge[] = []
  for (const key of seenEdge) {
    const [from, to] = key.split('\0') as [string, string]
    const edgeData = g.edge(from, to)
    const points = edgeData?.points ?? []
    edges.push({
      from,
      to,
      path: buildSmoothPath(points),
      kind: edgeKindFromState(classified.byId.get(from)?.state),
    })
  }

  const graphLabel = g.graph()
  const width = Math.max(graphLabel.width ?? 0, maxX + 20)
  const height = Math.max(graphLabel.height ?? 0, maxY + 20)

  return { nodes, edges, width, height }
}

function markerIdForKind(kind: LayoutEdge['kind']): string {
  switch (kind) {
    case 'done':
      return 'dag-arrow-done'
    case 'needs_you':
      return 'dag-arrow-needs-you'
    case 'declined':
      return 'dag-arrow-declined'
    case 'ready':
      return 'dag-arrow-ready'
    default:
      return 'dag-arrow-blocked'
  }
}

function waitingCalloutWhy(item: ClassifiedDAGNode): string {
  if (item.downstreamCount > 0) {
    return `blocks ${item.downstreamCount} downstream: ${item.downstreamIds.join(', ')}`
  }
  if (item.node.is_root) return 'this ticket'
  return `${capitalize(item.node.request?.type || 'request')} needed`
}

/**
 * Interactive transitive dependency DAG for a ticket, highlighting done, ready, blocked, declined,
 * and human-request nodes with an actionable "Waiting on you" callout.
 */
export function TicketDAG({ ticketId, refreshKey }: TicketDAGProps) {
  const [graph, setGraph] = useState<TicketGraphData | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(false)
  const [direction, setDirection] = useState<'LR' | 'TB'>('LR')
  const [zoom, setZoom] = useState(1)

  useEffect(() => {
    const ctl = new AbortController()
    setLoading(true)
    setError(false)

    try {
      Promise.resolve(
        fetch(`/v1/ui/tickets/${encodeURIComponent(ticketId)}/graph?transitive=true`, {
          signal: ctl.signal,
        }),
      )
        .then(async (res) => {
          if (!res || typeof res.ok !== 'boolean' || !res.ok) {
            throw new Error('failed to load graph')
          }
          const data: unknown = await res.json()
          if (
            !data ||
            typeof data !== 'object' ||
            !Array.isArray((data as TicketGraphData).nodes) ||
            !Array.isArray((data as TicketGraphData).edges)
          ) {
            throw new Error('invalid graph response')
          }
          if (!ctl.signal.aborted) {
            setGraph(data as TicketGraphData)
            setLoading(false)
          }
        })
        .catch(() => {
          if (!ctl.signal.aborted) {
            setGraph(null)
            setError(true)
            setLoading(false)
          }
        })
    } catch {
      if (!ctl.signal.aborted) {
        setGraph(null)
        setError(true)
        setLoading(false)
      }
    }

    return () => ctl.abort()
  }, [ticketId, refreshKey])

  const classified = useMemo(() => (graph ? classifyDAG(graph) : null), [graph])
  const layout = useMemo(() => (graph ? layoutDAG(graph, direction) : null), [graph, direction])

  if (loading) {
    return <p className="dag-status">Loading dependency DAG…</p>
  }

  if (error || !graph || !classified || !layout) {
    return <p className="dag-status">Could not load full dependency DAG.</p>
  }

  if (graph.nodes.length <= 1 && graph.edges.length === 0) {
    return null
  }

  const clampZoom = (next: number) =>
    Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, Math.round(next * 10) / 10))

  const scaledWidth = Math.ceil(layout.width * zoom)
  const scaledHeight = Math.ceil(layout.height * zoom)

  return (
    <section className="dag-panel" aria-label="Full dependency DAG">
      <div className="dag-toolbar">
        <div className="dag-summary">
          <span className="dag-chip" data-kind="done">
            {classified.doneCount}/{classified.total} done
          </span>
          <span className="dag-chip" data-kind="needs_you">
            {classified.needsYouNodes.length} waiting on you
          </span>
          <span className="dag-chip" data-kind="blocked">
            {classified.blockedCount} blocked
          </span>
          <span className="dag-chip" data-kind="ready">
            {classified.readyCount} ready
          </span>
        </div>
        <div className="dag-controls">
          <div className="dag-control-group" role="group" aria-label="Layout direction">
            <button
              type="button"
              className="dag-ctrl-btn"
              aria-pressed={direction === 'LR'}
              onClick={() => setDirection('LR')}
            >
              LR
            </button>
            <button
              type="button"
              className="dag-ctrl-btn"
              aria-pressed={direction === 'TB'}
              onClick={() => setDirection('TB')}
            >
              TB
            </button>
          </div>
          <div className="dag-control-group" role="group" aria-label="Zoom controls">
            <button
              type="button"
              className="dag-ctrl-btn"
              aria-label="Zoom out"
              disabled={zoom <= MIN_ZOOM}
              onClick={() => setZoom((z) => clampZoom(z - ZOOM_STEP))}
            >
              -
            </button>
            <button
              type="button"
              className="dag-ctrl-btn"
              aria-label="Reset zoom"
              onClick={() => setZoom(1)}
            >
              Reset
            </button>
            <button
              type="button"
              className="dag-ctrl-btn"
              aria-label="Zoom in"
              disabled={zoom >= MAX_ZOOM}
              onClick={() => setZoom((z) => clampZoom(z + ZOOM_STEP))}
            >
              +
            </button>
          </div>
        </div>
      </div>

      {classified.needsYouNodes.length > 0 && (
        <div className="dag-waiting-callout" role="region" aria-label="Waiting on you">
          <div className="dag-waiting-title">Waiting on you</div>
          <ul className="dag-waiting-list">
            {classified.needsYouNodes.map((item) => (
              <li key={item.node.id} className="dag-waiting-item">
                <Link
                  className="dag-waiting-link"
                  to={ticketHref(item.node)}
                  title={item.node.display_id || item.node.id}
                >
                  <code className="dag-waiting-id">{item.node.id}</code>
                  <span className="dag-waiting-subject">{item.node.title}</span>
                </Link>
                <span className="dag-waiting-meta">
                  <span className="dag-req-badge">{item.node.request?.type ?? 'request'}</span>
                  {item.node.self_filed && <span className="dag-self-pill">self-filed</span>}
                  <span className="dag-waiting-why">{waitingCalloutWhy(item)}</span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {!graph.complete && (graph.incomplete_reasons?.length ?? 0) > 0 && (
        <p className="dag-partial-notice" role="status">
          Partial graph: {graph.incomplete_reasons!.join(', ')}
        </p>
      )}

      <div className="dag-viewport" data-testid="dag-viewport">
        <div
          className="dag-zoom-box"
          style={{ width: `${scaledWidth}px`, height: `${scaledHeight}px` }}
        >
          <div
            className="dag-canvas"
            data-direction={direction}
            data-zoom={String(zoom)}
            style={{
              width: `${layout.width}px`,
              height: `${layout.height}px`,
              transform: `scale(${zoom})`,
            }}
          >
            <svg
              className="dag-svg"
              width={layout.width}
              height={layout.height}
              viewBox={`0 0 ${layout.width} ${layout.height}`}
              aria-hidden="true"
            >
              <defs>
                <marker
                  id="dag-arrow-done"
                  viewBox="0 0 10 10"
                  refX="9"
                  refY="5"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto-start-reverse"
                >
                  <path className="dag-marker" data-kind="done" d="M 0 1 L 10 5 L 0 9 z" />
                </marker>
                <marker
                  id="dag-arrow-needs-you"
                  viewBox="0 0 10 10"
                  refX="9"
                  refY="5"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto-start-reverse"
                >
                  <path className="dag-marker" data-kind="needs_you" d="M 0 1 L 10 5 L 0 9 z" />
                </marker>
                <marker
                  id="dag-arrow-declined"
                  viewBox="0 0 10 10"
                  refX="9"
                  refY="5"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto-start-reverse"
                >
                  <path className="dag-marker" data-kind="declined" d="M 0 1 L 10 5 L 0 9 z" />
                </marker>
                <marker
                  id="dag-arrow-ready"
                  viewBox="0 0 10 10"
                  refX="9"
                  refY="5"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto-start-reverse"
                >
                  <path className="dag-marker" data-kind="ready" d="M 0 1 L 10 5 L 0 9 z" />
                </marker>
                <marker
                  id="dag-arrow-blocked"
                  viewBox="0 0 10 10"
                  refX="9"
                  refY="5"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto-start-reverse"
                >
                  <path className="dag-marker" data-kind="blocked" d="M 0 1 L 10 5 L 0 9 z" />
                </marker>
              </defs>
              {layout.edges.map((edge) => (
                <path
                  key={`${edge.from}->${edge.to}`}
                  className="dag-edge"
                  data-kind={edge.kind}
                  d={edge.path}
                  markerEnd={`url(#${markerIdForKind(edge.kind)})`}
                />
              ))}
            </svg>

            {layout.nodes.map((item) => {
              const info = classified.byId.get(item.node.id)!
              return (
                <Link
                  key={item.node.id}
                  to={ticketHref(item.node)}
                  className="dag-node"
                  data-state={info.state}
                  data-current={item.node.is_root ? 'true' : undefined}
                  data-node-id={item.node.id}
                  style={{
                    left: `${item.x}px`,
                    top: `${item.y}px`,
                    width: `${item.width}px`,
                    height: `${item.height}px`,
                  }}
                  title={`${item.node.id}: ${item.node.title}`}
                >
                  <div className="dag-node-head">
                    <code className="dag-node-id">{item.node.id}</code>
                    <span className="dag-node-badges">
                      <span className="dag-node-state" data-state={info.state}>
                        {stateLabel(info.state)}
                      </span>
                      {item.node.is_root && <span className="dag-node-here">HERE</span>}
                    </span>
                  </div>
                  <div className="dag-node-title">{item.node.title}</div>
                  <div className="dag-node-why">{info.why}</div>
                </Link>
              )
            })}
          </div>
        </div>
      </div>
    </section>
  )
}
