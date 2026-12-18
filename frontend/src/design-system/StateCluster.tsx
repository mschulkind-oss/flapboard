import { HonestValue } from './Primitives'

export interface StateCount {
  state: string
  /** null = unknown (renders "no data"); 0 renders "0". */
  count: number | null | undefined
}

/** StateCluster: a row of lifecycle-state counts with honest absence. */
export function StateCluster({ states }: { states: StateCount[] }) {
  return (
    <div className="ds-state-cluster" role="list" aria-label="state counts">
      {states.map((s) => (
        <span className="ds-state" role="listitem" key={s.state}>
          <span>{s.state}</span>
          <HonestValue value={s.count} />
        </span>
      ))}
    </div>
  )
}
