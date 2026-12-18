import type { NavLine } from '../design-system'

/** Operator navigation shared by every Web UI page shell. */
export const NAV_LINES: NavLine[] = [
  { label: 'Concourse board', href: '/' },
  { label: 'Sidings', href: '/sidings' },
  { label: 'Surveys', href: '/surveys' },
  { label: 'Outbox', href: '/outbox' },
  { label: 'Roadmap', href: '/roadmap' },
  { label: 'Feedback', href: '/feedback' },
]
