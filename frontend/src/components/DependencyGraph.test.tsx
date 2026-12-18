import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { DependencyGraph, type GraphNode } from './DependencyGraph'

const center = {
  display_id: 'FLAP-14',
  title: 'Ship the ticket detail page',
  project: 'flapboard',
  status: 'active',
}

function dep(overrides: Partial<GraphNode> & Pick<GraphNode, 'id'>): GraphNode {
  return {
    display_id: `${overrides.id}-slug`,
    project: 'flapboard',
    status: 'open',
    title: `Title of ${overrides.id}`,
    relation: 'depends_on',
    ...overrides,
  }
}

function chain(depth: number): GraphNode | undefined {
  if (depth === 0) return undefined
  const node = dep({ id: `FLAP-${100 + depth}`, display_id: `FLAP-${100 + depth}-level` })
  const next = chain(depth - 1)
  if (next) node.children = [next]
  return node
}

/** Sum of the per-level margins from an item up to the root, i.e. its cumulative indent. */
function cumulativeIndent(li: HTMLElement): number {
  let total = 0
  let el: HTMLElement | null = li
  while (el) {
    if (el.matches('li.dep-item')) total += parseFloat(el.style.marginLeft || '0')
    el = el.parentElement
  }
  return total
}

describe('DependencyGraph', () => {
  describe('normal state', () => {
    it('expands and collapses a dependency node with aria-expanded', () => {
      render(<DependencyGraph center={center} dependsOn={[dep({ id: 'FLAP-9' })]} blocks={[]} />)
      const node = screen.getByRole('button', { name: /Depends on FLAP-9-slug/ })
      expect(node).toHaveAttribute('aria-expanded', 'false')
      fireEvent.click(node)
      expect(node).toHaveAttribute('aria-expanded', 'true')
      expect(screen.getByRole('region', { name: 'Details for FLAP-9-slug' })).toHaveTextContent(
        'Title of FLAP-9',
      )
      fireEvent.click(node)
      expect(screen.queryByRole('region', { name: 'Details for FLAP-9-slug' })).toBeNull()
    })

    it('toggles a node with Enter and Space exactly once per key press', () => {
      render(<DependencyGraph center={center} dependsOn={[dep({ id: 'FLAP-9' })]} blocks={[]} />)
      const node = screen.getByRole('button', { name: /Depends on FLAP-9-slug/ })
      fireEvent.keyDown(node, { key: 'Enter' })
      expect(node).toHaveAttribute('aria-expanded', 'true')
      fireEvent.keyDown(node, { key: ' ' })
      expect(node).toHaveAttribute('aria-expanded', 'false')
    })

    it('collapses a project group and hides its list', () => {
      render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'OPS-3', project: 'ops' })]}
          blocks={[]}
        />,
      )
      const group = screen.getByRole('button', { name: /^ops/ })
      expect(group).toHaveAttribute('aria-expanded', 'true')
      expect(screen.getByRole('list', { name: 'ops dependencies' })).toBeInTheDocument()
      fireEvent.click(group)
      expect(group).toHaveAttribute('aria-expanded', 'false')
      expect(screen.queryByRole('list', { name: 'ops dependencies' })).toBeNull()
    })

    it('moves roving focus with ArrowDown and ArrowUp and keeps one tab stop', () => {
      render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'FLAP-11' })]}
          blocks={[]}
        />,
      )
      const graph = screen.getByRole('group', { name: 'Dependencies by project' })
      const stops = within(graph).getAllByRole('button')
      const tabbable = stops.filter((s) => s.tabIndex === 0)
      expect(tabbable).toHaveLength(1)
      expect(tabbable[0]).toBe(stops[0])

      stops[0].focus()
      fireEvent.keyDown(graph, { key: 'ArrowDown' })
      expect(document.activeElement).toBe(stops[1])
      expect(stops[1].tabIndex).toBe(0)
      expect(stops[0].tabIndex).toBe(-1)

      fireEvent.keyDown(graph, { key: 'ArrowUp' })
      expect(document.activeElement).toBe(stops[0])
      fireEvent.keyDown(graph, { key: 'ArrowUp' })
      expect(document.activeElement).toBe(stops[0])
    })

    it('mirrors every relationship in the accessible fallback list', () => {
      render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'OPS-3', project: 'ops' })]}
          blocks={[dep({ id: 'DOCS-2', project: 'docs', relation: 'blocks' })]}
        />,
      )
      const list = screen.getByRole('list', { name: 'Dependency list' })
      const items = within(list).getAllByRole('listitem')
      expect(items).toHaveLength(3)
      expect(items[0]).toHaveTextContent('Depends on: FLAP-9-slug — open — Title of FLAP-9')
      expect(items[2]).toHaveTextContent('Blocks: DOCS-2-slug')
    })
  })

  describe('deep-nested state', () => {
    it('caps cumulative indentation on deep chains while keeping the true depth', () => {
      const { container } = render(
        <DependencyGraph
          center={center}
          dependsOn={[chain(7) as GraphNode]}
          blocks={[]}
          maxIndentDepth={3}
        />,
      )
      for (let d = 0; d < 7; d++) {
        const btn = container.querySelector<HTMLButtonElement>(`li[data-depth="${d}"] > button`)
        expect(btn).not.toBeNull()
        fireEvent.click(btn as HTMLButtonElement)
      }
      const deepest = container.querySelector<HTMLElement>('li[data-depth="6"]')
      expect(deepest).not.toBeNull()
      expect(cumulativeIndent(deepest as HTMLElement)).toBe(3 * 14)
      const shallow = container.querySelector<HTMLElement>('li[data-depth="1"]') as HTMLElement
      expect(cumulativeIndent(shallow)).toBe(1 * 14)
    })

    it('lists every nested link in the fallback list', () => {
      render(<DependencyGraph center={center} dependsOn={[chain(3) as GraphNode]} blocks={[]} />)
      const list = screen.getByRole('list', { name: 'Dependency list' })
      expect(within(list).getAllByRole('listitem')).toHaveLength(3)
    })
  })

  describe('siding state', () => {
    it('renders a siding center and external-project dependencies', () => {
      render(
        <DependencyGraph
          center={{ ...center, project: 'external-gh', status: 'siding' }}
          dependsOn={[dep({ id: 'GH-88', project: 'external-gh' })]}
          blocks={[]}
        />,
      )
      expect(screen.getByText('FLAP-14')).toBeInTheDocument()
      expect(screen.getByRole('button', { name: /^external-gh/ })).toBeInTheDocument()
    })
  })

  describe('multi-project state', () => {
    it('groups dependencies by project with one group per project', () => {
      const { container } = render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'OPS-3', project: 'ops' })]}
          blocks={[dep({ id: 'DOCS-2', project: 'docs', relation: 'blocks' })]}
        />,
      )
      const groups = Array.from(container.querySelectorAll('section.dep-group')).map((g) =>
        g.getAttribute('data-project'),
      )
      expect(groups).toEqual(['flapboard', 'ops', 'docs'])
    })
  })

  describe('partial and unavailable state', () => {
    it('states unavailable dependency data without guessing relationships', () => {
      render(<DependencyGraph center={center} dependsOn={[]} blocks={[]} unavailable />)
      expect(screen.getByRole('status')).toHaveTextContent('Dependency data is unavailable')
      expect(screen.queryByText('No dependencies or blocked tickets.')).toBeNull()
      expect(screen.queryByRole('list', { name: 'Dependency list' })).toBeNull()
    })

    it('marks partial data as possibly incomplete alongside the known links', () => {
      render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' })]}
          blocks={[]}
          unavailable
        />,
      )
      expect(screen.getByRole('status')).toHaveTextContent('may be incomplete')
      expect(screen.getByRole('list', { name: 'Dependency list' })).toHaveTextContent('FLAP-9-slug')
    })
  })

  describe('inaccessible and restricted state', () => {
    it('shows a restricted placeholder that reveals no ticket details', () => {
      render(
        <DependencyGraph
          center={center}
          dependsOn={[
            {
              id: '',
              display_id: '',
              project: '',
              status: '',
              title: '',
              relation: 'depends_on',
              restricted: true,
            },
          ]}
          blocks={[]}
        />,
      )
      const node = screen.getByRole('button', { name: /Depends on restricted/ })
      expect(node.closest('li')).toHaveAttribute('data-restricted', 'true')
      fireEvent.click(node)
      expect(screen.getByText(/outside your access scope/)).toBeInTheDocument()
      expect(screen.getByRole('list', { name: 'Dependency list' })).toHaveTextContent(
        'restricted dependency',
      )
      expect(screen.queryByText('no status')).toBeNull()
    })

    it('does not leak the project or title of a restricted ref', () => {
      render(
        <DependencyGraph
          center={center}
          dependsOn={[
            dep({
              id: 'SECRET-1',
              project: 'secret-proj',
              title: 'Hidden title',
              restricted: true,
            }),
          ]}
          blocks={[]}
        />,
      )
      expect(screen.queryByText(/secret-proj/)).toBeNull()
      expect(document.body).not.toHaveTextContent('Hidden title')
      expect(document.body).not.toHaveTextContent('SECRET-1')
    })
  })

  describe('empty state', () => {
    it('states that there are no dependencies or blocked tickets', () => {
      render(<DependencyGraph center={center} dependsOn={[]} blocks={[]} />)
      expect(screen.getByText('No dependencies or blocked tickets.')).toBeInTheDocument()
      expect(screen.queryByRole('group', { name: 'Dependencies by project' })).toBeNull()
    })
  })

  describe('live refresh roving focus', () => {
    /** Rendered stops that Tab can reach (tabIndex 0). */
    function tabbableStops(container: HTMLElement): HTMLElement[] {
      return Array.from(container.querySelectorAll<HTMLElement>('[data-graph-stop]')).filter(
        (el) => el.tabIndex === 0,
      )
    }

    function stopFor(label: RegExp): HTMLElement {
      return screen.getByRole('button', { name: label })
    }

    it('keeps exactly one tabbable stop when a refresh removes the focused node', () => {
      const { container, rerender } = render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'FLAP-11' })]}
          blocks={[]}
        />,
      )
      stopFor(/Depends on FLAP-11-slug/).focus()
      rerender(<DependencyGraph center={center} dependsOn={[dep({ id: 'FLAP-9' })]} blocks={[]} />)
      const tabbable = tabbableStops(container)
      expect(tabbable).toHaveLength(1)
      expect(tabbable[0]).toHaveAttribute('data-graph-stop', 'g:flapboard')
    })

    it('keeps exactly one tabbable stop when a refresh removes a nested focused node', () => {
      const parent = dep({ id: 'FLAP-9', children: [dep({ id: 'FLAP-10' })] })
      const { container, rerender } = render(
        <DependencyGraph center={center} dependsOn={[parent]} blocks={[]} />,
      )
      fireEvent.click(stopFor(/Depends on FLAP-9-slug/))
      stopFor(/Depends on FLAP-10-slug/).focus()
      rerender(<DependencyGraph center={center} dependsOn={[dep({ id: 'FLAP-9' })]} blocks={[]} />)
      expect(tabbableStops(container)).toHaveLength(1)
    })

    it('recovers a single tab stop from non-empty to empty to non-empty', () => {
      const { container, rerender } = render(
        <DependencyGraph center={center} dependsOn={[dep({ id: 'FLAP-9' })]} blocks={[]} />,
      )
      stopFor(/Depends on FLAP-9-slug/).focus()
      rerender(<DependencyGraph center={center} dependsOn={[]} blocks={[]} />)
      expect(container.querySelectorAll('[data-graph-stop]')).toHaveLength(0)
      rerender(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'OPS-3', project: 'ops' })]}
          blocks={[]}
        />,
      )
      const tabbable = tabbableStops(container)
      expect(tabbable).toHaveLength(1)
      expect(tabbable[0]).toHaveAttribute('data-graph-stop', 'g:ops')
    })

    it('moves the tab stop off a collapsed group that held the active node', () => {
      const { container } = render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'OPS-3', project: 'ops' })]}
          blocks={[]}
        />,
      )
      stopFor(/Depends on OPS-3-slug/).focus()
      fireEvent.click(stopFor(/^ops/))
      expect(screen.queryByRole('button', { name: /Depends on OPS-3-slug/ })).toBeNull()
      const tabbable = tabbableStops(container)
      expect(tabbable).toHaveLength(1)
      expect(tabbable[0]).toHaveAttribute('data-graph-stop', 'g:flapboard')
    })

    it('keeps the tab stop on the same dependency when refs are reordered', () => {
      const { container, rerender } = render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'FLAP-11' })]}
          blocks={[]}
        />,
      )
      const later = stopFor(/Depends on FLAP-11-slug/)
      later.focus()
      rerender(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-11' }), dep({ id: 'FLAP-9' })]}
          blocks={[]}
        />,
      )
      const tabbable = tabbableStops(container)
      expect(tabbable).toHaveLength(1)
      expect(tabbable[0]).toBe(later)
      expect(tabbable[0]).toHaveTextContent('FLAP-11-slug')
    })

    it('moves focus to the fallback stop when the focused stop is removed while focused', () => {
      const { container, rerender } = render(
        <DependencyGraph
          center={center}
          dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'FLAP-11' })]}
          blocks={[]}
        />,
      )
      stopFor(/Depends on FLAP-11-slug/).focus()
      rerender(<DependencyGraph center={center} dependsOn={[dep({ id: 'FLAP-9' })]} blocks={[]} />)
      expect(document.activeElement).not.toBe(document.body)
      expect(document.activeElement).toBe(tabbableStops(container)[0])
      expect(document.activeElement).toHaveAttribute('data-graph-stop', 'g:flapboard')
    })

    it('does not steal focus from an element outside the graph on refresh', () => {
      const outside = document.createElement('button')
      outside.textContent = 'Outside'
      document.body.appendChild(outside)
      try {
        const { rerender } = render(
          <DependencyGraph
            center={center}
            dependsOn={[dep({ id: 'FLAP-9' }), dep({ id: 'FLAP-11' })]}
            blocks={[]}
          />,
        )
        stopFor(/Depends on FLAP-11-slug/).focus()
        outside.focus()
        rerender(
          <DependencyGraph center={center} dependsOn={[dep({ id: 'FLAP-9' })]} blocks={[]} />,
        )
        expect(document.activeElement).toBe(outside)
      } finally {
        outside.remove()
      }
    })
  })

  it('gives each instance unique DOM ids', () => {
    const { container } = render(
      <>
        <DependencyGraph center={center} dependsOn={[chain(2) as GraphNode]} blocks={[]} />
        <DependencyGraph center={center} dependsOn={[chain(2) as GraphNode]} blocks={[]} />
      </>,
    )
    expect(container.querySelectorAll('[data-testid="dependency-graph"]')).toHaveLength(2)
    const ids = Array.from(container.querySelectorAll('[id]')).map((el) => el.id)
    expect(ids.length).toBeGreaterThan(0)
    expect(new Set(ids).size).toBe(ids.length)
    const controls = Array.from(container.querySelectorAll('[aria-controls]')).map((el) =>
      el.getAttribute('aria-controls'),
    )
    for (const c of controls) expect(ids).toContain(c)
  })
})
