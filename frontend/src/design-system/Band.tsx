import type { ReactNode } from 'react'

/** Band: a titled panel section used to group a page's concerns. */
export function Band({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="ds-band" aria-label={title}>
      <h2 className="ds-band-title">{title}</h2>
      <div className="ds-band-body">{children}</div>
    </section>
  )
}
