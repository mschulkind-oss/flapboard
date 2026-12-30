import type { ReactNode } from 'react'

export interface DenseColumn<T> {
  key: string
  header: string
  /** Explicit column width in px. Required: the table uses table-layout: fixed. */
  width: number
  render: (row: T) => ReactNode
}

/**
 * DenseTable: dense operator table. Every column carries an explicit px width
 * (emitted as a <colgroup>), and the table uses table-layout: fixed so long
 * content clips with an ellipsis instead of stretching the page.
 */
export interface DenseTableProps<T> {
  columns: DenseColumn<T>[]
  rows: T[]
  rowKey: (row: T) => string
  caption: string
  wrap?: boolean
}

export function DenseTable<T>({
  columns,
  rows,
  rowKey,
  caption,
  wrap = false,
}: DenseTableProps<T>) {
  const total = columns.reduce((sum, c) => sum + c.width, 0)
  return (
    <div style={{ width: '100%', maxWidth: '100%', minWidth: 0, overflowX: 'auto' }}>
      <table
        className="dense-table"
        data-wrap={wrap ? 'true' : 'false'}
        style={{ tableLayout: 'fixed', width: '100%', minWidth: `${total}px` }}
      >
        <caption style={{ textAlign: 'left', color: 'var(--muted)' }}>{caption}</caption>
        <colgroup>
          {columns.map((c) => (
            <col key={c.key} data-col={c.key} style={{ width: `${c.width}px` }} />
          ))}
        </colgroup>
        <thead>
          <tr>
            {columns.map((c) => (
              <th key={c.key} scope="col">
                {c.header}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={rowKey(row)}>
              {columns.map((c) => (
                <td key={c.key}>{c.render(row)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
