import { HonestValue } from '../design-system'

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
const SECOND = 1000
const MINUTE = 60 * SECOND
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

/** parseTime returns the epoch milliseconds for a timestamp, or null when it is missing or invalid. */
function parseTime(value: string | null | undefined): number | null {
  if (!value) return null
  const ms = Date.parse(value)
  return Number.isNaN(ms) ? null : ms
}

const pad2 = (n: number) => String(n).padStart(2, '0')

/**
 * formatExactUTC mirrors Go's fmtTime: `YYYY-MM-DD HH:MM UTC`. Missing or invalid input yields ''.
 */
export function formatExactUTC(value: string | null | undefined): string {
  const ms = parseTime(value)
  if (ms === null) return ''
  const d = new Date(ms)
  return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}-${pad2(d.getUTCDate())} ${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())} UTC`
}

/**
 * formatRelativeTime mirrors Go's formatRelativeTime: `just now`, `Xs ago`, `Xm ago`, `Xh ago`,
 * `Xd ago`, then UTC `Mon D` from 14 days on. Future skew clamps to `just now`. Missing or invalid
 * input yields ''. `now` is injectable for tests.
 */
export function formatRelativeTime(
  value: string | null | undefined,
  now: number = Date.now(),
): string {
  const ms = parseTime(value)
  if (ms === null) return ''
  const d = Math.max(0, now - ms)
  if (d < 10 * SECOND) return 'just now'
  if (d < MINUTE) return `${Math.floor(d / SECOND)}s ago`
  if (d < HOUR) return `${Math.floor(d / MINUTE)}m ago`
  if (d < DAY) return `${Math.floor(d / HOUR)}h ago`
  if (d < 14 * DAY) return `${Math.floor(d / DAY)}d ago`
  const date = new Date(ms)
  return `${MONTHS[date.getUTCMonth()]} ${date.getUTCDate()}`
}

/**
 * RelativeTime renders a timestamp as human-readable relative time with the exact UTC time as the
 * hover label, mirroring the Go ticket view's `<time class="rel-time">`. Missing or invalid input
 * renders the honest `no data` marker instead of `Invalid Date` or `NaN`.
 */
export function RelativeTime({ value }: { value: string | null | undefined }) {
  const ms = parseTime(value)
  if (ms === null) return <HonestValue value={null} />
  const iso = new Date(ms).toISOString()
  return (
    <time className="rel-time" dateTime={iso} title={formatExactUTC(value)}>
      {formatRelativeTime(value)}
    </time>
  )
}
