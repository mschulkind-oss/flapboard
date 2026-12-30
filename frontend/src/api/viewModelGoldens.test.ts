import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import process from 'node:process'
import { describe, expect, it } from 'vitest'
import type { OutboxView } from '../pages/uiTypes'

// The Go suite (internal/web/view_golden_test.go) writes these fixtures from the same
// Renderer.WithViewSink path the server uses. Reading them here pins the TypeScript view types to
// the Go wire shape: a renamed or dropped field fails one side or the other.
const goldenDir = resolve(process.cwd(), '..', 'internal', 'web', 'testdata', 'view-models')

function golden<T = Record<string, unknown>>(name: string): T {
  return JSON.parse(readFileSync(resolve(goldenDir, `${name}.json`), 'utf8')) as T
}

describe('view-model goldens', () => {
  it('outbox golden carries every OutboxView key the page reads', () => {
    const view = golden<OutboxView>('outbox')
    for (const key of [
      'HumanAuthenticated',
      'ReadOnly',
      'TotalPending',
      'Items',
      'QuarantinedItems',
      'BuildApprovalItems',
      'SkipOutboxItems',
      'PolicyProposals',
      'BridgeOutboxItems',
      'PRActions',
    ] as const) {
      expect(view, key).toHaveProperty(key)
    }
  })

  it.each(['board', 'external', 'surveys', 'roadmap', 'feedback', 'ticket'])(
    '%s golden is a JSON object with a Sidebar',
    (name) => {
      const view = golden(name)
      expect(typeof view).toBe('object')
      expect(view).toHaveProperty('Sidebar')
    },
  )

  it('ticket golden carries the TicketPageData keys the ticket page reads', () => {
    const view = golden('ticket')
    for (const key of ['Sidebar', 'Ticket', 'DisplayID', 'BodyHTML', 'CommentTree', 'PRActions']) {
      expect(view, key).toHaveProperty(key)
    }
    expect(view.Ticket).toHaveProperty('id', 'TILLR-1')
  })
})
