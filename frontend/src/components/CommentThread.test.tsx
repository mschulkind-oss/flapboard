import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CommentThread, MAX_INDENT_DEPTH, type CommentData, type ThreadNode } from './CommentThread'
import type { ProjectDirectory } from './MarkdownView'

function comment(id: string, extra: Partial<CommentData> = {}): CommentData {
  return {
    id,
    author: 'alice',
    body: `body of ${id}`,
    created_at: '2026-12-18T00:00:00Z',
    visibility: 'internal',
    ...extra,
  }
}

function node(
  id: string,
  depth: number,
  children: ThreadNode[] = [],
  extra: Partial<CommentData> = {},
  flags: Partial<ThreadNode> = {},
): ThreadNode {
  return {
    Comment: comment(id, extra),
    Children: children.length ? children : null,
    Depth: depth,
    ...flags,
  }
}

/** chain builds a single nested path of `length` replies below the root (depths 0..length). */
function chain(length: number): ThreadNode {
  let current = node('c-leaf', length)
  for (let d = length - 1; d >= 0; d--) current = node(`c-${d}`, d, [current])
  return current
}

/** cumulativePx sums the inline margin of the li ancestors, i.e. the real horizontal offset. */
function cumulativePx(li: HTMLElement): number {
  let px = 0
  let el: HTMLElement | null = li
  while (el) {
    if (el.matches('li.comment-node')) px += parseFloat(el.style.marginLeft || '0')
    el = el.parentElement
  }
  return px
}

const nodeById = (container: HTMLElement, id: string) =>
  container.querySelector(`article[aria-label^="Comment ${id} "]`)?.closest('li') as HTMLElement

describe('CommentThread cumulative indentation', () => {
  it('renders arbitrary-depth replies as nested lists', () => {
    const { container } = render(<CommentThread nodes={[chain(9)]} />)
    expect(container.querySelectorAll('li.comment-node')).toHaveLength(10)
    expect(nodeById(container, 'c-leaf')).toHaveAttribute('data-depth', '9')
  })

  it('stops the cumulative offset growing past MAX_INDENT_DEPTH', () => {
    const { container } = render(<CommentThread nodes={[chain(10)]} />)
    const at = (d: number) => nodeById(container, d === 10 ? 'c-leaf' : `c-${d}`)
    const cap = MAX_INDENT_DEPTH * 16
    expect(cumulativePx(at(MAX_INDENT_DEPTH))).toBe(cap)
    expect(cumulativePx(at(MAX_INDENT_DEPTH + 1))).toBe(cap)
    expect(cumulativePx(at(10))).toBe(cap)
    expect(cumulativePx(at(3))).toBe(3 * 16)
  })

  it('marks capped nodes and keeps the true depth visible', () => {
    const { container } = render(<CommentThread nodes={[chain(8)]} />)
    const leaf = nodeById(container, 'c-leaf')
    expect(leaf).toHaveAttribute('data-depth', '8')
    expect(leaf).toHaveAttribute('data-capped', 'true')
    expect(leaf).toHaveAttribute('data-indent-px', String(MAX_INDENT_DEPTH * 16))
    expect(leaf).toHaveTextContent('depth 8')
    expect(nodeById(container, 'c-1')).not.toHaveAttribute('data-capped')
  })

  it('keeps sibling branches at their own cumulative offsets', () => {
    const tree = node('root', 0, [node('a', 1, [node('a1', 2)]), node('b', 1)])
    const { container } = render(<CommentThread nodes={[tree]} />)
    expect(cumulativePx(nodeById(container, 'a1'))).toBe(32)
    expect(cumulativePx(nodeById(container, 'b'))).toBe(16)
  })

  it('shows an empty state for no comments', () => {
    render(<CommentThread nodes={[]} />)
    expect(screen.getByText('No comments yet.')).toBeInTheDocument()
  })
})

describe('CommentThread badges and body', () => {
  it('renders OP, owner, resolved, trust, sensitivity, external state and source_ref', () => {
    const n = node(
      'c1',
      0,
      [],
      {
        resolved: true,
        visibility: 'public',
        external_state: 'posted',
        trust: 'high',
        sensitivity: 'internal',
        source_ref: 'gh#42',
        to: ['bob'],
      },
      { IsAuthor: true, IsOwner: true },
    )
    render(<CommentThread nodes={[n]} external />)
    expect(screen.getByText('resolved')).toBeInTheDocument()
    expect(screen.getByText('OP')).toBeInTheDocument()
    expect(screen.getByText('owner')).toBeInTheDocument()
    expect(screen.getByText('trust high')).toBeInTheDocument()
    expect(screen.getByText('sensitivity internal')).toBeInTheDocument()
    expect(screen.getByText('GitHub posted')).toBeInTheDocument()
    expect(screen.getByText('gh#42')).toBeInTheDocument()
    expect(screen.getByText('public')).toBeInTheDocument()
  })

  it('renders comment bodies through MarkdownView with project cards', () => {
    const n = node('c1', 0, [], { body: 'ping @alpha' })
    const projects = {
      alpha: {
        slug: 'alpha',
        display_name: 'Alpha',
        type: 'Concourse',
        open_count: 1,
        total_count: 2,
        board_url: '/?project=alpha',
      },
    }
    render(<CommentThread nodes={[n]} projects={projects} />)
    fireEvent.focus(screen.getByRole('link', { name: '@alpha' }))
    expect(screen.getByRole('tooltip')).toHaveTextContent('Alpha')
  })
})

describe('CommentThread inline outbox controls', () => {
  const pending = node('c9', 0, [], {
    visibility: 'public',
    external_state: 'pending_approval',
    body: 'draft reply',
  })
  let fetchMock: ReturnType<typeof vi.fn>

  beforeEach(() => {
    fetchMock = vi.fn(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('shows no outbox controls without an outbox target or for non-pending comments', () => {
    const { rerender } = render(<CommentThread nodes={[pending]} />)
    expect(screen.queryByRole('button', { name: 'Approve & Post' })).toBeNull()
    rerender(
      <CommentThread
        nodes={[node('c2', 0, [], { visibility: 'internal', external_state: 'pending_approval' })]}
        outbox={{ ticketId: 'T-1' }}
      />,
    )
    expect(screen.queryByRole('button', { name: 'Approve & Post' })).toBeNull()
  })

  it('approves, edits-and-posts, and rejects through the JSON outbox routes when writable', async () => {
    const onChanged = vi.fn()
    const { container } = render(
      <CommentThread nodes={[pending]} outbox={{ ticketId: 'T-1', onChanged }} />,
    )
    expect(screen.queryByText(/Read-only mode/)).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Approve & Post' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1))
    expect(fetchMock.mock.calls[0][0]).toBe('/v1/ui/outbox/T-1/c9/approve')
    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect(init.method).toBe('POST')
    expect((init.headers as Record<string, string>).Accept).toBe('application/json')
    expect(String(init.body)).toBe('')

    const textarea = container.querySelector('.outbox-edit-textarea') as HTMLTextAreaElement
    fireEvent.change(textarea, { target: { value: 'edited reply' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save & Post to GitHub' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(2))
    expect(String(fetchMock.mock.calls[1][1].body)).toBe('body=edited+reply')

    fireEvent.click(screen.getByRole('button', { name: 'Reject / Convert to Internal' }))
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(3))
    expect(fetchMock.mock.calls[2][0]).toBe('/v1/ui/outbox/T-1/c9/reject')
  })

  it('reports a failed action inline without calling onChanged', async () => {
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ code: 'conflict', error: 'outbox changed' }), { status: 409 }),
    )
    const onChanged = vi.fn()
    render(<CommentThread nodes={[pending]} outbox={{ ticketId: 'T-1', onChanged }} />)
    fireEvent.click(screen.getByRole('button', { name: 'Approve & Post' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('outbox changed')
    expect(onChanged).not.toHaveBeenCalled()
  })

  it('disables every action and shows the copyable serve notice when ReadOnly', () => {
    const { container } = render(
      <CommentThread nodes={[pending]} outbox={{ ticketId: 'T-1', readOnly: true }} />,
    )
    expect(screen.getByRole('status')).toHaveTextContent('Read-only mode')
    expect(screen.getByRole('button', { name: 'Copy' })).toBeInTheDocument()
    expect(container.querySelector('.outbox-readonly-notice .ds-cmd code')).toHaveTextContent(
      'flapboard serve',
    )
    expect(screen.getByRole('button', { name: 'Approve & Post' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Reject / Convert to Internal' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save & Post to GitHub' })).toBeDisabled()
    expect(container.querySelector('.outbox-edit-textarea')).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Approve & Post' }))
    expect(fetchMock).not.toHaveBeenCalled()
  })
})

describe('CommentThread anchors and resolution', () => {
  it('renders #comment-<cid> and #<cid> anchors and resolved_by', () => {
    const { container } = render(
      <CommentThread nodes={[node('c9', 0, [], { resolved: true, resolved_by: 'bob' })]} />,
    )
    const li = container.querySelector('#comment-c9') as HTMLElement
    expect(li).not.toBeNull()
    const anchor = li.querySelector('a.comment-id') as HTMLAnchorElement
    expect(anchor).toHaveAttribute('href', '#comment-c9')
    expect(anchor).toHaveAttribute('id', 'c9')
    expect(anchor).toHaveTextContent('c9')
    expect(li).toHaveTextContent('resolved by bob')
  })
})

describe('CommentThread relative timestamps', () => {
  it('renders each comment time as rel-time with an exact UTC hover label', () => {
    render(
      <CommentThread
        nodes={[node('c1', 0, [], { created_at: '2026-12-18T09:15:30Z' })]}
        external={false}
      />,
    )
    const time = screen.getByTitle('2026-12-18 09:15 UTC')
    expect(time.tagName).toBe('TIME')
    expect(time).toHaveClass('rel-time')
    expect(time).toHaveAttribute('dateTime', '2026-12-18T09:15:30.000Z')
    expect(time.textContent).not.toContain('2026-12-18T')
  })

  it('renders comment authors as actor links for directory-known projects', () => {
    const projects: ProjectDirectory = {
      tillr: {
        slug: 'tillr',
        display_name: 'Tillr',
        type: 'Concourse',
        board_url: '/?project=tillr',
        open_count: 0,
        total_count: 0,
        topics: [],
      },
    }
    const { container } = render(
      <CommentThread
        nodes={[
          node('c1', 0, [], { author: 'project:tillr/agent' }),
          node('c2', 0, [], { author: 'human:matt' }),
        ]}
        projects={projects}
      />,
    )
    const authors = container.querySelectorAll('.comment-author')
    expect(authors[0].tagName).toBe('A')
    expect(authors[0]).toHaveAttribute('data-actor', 'project:tillr/agent')
    expect(authors[0]).toHaveClass('comment-author', 'project-ref')
    expect(authors[1].tagName).toBe('SPAN')
    expect(authors[1]).toHaveAttribute('title', 'human:matt')
  })

  it('keeps rendering without a projects prop', () => {
    const { container } = render(<CommentThread nodes={[node('c1', 0)]} />)
    expect(container.querySelector('.comment-author')).toHaveTextContent('alice')
  })
})

describe('CommentThread header split (§10.2)', () => {
  it('separates left-aligned metadata from a right-aligned timestamp', () => {
    const { container } = render(
      <CommentThread
        nodes={[node('c1', 0, [], { author: 'alice', created_at: '2026-12-18T00:00:00Z' })]}
      />,
    )
    const head = container.querySelector('.comment-head') as HTMLElement
    const meta = head.querySelector('.comment-meta') as HTMLElement
    const time = head.querySelector('.comment-time') as HTMLElement
    expect(meta).toContainElement(head.querySelector('.comment-id') as HTMLElement)
    expect(meta).not.toContainElement(time)
    expect(time).toBeInTheDocument()
  })

  it('distinguishes internal and public comments on GitHub-linked tickets', () => {
    const { container } = render(
      <CommentThread
        external
        nodes={[
          node('c1', 0, [], { visibility: 'internal' }),
          node('c2', 0, [], { visibility: 'public' }),
        ]}
      />,
    )
    const internal = container.querySelector('#c1')?.closest('.comment')
    const pub = container.querySelector('#c2')?.closest('.comment')
    expect(internal).toHaveAttribute('data-visibility', 'internal')
    expect(pub).toHaveAttribute('data-visibility', 'public')
    expect(within(internal as HTMLElement).getByText('internal')).toBeInTheDocument()
    expect(within(pub as HTMLElement).getByText('public')).toBeInTheDocument()
  })
})
