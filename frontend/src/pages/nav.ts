import type { NavLine } from '../design-system'

/** Operator navigation shared by every Web UI page shell (verbatim b5846ed^). */
export const NAV_LINES: NavLine[] = [
  { label: 'All Lines', href: '/' },
  { label: 'Surveys', href: '/surveys' },
  { label: 'Roadmap & Docs', href: '/roadmap' },
  { label: 'Outbox', href: '/outbox' },
  { label: 'Sidings', href: '/sidings' },
]
