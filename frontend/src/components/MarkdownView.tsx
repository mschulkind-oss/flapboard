import { Fragment, useId, useState, type ReactNode } from 'react'
import './MarkdownView.css'
import { safeExternalHref, safeLinkHref } from '../api/safeUrl'

/**
 * MarkdownView renders a ticket or comment body as React elements. It never uses
 * dangerouslySetInnerHTML: every text run is a React text node, and only http(s) links
 * become anchors. Supported syntax: ATX headings, fenced code, bullet and ordered lists,
 * GFM task lists, blockquotes, GFM pipe tables, paragraphs, inline code, bold, emphasis,
 * links, and `@project` mentions that open project hover cards.
 */

/** ProjectInfo mirrors web.ProjectInfo JSON (snake_case, lower-cased slug key). */
export interface ProjectInfo {
  slug: string
  display_name: string
  type: string
  description?: string
  repo?: string
  topics?: string[]
  open_count: number
  total_count: number
  board_url: string
}

/** ProjectDirectory maps lower-cased project slugs to optional board metadata. */
export type ProjectDirectory = Record<string, ProjectInfo>

const MENTION_RE = /(^|[\s(])@([A-Za-z0-9][A-Za-z0-9_-]*)/g
const TOKEN_RE =
  /`([^`\n]+)`|\*\*([^*\n]+)\*\*|\*([^*\s][^*\n]*?)\*|\[([^\]\n]+)\]\((https?:\/\/[^)\s]+)\)/g
const BULLET_RE = /^\s*[-*]\s+/
const TASK_RE = /^\s*[-*]\s+\[([ xX])\][ \t]+(.*)$/
const ORDERED_RE = /^\s*\d+\.\s+/
const QUOTE_RE = /^>\s?/
const HEADING_RE = /^(#{1,6})\s+(.*)$/
const SEPARATOR_RE = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/

type Align = 'left' | 'center' | 'right' | null

interface ListItem {
  text: string
  task?: boolean
  checked?: boolean
}

type Block =
  | { kind: 'code'; text: string }
  | { kind: 'heading'; level: number; text: string }
  | { kind: 'ul' | 'ol'; items: ListItem[] }
  | { kind: 'quote'; items: string[] }
  | { kind: 'table'; header: string[]; align: Align[]; rows: string[][] }
  | { kind: 'p'; text: string }

function lookupProject(projects: ProjectDirectory | undefined, slug: string) {
  if (!projects) return undefined
  const key = slug.toLowerCase()
  return Object.prototype.hasOwnProperty.call(projects, key) ? projects[key] : undefined
}

/** MentionLink is an `@project` reference with a hover/focus card. Escape dismisses the card. */
export function MentionLink({ slug, projects }: { slug: string; projects?: ProjectDirectory }) {
  const [open, setOpen] = useState(false)
  const cardId = useId()
  const info = lookupProject(projects, slug)
  return (
    <span
      className="mention"
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
      onFocus={() => setOpen(true)}
      onBlur={() => setOpen(false)}
      onKeyDown={(e) => {
        if (e.key === 'Escape') setOpen(false)
      }}
    >
      <a
        className="mention-link project-ref"
        href={safeLinkHref(info?.board_url, `/?project=${encodeURIComponent(slug)}`)}
        data-project-slug={slug}
        aria-describedby={open ? cardId : undefined}
      >
        @{slug}
      </a>
      {open && (
        <span id={cardId} role="tooltip" className="mention-card" data-testid="mention-card">
          {info ? (
            <>
              <strong>{info.display_name}</strong>
              <span className="mention-card-meta">
                {` ${info.type} · ${info.open_count} open of ${info.total_count}`}
              </span>
              {info.description && <span className="mention-card-desc">{info.description}</span>}
              {info.repo && <span className="mention-card-repo">{info.repo}</span>}
            </>
          ) : (
            <>
              <strong>{slug}</strong>
              <span className="mention-card-meta"> no project metadata</span>
            </>
          )}
        </span>
      )}
    </span>
  )
}

function renderText(text: string, projects: ProjectDirectory | undefined, keyPrefix: string) {
  const out: ReactNode[] = []
  const re = new RegExp(MENTION_RE.source, 'g')
  let last = 0
  let m: RegExpExecArray | null
  while ((m = re.exec(text)) !== null) {
    const start = m.index + m[1].length
    if (start > last) out.push(text.slice(last, start))
    out.push(<MentionLink key={`${keyPrefix}-m${start}`} slug={m[2]} projects={projects} />)
    last = start + 1 + m[2].length
  }
  if (last < text.length) out.push(text.slice(last))
  return out
}

function renderInline(
  text: string,
  projects: ProjectDirectory | undefined,
  keyPrefix: string,
): ReactNode[] {
  const out: ReactNode[] = []
  const re = new RegExp(TOKEN_RE.source, 'g')
  let last = 0
  let n = 0
  let m: RegExpExecArray | null
  while ((m = re.exec(text)) !== null) {
    if (m.index > last) {
      out.push(...renderText(text.slice(last, m.index), projects, `${keyPrefix}-t${n}`))
    }
    const key = `${keyPrefix}-i${n++}`
    if (m[1] !== undefined) {
      out.push(<code key={key}>{m[1]}</code>)
    } else if (m[2] !== undefined) {
      out.push(<strong key={key}>{renderInline(m[2], projects, key)}</strong>)
    } else if (m[3] !== undefined) {
      out.push(<em key={key}>{renderInline(m[3], projects, key)}</em>)
    } else if (m[4] !== undefined && m[5] !== undefined) {
      out.push(
        <a key={key} href={safeExternalHref(m[5])} rel="noopener noreferrer">
          {renderText(m[4], projects, key)}
        </a>,
      )
    }
    last = re.lastIndex
  }
  if (last < text.length) {
    out.push(...renderText(text.slice(last), projects, `${keyPrefix}-t${n}`))
  }
  return out
}

function splitRow(line: string): string[] {
  let s = line.trim()
  if (s.startsWith('|')) s = s.slice(1)
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1)
  return s.split(/(?<!\\)\|/).map((cell) => cell.trim().replace(/\\\|/g, '|'))
}

function alignOf(cell: string): Align {
  const left = cell.startsWith(':')
  const right = cell.endsWith(':')
  if (left && right) return 'center'
  if (right) return 'right'
  if (left) return 'left'
  return null
}

function isTableStart(lines: string[], i: number): boolean {
  if (i + 1 >= lines.length) return false
  const header = lines[i]
  const sep = lines[i + 1]
  if (!header.includes('|') || !sep.includes('|') || !SEPARATOR_RE.test(sep)) return false
  return splitRow(header).length === splitRow(sep).length
}

function isBlockStart(lines: string[], i: number): boolean {
  const line = lines[i]
  return (
    line.trim() === '' ||
    line.trimStart().startsWith('```') ||
    HEADING_RE.test(line) ||
    BULLET_RE.test(line) ||
    ORDERED_RE.test(line) ||
    QUOTE_RE.test(line) ||
    isTableStart(lines, i)
  )
}

function parseBlocks(src: string): Block[] {
  const lines = src.replace(/\r\n?/g, '\n').split('\n')
  const blocks: Block[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i]
    if (line.trim() === '') {
      i++
      continue
    }
    if (line.trimStart().startsWith('```')) {
      const buf: string[] = []
      i++
      while (i < lines.length && !lines[i].trimStart().startsWith('```')) {
        buf.push(lines[i])
        i++
      }
      i++ // closing fence (or EOF)
      blocks.push({ kind: 'code', text: buf.join('\n') })
      continue
    }
    const h = HEADING_RE.exec(line)
    if (h) {
      blocks.push({ kind: 'heading', level: h[1].length, text: h[2] })
      i++
      continue
    }
    if (isTableStart(lines, i)) {
      const header = splitRow(lines[i])
      const align = splitRow(lines[i + 1]).map(alignOf)
      i += 2
      const rows: string[][] = []
      while (i < lines.length && lines[i].trim() !== '' && lines[i].includes('|')) {
        const cells = splitRow(lines[i])
        rows.push(header.map((_, c) => cells[c] ?? ''))
        i++
      }
      blocks.push({ kind: 'table', header, align, rows })
      continue
    }
    if (BULLET_RE.test(line)) {
      const items: ListItem[] = []
      while (i < lines.length && BULLET_RE.test(lines[i])) {
        const t = TASK_RE.exec(lines[i])
        if (t) items.push({ text: t[2], task: true, checked: t[1] !== ' ' })
        else items.push({ text: lines[i].replace(BULLET_RE, '') })
        i++
      }
      blocks.push({ kind: 'ul', items })
      continue
    }
    if (ORDERED_RE.test(line)) {
      const items: ListItem[] = []
      while (i < lines.length && ORDERED_RE.test(lines[i])) {
        items.push({ text: lines[i].replace(ORDERED_RE, '') })
        i++
      }
      blocks.push({ kind: 'ol', items })
      continue
    }
    if (QUOTE_RE.test(line)) {
      const items: string[] = []
      while (i < lines.length && QUOTE_RE.test(lines[i])) {
        items.push(lines[i].replace(QUOTE_RE, ''))
        i++
      }
      blocks.push({ kind: 'quote', items })
      continue
    }
    const buf: string[] = []
    while (i < lines.length && !isBlockStart(lines, i)) {
      buf.push(lines[i])
      i++
    }
    if (buf.length === 0) {
      // Defensive: a line that opens no block still advances so parsing terminates.
      buf.push(lines[i])
      i++
    }
    blocks.push({ kind: 'p', text: buf.join('\n') })
  }
  return blocks
}

/** MarkdownView renders Markdown source safely. Empty source renders nothing. */
export function MarkdownView({
  source,
  className,
  projects,
}: {
  source: string
  className?: string
  projects?: ProjectDirectory
}) {
  if (!source || source.trim() === '') return null
  const blocks = parseBlocks(source)
  return (
    <div className={`markdown-view ${className ?? ''}`.trim()} data-testid="markdown-view">
      {blocks.map((b, idx) => {
        const key = `b${idx}`
        switch (b.kind) {
          case 'code':
            return (
              <pre key={key} className="markdown-code">
                <code>{b.text}</code>
              </pre>
            )
          case 'heading': {
            const Tag = `h${Math.min(b.level + 2, 6)}` as 'h3' | 'h4' | 'h5' | 'h6'
            return <Tag key={key}>{renderInline(b.text, projects, key)}</Tag>
          }
          case 'ul':
            return (
              <ul key={key} className={b.items.some((it) => it.task) ? 'task-list' : undefined}>
                {b.items.map((it, j) => (
                  <li key={`${key}-${j}`} data-task={it.task ? 'true' : undefined}>
                    {it.task && (
                      <input
                        type="checkbox"
                        disabled
                        checked={it.checked}
                        aria-label={it.checked ? 'Completed task' : 'Open task'}
                        className="task-checkbox"
                      />
                    )}
                    {renderInline(it.text, projects, `${key}-${j}`)}
                  </li>
                ))}
              </ul>
            )
          case 'ol':
            return (
              <ol key={key}>
                {b.items.map((it, j) => (
                  <li key={`${key}-${j}`}>{renderInline(it.text, projects, `${key}-${j}`)}</li>
                ))}
              </ol>
            )
          case 'quote':
            return (
              <blockquote key={key}>
                {b.items.map((it, j) => (
                  <Fragment key={`${key}-${j}`}>
                    {j > 0 && <br />}
                    {renderInline(it, projects, `${key}-${j}`)}
                  </Fragment>
                ))}
              </blockquote>
            )
          case 'table':
            return (
              <div key={key} className="markdown-table-wrap">
                <table className="markdown-table">
                  <thead>
                    <tr>
                      {b.header.map((cell, c) => (
                        <th key={`${key}-h${c}`} scope="col" data-align={b.align[c] ?? undefined}>
                          {renderInline(cell, projects, `${key}-h${c}`)}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {b.rows.map((row, r) => (
                      <tr key={`${key}-r${r}`}>
                        {row.map((cell, c) => (
                          <td key={`${key}-r${r}c${c}`} data-align={b.align[c] ?? undefined}>
                            {renderInline(cell, projects, `${key}-r${r}c${c}`)}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )
          case 'p':
            return <p key={key}>{renderInline(b.text, projects, key)}</p>
        }
      })}
    </div>
  )
}
