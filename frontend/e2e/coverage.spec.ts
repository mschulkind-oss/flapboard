import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'

// Coverage added for ar-8. Files under .e2e-store are created by webServer, so read them lazily
// inside tests; Playwright discovery (`--list`) must remain usable on a clean checkout.
const seedFile = (name: string) =>
  readFileSync(new URL(`../../.e2e-store/${name}`, import.meta.url), 'utf8').trim()

async function signIn(page: Page) {
  const response = await page.request.post('/v1/auth/human-code', {
    headers: { Authorization: `Bearer ${seedFile('human.token')}` },
  })
  expect(response.ok()).toBe(true)
  const { url } = (await response.json()) as { url: string }
  await page.goto(url)
  await expect(page.locator('.ds-shell')).toBeVisible()
}

type OutboxReply = { Ticket?: { id?: string }; Comment?: { id?: string } }
type OutboxView = { Items?: OutboxReply[] }
const pendingReplies = (view: OutboxView) =>
  (view.Items ?? []).filter(
    (item) =>
      (item.Ticket?.id === 'ORBIT-5' || item.Ticket?.id === 'HARBOR-4') &&
      item.Comment?.id === 'c1',
  )

test.describe('read-only coverage', () => {
  test('sidings route switches status tabs and lists the seeded siding', async ({ page }) => {
    await page.goto('/sidings')
    await expect(page.locator('main [aria-label="Sidings"]')).toBeVisible()
    await page
      .getByRole('group', { name: 'Status' })
      .getByRole('button', { name: /^All\b/ })
      .click()
    await expect(page).toHaveURL(/status=all/)
    await expect(
      page.getByRole('group', { name: 'Status' }).getByRole('button', { name: /^All\b/ }),
    ).toHaveAttribute('aria-pressed', 'true')
    await expect(page.locator('main')).toContainText('WAL checkpoint stalls')
  })

  test('surveys route switches status tabs and lists the seeded survey', async ({ page }) => {
    await page.goto('/surveys')
    await expect(page.locator('h1:has-text("Surveys")')).toBeVisible()
    await page
      .locator('nav[aria-label="Survey status"]')
      .getByRole('link', { name: /^Active\b/ })
      .click()
    await expect(page).toHaveURL(/status=active/)
    await expect(
      page.locator('nav[aria-label="Survey status"]').getByRole('link', { name: /^Active\b/ }),
    ).toHaveAttribute('aria-current', 'page')
    await expect(page.locator('main')).toContainText('Q4 webhook deprecation readiness')
  })

  test('survey scorecard renders its metrics table on the survey ticket', async ({ page }) => {
    await page.goto('/tickets/ACME-6')
    const scorecard = page.locator('section.survey-scorecard')
    await expect(scorecard).toBeVisible()
    await expect(scorecard.getByRole('heading', { name: 'Survey Scorecard' })).toBeVisible()
    await expect(scorecard.getByRole('table', { name: 'Survey metrics' })).toBeVisible()
  })

  test('Board Clear resets the Resolved status filter', async ({ page }) => {
    await page.goto('/')
    const filters = page.getByRole('search', { name: 'Board filters' })
    await expect(filters).toBeVisible()
    const status = page.getByRole('group', { name: 'Status' })
    await status.getByRole('button', { name: /^Resolved\b/ }).click()
    await expect(page).toHaveURL(/status=resolved/)
    await expect(status.getByRole('button', { name: /^Resolved\b/ })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
    await filters.getByRole('button', { name: 'Clear', exact: true }).click()
    await expect(page).not.toHaveURL(/status=/)
    await expect(status.getByRole('button', { name: /^Active\b/ })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
  })

  test('populated roadmap is rendered and the unpublished zero timestamp stays verbatim', async ({
    page,
    request,
  }) => {
    await page.goto('/roadmap')
    await expect(page.locator('h1:has-text("Roadmap")')).toBeVisible()
    await expect(page.locator('main')).toContainText('Signed webhook retries across redirects')

    const headers = { Authorization: `Bearer ${seedFile('token')}` }
    const published = await request.get('/v1/projects/acme-api/roadmap', { headers })
    const unpublished = await request.get('/v1/projects/beacon-cli/roadmap', { headers })
    expect(published.ok() && unpublished.ok()).toBe(true)
    const publishedJSON = await published.json()
    const unpublishedJSON = await unpublished.json()
    expect(publishedJSON.synced_at).toBe(seedFile('seeded-at'))
    expect(unpublishedJSON.synced_at).toBe('0001-01-01T00:00:00Z')
    expect(unpublishedJSON.entries?.[0]?.title).toBe('Shell completions for zsh and fish')
    await expect(page.locator('main')).not.toContainText('0001-01-01')
  })
})

test.describe('mutating coverage', () => {
  test('@mutating acting on one c1 outbox reply leaves the other ticket independent', async ({
    page,
    request,
  }) => {
    await signIn(page)
    const headers = { Authorization: `Bearer ${seedFile('token')}` }
    const a = await request.get('/v1/tickets/ORBIT-5', { headers })
    const b = await request.get('/v1/tickets/HARBOR-4', { headers })
    expect(a.ok() && b.ok()).toBe(true)
    const ja = await a.json()
    const jb = await b.json()
    expect(ja.external_ref?.key).toBe('acme-corp/orbit-ui#412')
    expect(jb.external_ref?.key).toBe('acme-corp/harbor-sync#88')
    expect(ja.comments?.[0]?.id).toBe('c1')
    expect(jb.comments?.[0]?.id).toBe('c1')
    expect(ja.comments?.[0]?.external_state).toBe('pending_approval')
    expect(jb.comments?.[0]?.external_state).toBe('pending_approval')

    const before = await page.request.get('/v1/ui/outbox')
    expect(before.ok()).toBe(true)
    expect(
      pendingReplies((await before.json()) as OutboxView)
        .map((item) => item.Ticket?.id)
        .sort(),
    ).toEqual(['HARBOR-4', 'ORBIT-5'])

    const rejected = await page.request.post('/v1/ui/outbox/ORBIT-5/c1/reject', {
      headers: { 'Sec-Fetch-Site': 'same-origin' },
      form: { redirect: '/outbox' },
    })
    expect(rejected.ok()).toBe(true)

    const after = await page.request.get('/v1/ui/outbox')
    expect(after.ok()).toBe(true)
    const remaining = pendingReplies((await after.json()) as OutboxView)
    expect(remaining.map((item) => item.Ticket?.id)).toEqual(['HARBOR-4'])
    const bAfter = await request.get('/v1/tickets/HARBOR-4', { headers })
    expect((await bAfter.json()).comments?.[0]?.external_state).toBe('pending_approval')
  })

  test('@mutating post-reconcile live stream delivers event: change', async ({ page, request }) => {
    await page.goto('/')
    await expect(page.locator('.ds-live')).toHaveText('LIVE')
    const headers = { Authorization: `Bearer ${seedFile('token')}`, 'X-Actor': 'e2e' }

    const reindexed = await request.post('/v1/admin/reindex', { headers })
    expect(reindexed.ok()).toBe(true)
    await expect(page.locator('.ds-live')).toHaveText('LIVE')

    await page.evaluate(
      () =>
        new Promise<void>((resolve, reject) => {
          const source = new EventSource('/ui/events')
          const state = window as typeof window & {
            __ar8SSE?: { source: EventSource; events: Array<Record<string, string>> }
          }
          state.__ar8SSE = { source, events: [] }
          source.addEventListener('change', (event) => {
            state.__ar8SSE?.events.push(JSON.parse((event as MessageEvent<string>).data))
          })
          source.addEventListener('open', () => resolve(), { once: true })
          source.addEventListener('error', () => reject(new Error('SSE observer failed')), {
            once: true,
          })
        }),
    )

    const title = `E2E post-reconcile change ${Date.now()}`
    const created = await request.post('/v1/tickets', {
      headers: { ...headers, 'Content-Type': 'application/json' },
      data: {
        project: 'acme-api',
        kind: 'bug',
        priority: 'urgent',
        title,
        body: 'Proves that event: change is delivered after reindex reconciliation.',
        reporter: 'e2e',
      },
    })
    expect(created.status()).toBe(201)
    const ticket = await created.json()

    await expect
      .poll(() =>
        page.evaluate((id) => {
          const state = window as typeof window & {
            __ar8SSE?: { events: Array<Record<string, string>> }
          }
          return state.__ar8SSE?.events.some(
            (event) => event.type === 'ticket.created' && event.ticket_id === id,
          )
        }, ticket.id),
      )
      .toBe(true)
    await expect(page.locator('main')).toContainText(title, { timeout: 10_000 })
    await page.evaluate(() => {
      const state = window as typeof window & { __ar8SSE?: { source: EventSource } }
      state.__ar8SSE?.source.close()
    })
  })
})
