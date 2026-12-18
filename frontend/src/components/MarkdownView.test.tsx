import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { MarkdownView, type ProjectDirectory } from './MarkdownView'

const projects: ProjectDirectory = {
  alpha: {
    slug: 'alpha',
    display_name: 'Alpha Board',
    type: 'Concourse',
    description: 'The alpha work',
    repo: 'github.com/example/alpha',
    open_count: 3,
    total_count: 7,
    board_url: '/?project=alpha',
  },
}

describe('MarkdownView block rendering', () => {
  it('renders empty source as nothing', () => {
    const { container } = render(<MarkdownView source="   " />)
    expect(container).toBeEmptyDOMElement()
  })

  it('renders headings, code blocks, lists, blockquotes and paragraphs', () => {
    const src = [
      '# Title',
      '',
      'Some text',
      '',
      '```',
      'let x = 1',
      '```',
      '',
      '- one',
      '- two',
      '',
      '1. first',
      '',
      '> quoted',
    ].join('\n')
    const { container } = render(<MarkdownView source={src} />)
    expect(container.querySelector('h3')).toHaveTextContent('Title')
    expect(container.querySelector('pre.markdown-code code')).toHaveTextContent('let x = 1')
    expect(container.querySelectorAll('ul > li')).toHaveLength(2)
    expect(container.querySelector('ol > li')).toHaveTextContent('first')
    expect(container.querySelector('blockquote')).toHaveTextContent('quoted')
    expect(screen.getByText('Some text').tagName).toBe('P')
  })

  it('renders inline code, bold, emphasis and only http(s) links', () => {
    const src = 'Use `code` and **bold** and *em*. See [docs](https://example.com/x).'
    const { container } = render(<MarkdownView source={src} />)
    expect(container.querySelector('code')).toHaveTextContent('code')
    expect(container.querySelector('strong')).toHaveTextContent('bold')
    expect(container.querySelector('em')).toHaveTextContent('em')
    const link = screen.getByRole('link', { name: 'docs' })
    expect(link).toHaveAttribute('href', 'https://example.com/x')
  })

  it('never turns script or javascript: links into live markup', () => {
    const src = '<script>alert(1)</script> and [bad](javascript:alert(1))'
    const { container } = render(<MarkdownView source={src} />)
    expect(container.querySelector('script')).toBeNull()
    expect(container.querySelector('a')).toBeNull()
    expect(container).toHaveTextContent('<script>alert(1)</script>')
    expect(container).toHaveTextContent('[bad](javascript:alert(1))')
  })
})

describe('MarkdownView GFM tables and task lists', () => {
  it('renders a GFM table with header cells and column alignment', () => {
    const src = [
      '| Name | Count | Note |',
      '| :--- | ---: | :---: |',
      '| a | 1 | ok |',
      '| b | 22 | `x` |',
    ].join('\n')
    render(<MarkdownView source={src} />)
    const table = screen.getByRole('table')
    const headers = screen.getAllByRole('columnheader')
    expect(headers.map((h) => h.textContent)).toEqual(['Name', 'Count', 'Note'])
    expect(headers[1]).toHaveAttribute('data-align', 'right')
    expect(headers[2]).toHaveAttribute('data-align', 'center')
    const rows = table.querySelectorAll('tbody tr')
    expect(rows).toHaveLength(2)
    expect(rows[1].querySelectorAll('td')[1]).toHaveTextContent('22')
    expect(rows[1].querySelector('td code')).toHaveTextContent('x')
  })

  it('keeps a non-table pipe line as a paragraph', () => {
    const { container } = render(<MarkdownView source={'a | b without separator'} />)
    expect(container.querySelector('table')).toBeNull()
    expect(container.querySelector('p')).toHaveTextContent('a | b without separator')
  })

  it('renders GFM task list items as disabled checkboxes reflecting state', () => {
    const src = ['- [x] shipped', '- [ ] pending item'].join('\n')
    const { container } = render(<MarkdownView source={src} />)
    expect(container.querySelector('ul')).toHaveClass('task-list')
    const boxes = screen.getAllByRole('checkbox') as HTMLInputElement[]
    expect(boxes).toHaveLength(2)
    expect(boxes[0].checked).toBe(true)
    expect(boxes[1].checked).toBe(false)
    expect(boxes.every((b) => b.disabled)).toBe(true)
    expect(container.querySelector('li')).toHaveTextContent('shipped')
  })
})

describe('MarkdownView @project mention cards', () => {
  it('shows the project card on hover with directory metadata and hides it on leave', () => {
    render(<MarkdownView source="Ask @alpha about it" projects={projects} />)
    const link = screen.getByRole('link', { name: '@alpha' })
    expect(link).toHaveAttribute('href', '/?project=alpha')
    expect(screen.queryByTestId('mention-card')).toBeNull()
    const trigger = link.parentElement as HTMLElement
    fireEvent.mouseEnter(trigger)
    const card = screen.getByTestId('mention-card')
    expect(card).toHaveTextContent('Alpha Board')
    expect(card).toHaveTextContent('3 open of 7')
    expect(card).toHaveTextContent('The alpha work')
    fireEvent.mouseLeave(trigger)
    expect(screen.queryByTestId('mention-card')).toBeNull()
  })

  it('opens the card on keyboard focus and dismisses it with Escape', () => {
    render(<MarkdownView source="See @alpha" projects={projects} />)
    const link = screen.getByRole('link', { name: '@alpha' })
    fireEvent.focus(link)
    expect(screen.getByRole('tooltip')).toHaveTextContent('Alpha Board')
    expect(link).toHaveAttribute('aria-describedby', screen.getByRole('tooltip').id)
    fireEvent.keyDown(link, { key: 'Escape' })
    expect(screen.queryByRole('tooltip')).toBeNull()
    expect(link).not.toHaveAttribute('aria-describedby')
  })

  it('shows an honest card for projects without directory metadata', () => {
    render(<MarkdownView source="Ping @unknown-team" projects={projects} />)
    fireEvent.focus(screen.getByRole('link', { name: '@unknown-team' }))
    expect(screen.getByRole('tooltip')).toHaveTextContent('no project metadata')
  })

  it('does not treat prototype names as project metadata', () => {
    render(<MarkdownView source="cc @constructor" projects={projects} />)
    fireEvent.focus(screen.getByRole('link', { name: '@constructor' }))
    expect(screen.getByRole('tooltip')).toHaveTextContent('no project metadata')
  })
})
