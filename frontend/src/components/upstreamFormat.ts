/** Pure formatting helpers for the upstream filing and PR panels (no React). */

const REPO_SHAPE = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/

/**
 * normalizeGitHubRepo mirrors internal/sync/github.NormalizeGitHubRepo: it accepts owner/repo,
 * github.com/owner/repo, and https URLs on github.com, and returns "" for anything else.
 */
export function normalizeGitHubRepo(raw: string): string {
  let s = (raw || '').trim()
  const scheme = /^https?:\/\//i.test(s)
  if (scheme) s = s.replace(/^https?:\/\//i, '')
  if (/^github\.com\//i.test(s)) {
    s = s.slice('github.com/'.length)
  } else if (scheme || /^[^/]*\./.test(s)) {
    return ''
  }
  s = s
    .replace(/\/+$/, '')
    .replace(/\.git$/i, '')
    .replace(/\/+$/, '')
  return REPO_SHAPE.test(s) ? s : ''
}

/** prefilledIssueURL builds the browser "new issue" link for a valid owner/repo, or "" otherwise. */
export function prefilledIssueURL(repo: string, title: string, body: string): string {
  const canonical = normalizeGitHubRepo(repo)
  if (!canonical) return ''
  const params = new URLSearchParams()
  if (title) params.set('title', title)
  if (body) params.set('body', body)
  const query = params.toString()
  return `https://github.com/${canonical}/issues/new${query ? `?${query}` : ''}`
}

/**
 * composeUpstreamBody joins the base body with each selected comment, the same way the server's
 * fallback composer does, so toggling a comment never reorders or drops the base text.
 */
export function composeUpstreamBody(
  base: string,
  selected: { id: string; author: string; body: string }[],
): string {
  const parts: string[] = []
  if (base.trim() !== '') parts.push(base.trim())
  for (const c of selected) {
    const text = c.body.trim()
    if (text === '') continue
    const label = c.author ? `${c.id} · ${c.author}` : c.id
    parts.push(`Comment (${label}):\n${text}`)
  }
  return parts.join('\n\n---\n\n')
}

/** shortSHA mirrors the Go shortSHA helper: first 7 characters. */
export function shortSHA(sha: string | undefined): string {
  return sha ? sha.slice(0, 7) : ''
}
