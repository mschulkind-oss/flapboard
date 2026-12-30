/**
 * Returns the URL unchanged when it is an absolute http or https URL, otherwise undefined.
 * Every external `<a href>` sink routes through this so javascript:, data:, and protocol-relative
 * values from the API never reach the DOM as live links.
 */
export function safeExternalHref(raw: string | null | undefined): string | undefined {
  if (typeof raw !== 'string') return undefined
  const trimmed = raw.trim()
  if (trimmed === '') return undefined
  try {
    const u = new URL(trimmed)
    if ((u.protocol === 'http:' || u.protocol === 'https:') && u.host !== '') return trimmed
  } catch {
    // not an absolute URL
  }
  return undefined
}
