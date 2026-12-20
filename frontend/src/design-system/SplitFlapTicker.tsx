/** SplitFlapTicker: fixed-width mechanical cells showing a text message. */
export function SplitFlapTicker({ text, cells }: { text: string; cells?: number }) {
  const upper = text.toUpperCase()
  const padded = cells ? upper.slice(0, cells).padEnd(cells, ' ') : upper
  return (
    <span className="ds-ticker" role="img" aria-label={text}>
      {Array.from(padded).map((ch, i) => (
        <span
          className="ds-ticker-cell"
          data-space={ch === ' ' ? 'true' : undefined}
          key={i}
          aria-hidden="true"
        >
          {ch === ' ' ? '\u00a0' : ch}
        </span>
      ))}
    </span>
  )
}
