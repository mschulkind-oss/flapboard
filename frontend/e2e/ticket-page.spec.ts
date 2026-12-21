import { expect, test, type Page } from '@playwright/test'
import { linkedView, prActionsView } from '../src/pages/ticketFixtures'

// Delivery 3a placement gate (docs/design/web-ui-parity-recovery.md §10.2): at 1280×800 the
// dependency graph must sit inside the primary column and above the fold, ahead of the PR
// panels, body, and survey scorecard, and no viewport may overflow horizontally. Two inputs: the
// live seeded ticket, and a route-intercepted fixture with a long Markdown body, populated PR
// actions and metadata, and dependencies.

const THEMES = ['light', 'dark'] as const
const VIEWPORTS = [
  { width: 1280, height: 800 },
  { width: 1440, height: 900 },
  { width: 1920, height: 1080 },
  { width: 390, height: 844 },
] as const

const LONG_BODY = Array.from(
  { length: 12 },
  (_, i) =>
    `Paragraph ${i + 1}. ${'Lorem ipsum dolor sit amet, consectetur adipiscing elit. '.repeat(6)}`,
).join('\n\n')

const longView = {
  ...prActionsView,
  Ticket: { ...prActionsView.Ticket, body: LONG_BODY },
  DependsOnRefs: linkedView.DependsOnRefs,
  BlocksRefs: linkedView.BlocksRefs,
}

async function open(
  page: Page,
  theme: (typeof THEMES)[number],
  path: string,
  viewport: { width: number; height: number } = { width: 1280, height: 800 },
) {
  await page.setViewportSize(viewport)
  await page.addInitScript((t) => window.localStorage.setItem('flapboard-theme', t), theme)
  await page.goto(path)
  await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', theme)
}

async function expectNoHorizontalOverflow(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(0)
}

async function expectGraphPlacement(page: Page) {
  const graph = page.locator('[data-testid="dependency-graph"]')
  await expect(graph).toBeVisible()
  const geo = await graph.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const body = document.querySelector('.detail-body')
    const head = document.querySelector('.detail-head')
    const edge = el.querySelector('.dep-item')
    const edgeRect = edge ? edge.getBoundingClientRect() : null
    return {
      top: r.top,
      bottom: r.bottom,
      inMain: Boolean(el.closest('.ticket-main')),
      inInspector: Boolean(el.closest('.ticket-inspector')),
      afterHead: head
        ? Boolean(head.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING)
        : false,
      beforeBody: body
        ? Boolean(el.compareDocumentPosition(body) & Node.DOCUMENT_POSITION_FOLLOWING)
        : true,
      edgeCount: el.querySelectorAll('.dep-item').length,
      edgeTop: edgeRect ? edgeRect.top : null,
      edgeBottom: edgeRect ? edgeRect.bottom : null,
    }
  })
  expect(geo.inMain).toBe(true)
  expect(geo.inInspector).toBe(false)
  expect(geo.afterHead).toBe(true)
  expect(geo.beforeBody).toBe(true)
  expect(geo.top).toBeGreaterThanOrEqual(0)
  expect(geo.top).toBeLessThan(800)
  expect(geo.bottom).toBeLessThanOrEqual(800)
  // The primary dependency edges themselves must be on screen above the fold.
  expect(geo.edgeCount).toBeGreaterThan(0)
  expect(geo.edgeTop).not.toBeNull()
  expect(geo.edgeTop as number).toBeGreaterThanOrEqual(0)
  expect(geo.edgeBottom as number).toBeLessThanOrEqual(800)
}

async function stubLongView(page: Page) {
  await page.route('**/v1/ui/tickets/ACME-1', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(longView),
    }),
  )
}

for (const theme of THEMES) {
  test(`live seeded ticket places dependencies above the fold (${theme})`, async ({ page }) => {
    await open(page, theme, '/tickets/ACME-1')
    await expectGraphPlacement(page)
  })

  test(`long body and populated PR panels keep the graph above the fold (${theme})`, async ({
    page,
  }) => {
    await stubLongView(page)
    await open(page, theme, '/tickets/ACME-1')
    await expectGraphPlacement(page)
  })
}

for (const viewport of VIEWPORTS) {
  test(`no horizontal overflow at ${viewport.width}×${viewport.height} (live)`, async ({
    page,
  }) => {
    await open(page, 'dark', '/tickets/ACME-1', viewport)
    await expectNoHorizontalOverflow(page)
  })

  test(`no horizontal overflow at ${viewport.width}×${viewport.height} (long body)`, async ({
    page,
  }) => {
    await stubLongView(page)
    await open(page, 'dark', '/tickets/ACME-1', viewport)
    await expectNoHorizontalOverflow(page)
  })
}
