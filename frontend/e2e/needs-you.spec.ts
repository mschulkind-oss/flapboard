import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'

// Needs You: the human queue proved in a real browser. Seeded by start-server.sh:
//   acme-api:   ACME-7 action (self-filed, high, rank 2), ACME-8 decision (high, rank 5),
//               ACME-9 approval (high, unranked)
//   beacon-cli: BEACON-5 decision (urgent, rank 1), BEACON-6 action (normal, unranked),
//               BEACON-7..BEACON-13 matrix requests (normal, unranked), BEACON-14 completed
// Queue order is priority bucket, then present rank ascending, then unranked by filing time and ID.
// Read-only checks run in both themes. Mutating flows run once, serially, in dark theme.

const seedFile = (name: string) =>
  readFileSync(new URL(`../../.e2e-store/${name}`, import.meta.url), 'utf8').trim()

const THEMES = ['light', 'dark'] as const
const DESKTOP = { width: 1440, height: 900 }
const MOBILE = { width: 390, height: 844 }

// Seeded fixtures share one CreatedAt, so the unranked normal-priority tie breaks by ID as a plain
// string (HumanQueueLess): BEACON-10 sorts before BEACON-6.
const GLOBAL_ORDER = [
  'BEACON-5',
  'ACME-7',
  'ACME-8',
  'ACME-9',
  'BEACON-10',
  'BEACON-11',
  'BEACON-12',
  'BEACON-13',
  'BEACON-6',
  'BEACON-7',
  'BEACON-8',
  'BEACON-9',
]
const ACME_ORDER = ['ACME-7', 'ACME-8', 'ACME-9']

test.describe.configure({ mode: 'serial' })

/** Records console errors, uncaught page errors, and failed /v1/ HTTP responses for one page. */
function captureErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(`pageerror: ${e.message}`))
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(`console: ${m.text()}`)
  })
  page.on('response', (r) => {
    if (r.url().includes('/v1/') && r.status() >= 400) {
      errors.push(`http ${r.status()}: ${r.request().method()} ${new URL(r.url()).pathname}`)
    }
  })
  return errors
}

/** Redeems a single-use host-admin link so browser writes carry the human session cookie. */
async function signIn(page: Page) {
  const res = await page.request.post('/v1/auth/human-code', {
    headers: { Authorization: `Bearer ${seedFile('human.token')}` },
  })
  expect(res.ok()).toBeTruthy()
  const { url } = (await res.json()) as { url: string }
  await page.goto(url)
  await expect(page.locator('.ds-shell')).toBeVisible()
}

async function open(page: Page, path: string, theme: 'light' | 'dark', viewport = DESKTOP) {
  await page.setViewportSize(viewport)
  await page.addInitScript((t) => {
    window.localStorage.setItem('flapboard-theme', t)
    window.localStorage.setItem('flapboard.solari.paused', '1')
  }, theme)
  await page.goto(path)
  await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', theme)
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
}

/** Canonical ID prefix (e.g. BEACON-6) of each strip row, in rendered order. */
async function queueIDs(page: Page): Promise<string[]> {
  const codes = await page
    .locator('[data-testid="needs-you-row"] .needs-you-title-row code')
    .allTextContents()
  return codes.map((c) => c.match(/^[A-Z]+-\d+/)?.[0] ?? c)
}

function rowFor(page: Page, canonical: string) {
  return page
    .locator('[data-testid="needs-you-row"]')
    .filter({
      has: page.locator('.needs-you-title-row code', { hasText: new RegExp(`^${canonical}-`) }),
    })
}

async function expectNoHorizontalOverflow(page: Page) {
  const m = await page.evaluate(() => ({
    scroll: document.documentElement.scrollWidth,
    client: document.documentElement.clientWidth,
  }))
  expect(m.scroll, 'horizontal overflow').toBeLessThanOrEqual(m.client)
}

for (const theme of THEMES) {
  test.describe(`Needs You (${theme})`, () => {
    test('global strip shows exact priority and rank order', async ({ page }) => {
      const errors = captureErrors(page)
      await signIn(page)
      await open(page, '/', theme)
      const strip = page.locator('section[aria-label="Needs You"]')
      await expect(strip.locator('[data-testid="needs-you-row"]')).toHaveCount(GLOBAL_ORDER.length)
      expect(await queueIDs(page)).toEqual(GLOBAL_ORDER)
      expect(errors).toEqual([])
    })

    test('self-filed badge and unranked fallback render', async ({ page }) => {
      await signIn(page)
      await open(page, '/', theme)
      await expect(rowFor(page, 'ACME-7').locator('.needs-you-self')).toHaveText('self-filed')
      await expect(rowFor(page, 'BEACON-5').locator('.needs-you-self')).toHaveCount(0)
      await expect(rowFor(page, 'ACME-9').locator('.needs-you-rank')).toContainText('unranked')
      await expect(rowFor(page, 'ACME-8').locator('.needs-you-rank')).toHaveText('rank 5')
    })

    test('scoped strip shows only its project', async ({ page }) => {
      await signIn(page)
      await open(page, '/?project=acme-api', theme)
      expect(await queueIDs(page)).toEqual(ACME_ORDER)
      await expect(
        page.locator('[data-testid="needs-you-row"]', { hasText: 'BEACON-' }),
      ).toHaveCount(0)
    })

    test('no horizontal overflow at desktop and mobile', async ({ page }) => {
      await signIn(page)
      for (const viewport of [DESKTOP, MOBILE]) {
        await open(page, '/', theme, viewport)
        await expect(page.locator('section[aria-label="Needs You"]')).toBeVisible()
        await expectNoHorizontalOverflow(page)
      }
    })
  })
}

test.describe('Needs You mutations (dark)', () => {
  test('priority bucket move and rank set/clear keep stable order after reload', async ({
    page,
  }) => {
    const errors = captureErrors(page)
    await signIn(page)
    await open(page, '/', 'dark')

    // Bucket move: BEACON-6 normal -> high lands after the high-bucket requests.
    await rowFor(page, 'BEACON-6')
      .getByLabel(/^Priority for BEACON-6/)
      .selectOption('high')
    await expect(rowFor(page, 'BEACON-6').locator('.needs-you-priority')).toHaveText('high')
    expect((await queueIDs(page)).slice(0, 5)).toEqual([
      'BEACON-5',
      'ACME-7',
      'ACME-8',
      'ACME-9',
      'BEACON-6',
    ])

    // Rank set: rank 3 sorts BEACON-6 between ACME-7 (rank 2) and ACME-8 (rank 5).
    await rowFor(page, 'BEACON-6')
      .getByLabel(/^Rank for BEACON-6/)
      .fill('3')
    await rowFor(page, 'BEACON-6').getByRole('button', { name: 'Set rank' }).click()
    await expect(rowFor(page, 'BEACON-6').locator('.needs-you-rank')).toHaveText('rank 3')
    await page.reload()
    await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
    expect((await queueIDs(page)).slice(0, 5)).toEqual([
      'BEACON-5',
      'ACME-7',
      'BEACON-6',
      'ACME-8',
      'ACME-9',
    ])

    // Rank clear: back to unranked, which sorts after every ranked request in the bucket.
    await rowFor(page, 'BEACON-6').getByRole('button', { name: 'Clear rank' }).click()
    await expect(rowFor(page, 'BEACON-6').locator('.needs-you-rank')).toContainText('unranked')
    await page.reload()
    await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
    expect((await queueIDs(page)).slice(0, 5)).toEqual([
      'BEACON-5',
      'ACME-7',
      'ACME-8',
      'ACME-9',
      'BEACON-6',
    ])

    // Restore the seeded bucket so later checks see the demo priorities.
    await rowFor(page, 'BEACON-6')
      .getByLabel(/^Priority for BEACON-6/)
      .selectOption('normal')
    await expect(rowFor(page, 'BEACON-6').locator('.needs-you-priority')).toHaveText('normal')
    expect(errors).toEqual([])
  })

  test("approval Refuse and action Won't Do resolve to wontfix and leave the queue", async ({
    page,
  }) => {
    const errors = captureErrors(page)
    await signIn(page)
    await open(page, '/tickets/BEACON-9', 'dark')
    await page.getByRole('button', { name: 'Refuse' }).click()
    await expect(page.locator('.ticket-inspector .ds-badge').first()).toHaveText('wontfix')

    await open(page, '/tickets/BEACON-13', 'dark')
    await page.getByRole('button', { name: "Won't Do" }).click()
    await expect(page.locator('.ticket-inspector .ds-badge').first()).toHaveText('wontfix')

    await open(page, '/', 'dark')
    await expect(rowFor(page, 'BEACON-9')).toHaveCount(0)
    await expect(rowFor(page, 'BEACON-13')).toHaveCount(0)
    expect(errors).toEqual([])
  })

  test('decision answer, approval approve, and action Mark Done resolve', async ({ page }) => {
    const errors = captureErrors(page)
    await signIn(page)
    const flows: Array<[string, string, string]> = [
      ['BEACON-7', 'Answer & Resolve', 'resolved'],
      ['BEACON-8', 'Approve', 'resolved'],
      ['BEACON-12', 'Mark Done', 'resolved'],
    ]
    for (const [id, button, status] of flows) {
      await open(page, `/tickets/${id}`, 'dark')
      await page.getByRole('button', { name: button, exact: true }).click()
      await expect(page.locator('.ticket-inspector .ds-badge').first()).toHaveText(status)
    }
    await open(page, '/', 'dark')
    for (const id of ['BEACON-7', 'BEACON-8', 'BEACON-12']) {
      await expect(rowFor(page, id)).toHaveCount(0)
    }
    expect(errors).toEqual([])
  })

  test('request changes and comment keep the request open', async ({ page }) => {
    const errors = captureErrors(page)
    await signIn(page)
    await open(page, '/tickets/BEACON-10', 'dark')
    await page.getByRole('button', { name: 'Request Changes', exact: true }).click()
    await expect(page.locator('.ticket-inspector .ds-badge').first()).toHaveText('open')

    await open(page, '/tickets/BEACON-11', 'dark')
    await page.getByLabel('Comment', { exact: true }).fill('Please narrow the scope first.')
    await page.locator('.request-comment').getByRole('button', { name: 'Comment' }).click()
    await expect(page.locator('.request-comment textarea')).toHaveValue('')
    await expect(page.locator('.ticket-inspector .ds-badge').first()).toHaveText('open')

    await open(page, '/', 'dark')
    await expect(rowFor(page, 'BEACON-10')).toHaveCount(1)
    await expect(rowFor(page, 'BEACON-11')).toHaveCount(1)
    expect(errors).toEqual([])
  })

  test('reopened request returns to the queue', async ({ page }) => {
    const errors = captureErrors(page)
    await signIn(page)
    await open(page, '/', 'dark')
    await expect(rowFor(page, 'BEACON-14')).toHaveCount(0)

    // Reopen is an API write (the ticket page has no reopen control); it uses the browser session.
    const res = await page.request.patch('/v1/tickets/BEACON-14', {
      headers: { 'Sec-Fetch-Site': 'same-origin' },
      data: { status: 'open' },
    })
    expect(res.ok()).toBeTruthy()

    await open(page, '/', 'dark')
    await expect(rowFor(page, 'BEACON-14')).toHaveCount(1)
    await expect(rowFor(page, 'BEACON-14').locator('.needs-you-status')).toHaveText('open')
    expect(errors).toEqual([])
  })
})
