/** SplitFlapTicker: fixed-width mechanical cells showing a text message. */
export function SplitFlapTicker({ text, cells = 16 }: { text: string; cells?: number }) {
  const padded = text.toUpperCase().slice(0, cells).padEnd(cells, ' ')
  return (
    <span className="ds-ticker" role="img" aria-label={text}>
      {Array.from(padded).map((ch, i) => (
        <span className="ds-ticker-cell" key={i} aria-hidden="true">
          {ch === ' ' ? '\u00a0' : ch}
        </span>
      ))}
    </span>
  )
}
