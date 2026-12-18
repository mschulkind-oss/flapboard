import { createContext, useContext, useId, useState, type KeyboardEvent } from 'react'
import { Badge, type Tone } from '../design-system'
import './DependencyGraph.css'

/** DependencyRef mirrors model.DependencyRef JSON. An empty id marks a restricted (hidden) ref. */
export interface DependencyRef {
  id: string
  display_id: string
  project: string
  status: string
  title: string
}

export type Relation = 'depends_on' | 'blocks'

/** GraphNode is a dependency plus optional deeper links (a nested chain). */
export interface GraphNode extends DependencyRef {
  relation: Relation
  restricted?: boolean
  children?: GraphNode[]
}

export interface GraphCenter {
  display_id: string
  title: string
  project: string
  status: string
}

export interface DependencyGraphProps {
  center: GraphCenter
  dependsOn: GraphNode[]
  blocks: GraphNode[]
  /** True when the server could not load dependency summaries (partial data). */
  unavailable?: boolean
  /** Depth after which nested chains stop indenting (cumulative indent is capped here). */
  maxIndentDepth?: number
}

/** Horizontal step per nesting level, in px. */
const INDENT_STEP_PX = 14

const RELATION_LABEL: Record<Relation, string> = {
  depends_on: 'Depends on',
  blocks: 'Blocks',
}

interface GraphState {
  /** Stop key of the roving-focus target (null means the first stop). */
  activeKey: string | null
  setActiveKey: (key: string) => void
  /** Prefix that keeps DOM ids unique across graph instances. */
  idPrefix: string
  maxIndentDepth: number
}

const GraphContext = createContext<GraphState | null>(null)

function useGraph(): GraphState {
  const ctx = useContext(GraphContext)
  if (!ctx) throw new Error('DependencyGraph context missing')
  return ctx
}

function statusTone(status: string): Tone {
  switch (status) {
    case 'done':
    case 'closed':
      return 'ok'
    case 'blocked':
    case 'open':
      return 'warn'
    case 'cancelled':
      return 'danger'
    case '':
      return 'neutral'
    default:
      return 'info'
  }
}

function nodeLabel(n: GraphNode): string {
  return n.restricted ? 'restricted' : n.display_id || n.id
}

/** Cumulative indent (px) for a nesting depth; capped at maxIndentDepth levels. */
function indentForDepth(depth: number, maxIndentDepth: number): number {
  return Math.min(depth, maxIndentDepth) * INDENT_STEP_PX
}

/** Stable, DOM-safe fragment built from a stop key. */
function safeKey(key: string): string {
  return key.replace(/[^a-zA-Z0-9_-]/g, '_')
}

/** Moves focus between graph stops with ArrowUp/ArrowDown (roving across all groups and nodes). */
function onGraphKey(e: KeyboardEvent<HTMLDivElement>) {
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
  const stops = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>('[data-graph-stop]'))
  const idx = stops.indexOf(document.activeElement as HTMLButtonElement)
  if (idx < 0) return
  e.preventDefault()
  const next = e.key === 'ArrowDown' ? Math.min(stops.length - 1, idx + 1) : Math.max(0, idx - 1)
  stops[next]?.focus()
}

/** Enter and Space toggle; handled here so keyboard and pointer share one path. */
function isToggleKey(e: KeyboardEvent<HTMLButtonElement>): boolean {
  return e.key === 'Enter' || e.key === ' '
}

/** Roving tabIndex: exactly one stop is tabbable, the active one (or the first when none). */
function stopProps(key: string, firstKey: string, g: GraphState) {
  const active = g.activeKey ?? firstKey
  return {
    'data-graph-stop': key,
    tabIndex: active === key ? 0 : -1,
    onFocus: () => g.setActiveKey(key),
  }
}

function GraphItem({
  node,
  depth,
  path,
  firstKey,
  parentDepthIndent,
}: {
  node: GraphNode
  depth: number
  path: string
  firstKey: string
  parentDepthIndent: number
}) {
  const g = useGraph()
  const [open, setOpen] = useState(false)
  const kids = node.children ?? []
  const panelId = `${g.idPrefix}-panel-${safeKey(path)}`
  const indent = indentForDepth(depth, g.maxIndentDepth)
  // Each level adds only its step, so the cumulative margin of a nested item equals indentForDepth.
  const step = indent - parentDepthIndent
  const label = nodeLabel(node)

  const toggle = () => setOpen((v) => !v)

  return (
    <li
      className="dep-item"
      data-depth={depth}
      data-relation={node.relation}
      data-restricted={node.restricted ? 'true' : undefined}
      style={{ marginLeft: step }}
    >
      <button
        type="button"
        className="dep-node"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        {...stopProps(`n:${path}`, firstKey, g)}
        onClick={toggle}
        onKeyDown={(e: KeyboardEvent<HTMLButtonElement>) => {
          if (!isToggleKey(e)) return
          e.preventDefault()
          toggle()
        }}
      >
        <span className="dep-rel">{RELATION_LABEL[node.relation]}</span>{' '}
        <span className="dep-id">{label}</span>
        {!node.restricted && (
          <>
            {' '}
            <Badge tone={statusTone(node.status)}>{node.status || 'no status'}</Badge>
          </>
        )}
      </button>
      {open && (
        <div id={panelId} className="dep-detail" role="region" aria-label={`Details for ${label}`}>
          {node.restricted ? (
            <p className="dep-restricted">
              This dependency is outside your access scope. Its details are hidden.
            </p>
          ) : (
            <>
              <p className="dep-title">{node.title || 'untitled'}</p>
              <p className="dep-project">
                project <span className="dep-project-name">{node.project || 'unknown'}</span>
              </p>
              {node.id && (
                <a href={`/tickets/${encodeURIComponent(node.display_id || node.id)}`}>
                  Open {node.display_id || node.id}
                </a>
              )}
            </>
          )}
          {kids.length > 0 && (
            <ul className="dep-children" aria-label={`Chain below ${label}`}>
              {kids.map((k, i) => (
                <GraphItem
                  key={`${path}.${i}`}
                  node={{ ...k, relation: node.relation }}
                  depth={depth + 1}
                  path={`${path}.${i}`}
                  firstKey={firstKey}
                  parentDepthIndent={indent}
                />
              ))}
            </ul>
          )}
        </div>
      )}
    </li>
  )
}

function ProjectGroup({
  project,
  nodes,
  groupIndex,
  firstKey,
}: {
  project: string
  nodes: GraphNode[]
  groupIndex: number
  firstKey: string
}) {
  const g = useGraph()
  const [open, setOpen] = useState(true)
  const listId = `${g.idPrefix}-group-${groupIndex}`
  const key = `g:${groupIndex}`
  return (
    <section className="dep-group" data-project={project}>
      <button
        type="button"
        className="dep-group-toggle"
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        {...stopProps(key, firstKey, g)}
        onClick={() => setOpen((v) => !v)}
        onKeyDown={(e: KeyboardEvent<HTMLButtonElement>) => {
          if (!isToggleKey(e)) return
          e.preventDefault()
          setOpen((v) => !v)
        }}
      >
        {project} <span className="dep-count">({nodes.length})</span>
      </button>
      {open && (
        <ul id={listId} className="dep-list" aria-label={`${project} dependencies`}>
          {nodes.map((n, i) => (
            <GraphItem
              key={`${groupIndex}.${i}`}
              node={n}
              depth={0}
              path={`${groupIndex}.${i}`}
              firstKey={firstKey}
              parentDepthIndent={0}
            />
          ))}
        </ul>
      )}
    </section>
  )
}

function groupByProject(nodes: GraphNode[]): Map<string, GraphNode[]> {
  const groups = new Map<string, GraphNode[]>()
  for (const n of nodes) {
    const key = n.restricted ? 'restricted' : n.project || 'unknown'
    const list = groups.get(key) ?? []
    list.push(n)
    groups.set(key, list)
  }
  return groups
}

/** Accessible fallback: every relationship as a plain list, with no interaction required. */
function FallbackList({ all }: { all: GraphNode[] }) {
  return (
    <ul className="dep-fallback" aria-label="Dependency list">
      {all.map((n, i) => (
        <li key={`fb-${i}`}>
          {RELATION_LABEL[n.relation]}:{' '}
          {n.restricted ? 'restricted dependency' : n.display_id || n.id}
          {!n.restricted && ` — ${n.status || 'no status'} — ${n.title || 'untitled'}`}
        </li>
      ))}
    </ul>
  )
}

function flatten(nodes: GraphNode[]): GraphNode[] {
  return nodes.flatMap((n) => [
    n,
    ...flatten((n.children ?? []).map((k) => ({ ...k, relation: n.relation }))),
  ])
}

/**
 * DependencyGraph: interactive, grouped by project, keyboard-navigable (ArrowUp/ArrowDown move
 * between groups and nodes; Enter/Space toggle). Restricted refs stay visible as placeholders and
 * partial data is stated, never guessed. A plain list mirrors every relationship for assistive tech.
 */
export function DependencyGraph({
  center,
  dependsOn,
  blocks,
  unavailable = false,
  maxIndentDepth = 4,
}: DependencyGraphProps) {
  const idPrefix = `dep-${safeKey(useId())}`
  const [activeKey, setActiveKey] = useState<string | null>(null)
  const all = [...dependsOn, ...blocks]
  const flat = flatten(all)
  const total = flat.length
  const groups = Array.from(groupByProject(all).entries())
  const firstKey = groups.length > 0 ? 'g:0' : ''
  const state: GraphState = { activeKey, setActiveKey, idPrefix, maxIndentDepth }

  return (
    <GraphContext.Provider value={state}>
      <section
        className="dependency-graph"
        aria-label="Dependency graph"
        data-testid="dependency-graph"
      >
        <p className="dep-center">
          <strong>{center.display_id}</strong> {center.title}
        </p>
        {unavailable && (
          <p className="dep-unavailable" role="status">
            Dependency data is unavailable for this ticket. Relationships below may be incomplete.
          </p>
        )}
        {total === 0 && !unavailable && (
          <p className="dep-empty">No dependencies or blocked tickets.</p>
        )}
        {total > 0 && (
          <div
            className="dep-graph"
            role="group"
            aria-label="Dependencies by project"
            onKeyDown={onGraphKey}
          >
            {groups.map(([project, nodes], gi) => (
              <ProjectGroup
                key={`${gi}`}
                project={project}
                nodes={nodes}
                groupIndex={gi}
                firstKey={firstKey}
              />
            ))}
          </div>
        )}
        {total > 0 && <FallbackList all={flat} />}
      </section>
    </GraphContext.Provider>
  )
}
