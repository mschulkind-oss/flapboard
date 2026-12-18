import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { AppShell } from './AppShell'
import { THEME_STORAGE_KEY, filterNavLines } from './AppShell'
import { CmdCopy, HonestValue, BarInline, ReplyPill } from './Primitives'
import { DenseTable, type DenseColumn } from './DenseTable'
import { StateCluster } from './StateCluster'

describe('HonestValue', () => {
  it('renders "no data" for unknown values, never 0 or a dash', () => {
    render(<HonestValue value={null} />)
    const el = screen.getByText('no data')
    expect(el).toHaveAttribute('data-honest', 'no-data')
    expect(screen.queryByText('0')).toBeNull()
  })

  it('renders "—" for inapplicable fields even when a value is absent', () => {
    render(<HonestValue value={undefined} inapplicable />)
    expect(screen.getByText('—')).toHaveAttribute('data-honest', 'inapplicable')
    expect(screen.queryByText('no data')).toBeNull()
  })

  it('renders a real zero as "0"', () => {
    render(<HonestValue value={0} />)
    expect(screen.getByText('0')).toHaveAttribute('data-honest', 'value')
    expect(screen.queryByText('no data')).toBeNull()
  })

  it('treats an empty string as unknown, not as a value', () => {
    render(<HonestValue value="" />)
    expect(screen.getByText('no data')).toBeInTheDocument()
  })
})

describe('ReplyPill and BarInline honest absence', () => {
  it('ReplyPill shows "no data" for unknown counts and "0 replies" for zero', () => {
    const { rerender } = render(<ReplyPill count={null} />)
    expect(screen.getByText('no data')).toBeInTheDocument()
    rerender(<ReplyPill count={0} />)
    expect(screen.getByText('0 replies')).toBeInTheDocument()
  })

  it('BarInline renders no meter when the value is unknown', () => {
    render(<BarInline value={null} max={10} label="x" />)
    expect(screen.queryByRole('meter')).toBeNull()
    expect(screen.getByText('no data')).toBeInTheDocument()
  })

  it('BarInline zero renders an empty meter labelled 0', () => {
    render(<BarInline value={0} max={10} label="z" />)
    const meter = screen.getByRole('meter', { name: 'z' })
    expect(meter).toHaveAttribute('aria-valuenow', '0')
    expect(meter.querySelector('.ds-bar-fill')).toHaveStyle({ width: '0%' })
  })
})

describe('StateCluster', () => {
  it('shows counts honestly: unknown → "no data", zero → "0"', () => {
    render(
      <StateCluster
        states={[
          { state: 'open', count: 4 },
          { state: 'blocked', count: 0 },
          { state: 'queued', count: null },
        ]}
      />,
    )
    const open = screen.getByText('open').closest('[role=listitem]') as HTMLElement
    expect(within(open).getByText('4')).toBeInTheDocument()
    const blocked = screen.getByText('blocked').closest('[role=listitem]') as HTMLElement
    expect(within(blocked).getByText('0')).toBeInTheDocument()
    const queued = screen.getByText('queued').closest('[role=listitem]') as HTMLElement
    expect(within(queued).getByText('no data')).toBeInTheDocument()
  })
})

describe('DenseTable', () => {
  interface Row {
    id: string
    note: string | null
  }
  const columns: DenseColumn<Row>[] = [
    { key: 'id', header: 'ID', width: 120, render: (r) => r.id },
    { key: 'note', header: 'Note', width: 240, render: (r) => <HonestValue value={r.note} /> },
  ]
  const rows: Row[] = [
    { id: 'FB-1', note: 'hello' },
    { id: 'FB-2', note: null },
  ]

  it('emits an explicit px width for every column via colgroup under fixed layout', () => {
    const { container } = render(
      <DenseTable columns={columns} rows={rows} rowKey={(r) => r.id} caption="Rows" />,
    )
    const table = container.querySelector('table') as HTMLTableElement
    expect(table.style.tableLayout).toBe('fixed')
    const cols = Array.from(container.querySelectorAll('colgroup col')) as HTMLTableColElement[]
    expect(cols.map((c) => c.style.width)).toEqual(['120px', '240px'])
    expect(table.style.width).toBe('360px')
  })

  it('renders honest absence inside cells', () => {
    render(<DenseTable columns={columns} rows={rows} rowKey={(r) => r.id} caption="Rows" />)
    expect(screen.getByText('hello')).toBeInTheDocument()
    expect(screen.getByText('no data')).toBeInTheDocument()
  })

  it('exposes a header per column and a row per record', () => {
    render(<DenseTable columns={columns} rows={rows} rowKey={(r) => r.id} caption="Rows" />)
    expect(screen.getAllByRole('columnheader')).toHaveLength(2)
    expect(screen.getAllByRole('row')).toHaveLength(3)
  })
})

describe('CmdCopy clipboard behaviour', () => {
  let writeText: ReturnType<typeof vi.fn>

  beforeEach(() => {
    writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('copies the exact command text and reports Copied', async () => {
    render(<CmdCopy command="flapboard auth browser" />)
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
    })
    expect(writeText).toHaveBeenCalledWith('flapboard auth browser')
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
  })

  it('reports Copy failed when the clipboard rejects', async () => {
    writeText.mockRejectedValueOnce(new Error('denied'))
    render(<CmdCopy command="flapboard doctor" />)
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy' }))
    })
    expect(screen.getByRole('button', { name: 'Copy failed' })).toBeInTheDocument()
  })
})

describe('AppShell', () => {
  const lines = [
    { label: 'Concourse board', href: '/' },
    { label: 'Sidings', href: '/sidings' },
    { label: 'Surveys', href: '/surveys' },
  ]

  beforeEach(() => {
    window.localStorage.clear()
    document.documentElement.removeAttribute('data-theme')
  })

  it('filterNavLines keeps lines containing the query, case-insensitively', () => {
    expect(filterNavLines(lines, 'SID').map((l) => l.label)).toEqual(['Sidings'])
    expect(filterNavLines(lines, '  ')).toHaveLength(3)
    expect(filterNavLines(lines, 'nothing')).toEqual([])
  })

  it('filters sidebar lines as the operator types', () => {
    render(
      <AppShell lines={lines}>
        <p>body</p>
      </AppShell>,
    )
    fireEvent.change(screen.getByLabelText('Filter lines'), { target: { value: 'surv' } })
    expect(screen.getByRole('link', { name: 'Surveys' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Sidings' })).toBeNull()
  })

  it('defaults to dark and persists the toggled theme on the shell only', () => {
    const { container } = render(
      <AppShell lines={lines}>
        <p>body</p>
      </AppShell>,
    )
    const shell = container.querySelector('.ds-shell') as HTMLElement
    expect(shell.getAttribute('data-theme')).toBe('dark')
    fireEvent.click(screen.getByRole('button', { name: 'Light theme' }))
    expect(shell.getAttribute('data-theme')).toBe('light')
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('light')
    // The shell must never write the document root (would leak into other stories/pages).
    expect(document.documentElement.getAttribute('data-theme')).toBeNull()
  })

  it('restores a persisted light theme on mount', () => {
    window.localStorage.setItem(THEME_STORAGE_KEY, 'light')
    const { container } = render(
      <AppShell lines={lines}>
        <p>body</p>
      </AppShell>,
    )
    expect(screen.getByRole('button', { name: 'Dark theme' })).toBeInTheDocument()
    expect((container.querySelector('.ds-shell') as HTMLElement).getAttribute('data-theme')).toBe(
      'light',
    )
  })

  it('follows an explicit initialTheme (Storybook toolbar) when it changes', () => {
    const { container, rerender } = render(
      <AppShell lines={lines} initialTheme="dark">
        <p>body</p>
      </AppShell>,
    )
    const shell = () => container.querySelector('.ds-shell') as HTMLElement
    expect(shell().getAttribute('data-theme')).toBe('dark')
    rerender(
      <AppShell lines={lines} initialTheme="light">
        <p>body</p>
      </AppShell>,
    )
    expect(shell().getAttribute('data-theme')).toBe('light')
  })
})
