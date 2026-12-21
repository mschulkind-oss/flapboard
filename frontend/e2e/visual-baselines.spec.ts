import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'

// Strictly read-only toward committed snapshots. Targets, paths, and sign-off state come from
// visual-baselines.lock.json; see docs/design/web-ui-parity-recovery.md §11.5.
//   Mode 1 (FLAPBOARD_VISUAL_REVIEW_ONLY=1, `just visual-review`): capture twice, write candidates.
//   Mode 2 (pending-owner-signoff, normal run): capture twice, assert determinism, write candidates.
//   Mode 3 (locked, normal run): read-only toHaveScreenshot against committed baselines.

interface Target {
  name: string
  snapshot: string
  kind: 'page' | 'region'
  route: string
  path: string
  viewport: string
  theme: 'dark' | 'light'
  selector: string | null
}

interface Lock {
  status: string
  visual_owner: string
  signed_off_by: string | null
  signed_off_at: string | null
  base_sha: string | null
  seed_at: string
  targets: Target[]
}

const lock = JSON.parse(
  readFileSync(new URL('./visual-baselines.lock.json', import.meta.url), 'utf8'),
) as Lock
const REVIEW_ONLY = process.env.FLAPBOARD_VISUAL_REVIEW_ONLY === '1'
const FIXED_NOW = new Date(lock.seed_at)

test.use({ reducedMotion: 'reduce' })

/** Unconditional fail-closed guard: only 'missing' and 'none' may ever apply to this suite. */
function guardUpdateSnapshots(testInfo: TestInfo) {
  const mode = testInfo.config.updateSnapshots
  if (mode === 'all' || mode === 'changed') {
    throw new Error(
      `visual baselines are read-only: updateSnapshots='${mode}' is rejected. Use just visual-review, then just e2e-lock-baselines.`,
    )
  }
}

/** One shared capture configuration for every branch. Masks wall-clock-stamped relative times. */
function captureOpts(page: Page): { animations: 'disabled'; mask: Locator[] } {
  return { animations: 'disabled', mask: [page.locator('time.rel-time')] }
}

function viewportOf(target: Target): { width: number; height: number } {
  const [width, height] = target.viewport.split('x').map(Number)
  return { width, height }
}

async function open(page: Page, target: Target) {
  await page.setViewportSize(viewportOf(target))
  await page.clock.setFixedTime(FIXED_NOW)
  await page.addInitScript((t) => {
    window.localStorage.setItem('flapboard-theme', t)
    window.localStorage.setItem('flapboard.solari.paused', '1')
  }, target.theme)
  const answered = page.waitForResponse((r) => r.url().includes('/v1/ui/') && r.ok())
  await page.goto(target.path)
  await answered
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
  await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', target.theme)
  await expect(page.locator('.ds-live')).toHaveAttribute('data-live', 'LIVE')
  if (target.name.startsWith('page-board') || target.name.startsWith('region-')) {
    // Pause the Solari departure ticker so the board captures are stable.
    const pause = page.locator('section.ds-departure button[aria-pressed]')
    if (
      (await pause.count()) > 0 &&
      (await pause.first().getAttribute('aria-pressed')) === 'false'
    ) {
      await pause.first().click()
    }
  }
}

function regionLocator(page: Page, target: Target): Locator {
  if (!target.selector) throw new Error(`region target ${target.name} has no selector`)
  return page.locator(target.selector).first()
}

async function captureOnce(page: Page, target: Target): Promise<Buffer> {
  const opts = captureOpts(page)
  if (target.kind === 'page') return page.screenshot({ fullPage: true, ...opts })
  const loc = regionLocator(page, target)
  await expect(loc).toBeVisible()
  return loc.screenshot(opts)
}

/** Modes 1 and 2: double capture, pixel-identical determinism, candidate output; no toHaveScreenshot. */
async function captureCandidate(page: Page, target: Target, testInfo: TestInfo) {
  await open(page, target)
  if (target.kind === 'region') {
    const box = await regionLocator(page, target).boundingBox()
    expect(box, `${target.name} bounding box`).not.toBeNull()
    expect(box!.width).toBeGreaterThan(0)
    expect(box!.height).toBeGreaterThan(0)
  }
  await page.evaluate(
    () =>
      new Promise<void>((resolve) => {
        void document.fonts.ready.then(() =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        )
      }),
  )
  const first = await captureOnce(page, target)
  const second = await captureOnce(page, target)
  expect(Buffer.compare(first, second), `${target.name} double-capture determinism`).toBe(0)

  const outDir = testInfo.project.outputDir
  const candidates = path.join(outDir, 'candidates')
  mkdirSync(candidates, { recursive: true })
  writeFileSync(path.join(candidates, `${target.name}.png`), first)

  if (REVIEW_ONLY) {
    // Repo-relative committed snapshot path, recorded for the review gallery and lock installer.
    const repoRoot = path.resolve(testInfo.project.testDir, '../..')
    const snapshotPaths = path.join(outDir, 'snapshot-paths')
    mkdirSync(snapshotPaths, { recursive: true })
    const rel = path.relative(repoRoot, testInfo.snapshotPath(target.snapshot))
    writeFileSync(
      path.join(snapshotPaths, `${target.name}.json`),
      JSON.stringify({ target: target.name, snapshot_path: rel }, null, 2) + '\n',
    )
  }
}

/** Mode 3: strictly read-only comparison against committed baselines. */
async function compareLocked(page: Page, target: Target, testInfo: TestInfo) {
  if (!lock.signed_off_by || !lock.signed_off_at) {
    throw new Error('lock status is locked but signed_off_by/signed_off_at are missing')
  }
  const baseline = testInfo.snapshotPath(target.snapshot)
  if (!existsSync(baseline)) throw new Error(`committed baseline missing: ${baseline}`)
  await open(page, target)
  if (target.kind === 'page') {
    await expect(page).toHaveScreenshot(target.snapshot, { fullPage: true, ...captureOpts(page) })
  } else {
    await expect(regionLocator(page, target)).toHaveScreenshot(target.snapshot, captureOpts(page))
  }
}

test.describe('visual baselines', () => {
  for (const target of lock.targets) {
    test(target.name, async ({ page }, testInfo) => {
      guardUpdateSnapshots(testInfo)
      if (REVIEW_ONLY || lock.status === 'pending-owner-signoff') {
        await captureCandidate(page, target, testInfo)
      } else if (lock.status === 'locked') {
        await compareLocked(page, target, testInfo)
      } else {
        throw new Error(`unknown visual-baselines lock status: ${lock.status}`)
      }
    })
  }
})
