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

/**
 * safeLinkHref accepts a server-supplied link only when it is a same-document fragment (`#…`), a same-app
 * path (`/…`, not protocol-relative `//…`) or a validated http(s) URL; anything else falls back to `fallback`.
 */
export function safeLinkHref(raw: string | null | undefined, fallback: string): string {
  const trimmed = typeof raw === 'string' ? raw.trim() : ''
  if (trimmed.startsWith('#')) return trimmed
  if (trimmed.startsWith('/') && !trimmed.startsWith('//')) return trimmed
  return safeExternalHref(trimmed) ?? fallback
}
