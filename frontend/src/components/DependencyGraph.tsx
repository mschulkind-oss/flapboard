import {
  createContext,
  useContext,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react'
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
  /** Stop key that is tabbable: the active stop when still rendered, else the first rendered stop. */
  tabKey: string | null
  setActiveKey: (key: string) => void
  /** Prefix that keeps DOM ids unique across graph instances. */
  idPrefix: string
  maxIndentDepth: number
  /** Re-reads the rendered stops after a commit and repairs the roving target and lost focus. */
  sync: () => void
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
    case 'resolved':
    case 'upstreamed':
      return 'ok'
    case 'blocked':
    case 'open':
    case 'triaged':
    case 'in_progress':
    case 'needs_info':
    case 'paused':
      return 'warn'
    case 'cancelled':
    case 'wontfix':
    case 'dismissed':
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

/** Roving target: the active stop when it is rendered, otherwise the first rendered stop. */
function pickTabKey(rendered: string[], active: string | null): string | null {
  if (active !== null && rendered.includes(active)) return active
  return rendered[0] ?? null
}

/** Roving tabIndex: exactly one stop is tabbable, the effective target from pickTabKey. */
function stopProps(key: string, g: GraphState) {
  return {
    'data-graph-stop': key,
    tabIndex: g.tabKey === key ? 0 : -1,
    onFocus: () => g.setActiveKey(key),
  }
}

/**
 * Stable segments for sibling nodes. Identified nodes use their canonical id (so a reorder keeps
 * the same stop key); restricted or id-less nodes fall back to position. Duplicate ids get a suffix.
 */
function stopSegments(nodes: GraphNode[]): string[] {
  const seen = new Map<string, number>()
  return nodes.map((n, i) => {
    if (n.restricted || !n.id) return `i:${i}`
    const base = `id:${encodeURIComponent(n.id)}`
    const count = seen.get(base) ?? 0
    seen.set(base, count + 1)
    return count === 0 ? base : `${base}#${count}`
  })
}

/** Stop key of a project group, derived from the project name. */
function groupStopKey(project: string): string {
  return `g:${encodeURIComponent(project)}`
}

function GraphItem({
  node,
  depth,
  stopKey,
  parentDepthIndent,
  ancestors = [],
}: {
  node: GraphNode
  depth: number
  stopKey: string
  parentDepthIndent: number
  /** IDs on this branch's path from the root; a child repeating one of them is a cycle. */
  ancestors?: string[]
}) {
  const g = useGraph()
  const [open, setOpen] = useState(false)
  const itemId = useId()
  useLayoutEffect(() => {
    g.sync()
  })
  const branch = node.id ? [...ancestors, node.id] : ancestors
  const kids = (node.children ?? []).filter((k) => !(k.id && branch.includes(k.id)))
  const kidSegments = stopSegments(kids)
  const panelId = `${g.idPrefix}-panel-${safeKey(itemId)}`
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
        {...stopProps(stopKey, g)}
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
                  key={kidSegments[i]}
                  node={{ ...k, relation: node.relation }}
                  depth={depth + 1}
                  stopKey={`${stopKey}/${kidSegments[i]}`}
                  parentDepthIndent={indent}
                  ancestors={branch}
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
}: {
  project: string
  nodes: GraphNode[]
  groupIndex: number
}) {
  const g = useGraph()
  const [open, setOpen] = useState(true)
  useLayoutEffect(() => {
    g.sync()
  })
  const listId = `${g.idPrefix}-group-${groupIndex}`
  const key = groupStopKey(project)
  const segments = stopSegments(nodes)
  return (
    <section className="dep-group" data-project={project}>
      <button
        type="button"
        className="dep-group-toggle"
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        {...stopProps(key, g)}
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
              key={segments[i]}
              node={n}
              depth={0}
              stopKey={`${key}/${segments[i]}`}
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

/** Flattens the visible graph; a child that repeats an ID on its own branch is skipped (cycle guard). */
function flatten(nodes: GraphNode[], ancestors: string[] = []): GraphNode[] {
  return nodes.flatMap((n) => {
    const branch = n.id ? [...ancestors, n.id] : ancestors
    const kids = (n.children ?? []).filter((k) => !(k.id && branch.includes(k.id)))
    return [
      n,
      ...flatten(
        kids.map((k) => ({ ...k, relation: n.relation })),
        branch,
      ),
    ]
  })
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
  const sectionRef = useRef<HTMLElement>(null)
  /** Stop key that held focus last; null once focus is known to have moved outside the graph. */
  const lastFocusedRef = useRef<string | null>(null)
  const renderedSigRef = useRef('')
  const [activeKey, setActiveKeyState] = useState<string | null>(null)
  const [renderedSig, setRenderedSig] = useState('')
  const rendered = renderedSig === '' ? [] : renderedSig.split('\n')
  const all = [...dependsOn, ...blocks]
  const flat = flatten(all)
  const total = flat.length
  const groups = Array.from(groupByProject(all).entries())
  const tabKey = pickTabKey(rendered, activeKey)

  const setActiveKey = (key: string) => {
    lastFocusedRef.current = key
    setActiveKeyState(key)
  }

  const sync = () => {
    const root = sectionRef.current
    if (!root) return
    const stops = Array.from(root.querySelectorAll<HTMLElement>('[data-graph-stop]'))
    const keys = stops.map((el) => el.getAttribute('data-graph-stop') ?? '')
    const sig = keys.join('\n')
    if (sig !== renderedSigRef.current) {
      renderedSigRef.current = sig
      setRenderedSig(sig)
    }
    // Focus was on a stop that a refresh or collapse removed: move it to the tabbable stop.
    // Focus that is elsewhere (on any element other than the body) is never taken.
    const lost = lastFocusedRef.current
    if (lost === null || keys.includes(lost)) return
    const active = document.activeElement
    if (active !== null && active !== document.body) return
    const target = pickTabKey(keys, activeKey)
    const el = stops.find((s) => s.getAttribute('data-graph-stop') === target)
    if (!el || target === null) {
      lastFocusedRef.current = null
      return
    }
    lastFocusedRef.current = target
    el.focus()
  }

  useLayoutEffect(() => {
    sync()
  })

  const state: GraphState = { tabKey, setActiveKey, idPrefix, maxIndentDepth, sync }

  return (
    <GraphContext.Provider value={state}>
      <section
        ref={sectionRef}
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
            onBlur={(e) => {
              const next = e.relatedTarget
              if (next instanceof Node && !e.currentTarget.contains(next)) {
                lastFocusedRef.current = null
              }
            }}
          >
            {groups.map(([project, nodes], gi) => (
              <ProjectGroup key={project} project={project} nodes={nodes} groupIndex={gi} />
            ))}
          </div>
        )}
        {total > 0 && <FallbackList all={flat} />}
      </section>
    </GraphContext.Provider>
  )
}
