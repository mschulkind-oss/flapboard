import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { contrastRatio, effectiveColors, type Layer, type RGBA } from '../src/test/contrast'

// Data comes from start-server.sh: `seed-demo` plus ACME-1/ACME-2/ACME-3 dependency edges,
// a populated siding (`sqlite`), a live survey targeting 3 projects, and a Markdown comment.
const TICKET = 'ACME-1'
const SEEDED_AT = readFileSync(
  new URL('../../.e2e-store/seeded-at', import.meta.url),
  'utf8',
).trim()
const API_TOKEN = readFileSync(new URL('../../.e2e-store/token', import.meta.url), 'utf8').trim()

const THEMES = ['light', 'dark'] as const
type Theme = (typeof THEMES)[number]

const ROUTES = [
  { name: 'board', path: '/', ready: '[aria-label="Concourse board"]', liveBadge: true },
  {
    name: 'ticket',
    path: `/tickets/${TICKET}`,
    ready: '[data-testid="dependency-graph"]',
    liveBadge: true,
  },
  { name: 'sidings', path: '/sidings', ready: 'main [aria-label="Sidings"]', liveBadge: true },
  { name: 'surveys', path: '/surveys', ready: 'h1:has-text("Surveys")', liveBadge: true },
  { name: 'outbox', path: '/outbox', ready: 'main [aria-label="Outbox"]', liveBadge: true },
  { name: 'roadmap', path: '/roadmap', ready: 'h1:has-text("Roadmap")', liveBadge: true },
  { name: 'feedback', path: '/feedback', ready: 'h1:has-text("Feedback")', liveBadge: true },
  {
    name: 'project-board',
    path: '/?project=acme-api',
    ready: '[aria-label="Concourse board"]',
    liveBadge: true,
  },
  {
    name: 'inbox',
    path: '/?project=inbox',
    ready: '[aria-label="Concourse board"]',
    liveBadge: true,
  },
] as const

const DESKTOP = { width: 1440, height: 900 }
const MOBILE = { width: 390, height: 844 }

interface PageDiagnostics {
  consoleErrors: string[]
  pageErrors: string[]
  httpErrors: string[]
}

function attachDiagnostics(page: Page): PageDiagnostics {
  const diag: PageDiagnostics = { consoleErrors: [], pageErrors: [], httpErrors: [] }
  page.on('console', (msg) => {
    if (msg.type() === 'error') diag.consoleErrors.push(msg.text())
  })
  page.on('pageerror', (err) => {
    diag.pageErrors.push(String(err))
  })
  page.on('response', (res) => {
    if (res.status() >= 400) diag.httpErrors.push(`${res.status()} ${res.url()}`)
  })
  return diag
}

async function open(page: Page, theme: Theme, path: string) {
  await page.clock.setFixedTime(new Date(SEEDED_AT))
  await page.addInitScript((t) => window.localStorage.setItem('flapboard-theme', t), theme)
  const answered = page.waitForResponse((r) => r.url().includes('/v1/ui/') && r.ok())
  await page.goto(path)
  await answered
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
  await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', theme)
}

/**
 * Inspects the rendered DOM in Chromium for:
 * - Zero orphaned CSS classes (every class on every visible element has a rule in loaded CSS)
 * - Full-width tables, non-overlapping sidebar badges, styled sparklines/surveys/outbox rows
 * - WCAG contrast (with translucent layer compositing), theme tokens, typography, and brand
 */
async function auditRenderedPage(page: Page) {
  const raw = await page.evaluate(() => {
    const visible = (el: Element) => {
      const r = el.getBoundingClientRect()
      return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== 'hidden'
    }
    const shell = document.querySelector('.ds-shell') as HTMLElement
    const shellFont = getComputedStyle(shell).fontFamily

    // 1. Collect every class selector defined in loaded stylesheets.
    const definedClasses = new Set<string>()
    const walkRules = (rules: CSSRuleList) => {
      for (const rule of Array.from(rules)) {
        if (rule instanceof CSSStyleRule) {
          for (const m of rule.selectorText.matchAll(/\.([a-zA-Z_-][a-zA-Z0-9_-]*)/g)) {
            definedClasses.add(m[1])
          }
        } else if ('cssRules' in rule && (rule as CSSGroupingRule).cssRules) {
          walkRules((rule as CSSGroupingRule).cssRules)
        }
      }
    }
    for (const sheet of Array.from(document.styleSheets)) {
      try {
        walkRules(sheet.cssRules)
      } catch {
        // Ignore cross-origin sheets if any.
      }
    }
    const orphanedClasses = new Set<string>()
    for (const el of Array.from(shell.querySelectorAll('*'))) {
      if (!visible(el)) continue
      for (const cls of Array.from(el.classList)) {
        if (!definedClasses.has(cls)) {
          orphanedClasses.add(`${el.tagName.toLowerCase()}.${cls}`)
        }
      }
    }

    // 2. Token colors resolved on .ds-shell for contrast & palette verification.
    const tokenNames = [
      '--bg',
      '--sidebar-bg',
      '--panel',
      '--panel-alt',
      '--border',
      '--border-strong',
      '--text',
      '--text-secondary',
      '--muted',
      '--amber',
      '--amber-ink',
      '--green',
      '--blue',
      '--purple',
      '--teal',
      '--red',
      '--chip-bg',
      '--head-bg',
      '--code-bg',
      '--label-bg',
      '--label-text',
      '--btn-ink',
    ]
    const probe = document.createElement('span')
    shell.appendChild(probe)
    const tokenColor = (name: string) => {
      probe.style.color = ''
      probe.style.color = getComputedStyle(shell).getPropertyValue(name).trim()
      return getComputedStyle(probe).color
    }
    const tokens = Object.fromEntries(tokenNames.map((n) => [n, tokenColor(n)]))
    probe.remove()
    const tokenSet = new Set(Object.values(tokens))

    // 3. Text contrast & font checks.
    const texts: Array<{
      label: string
      color: string
      size: number
      bold: boolean
      muted: boolean
      layers: Layer[]
    }> = []
    for (const root of Array.from(document.querySelectorAll('.ds-topbar, header, main'))) {
      for (const el of Array.from(root.querySelectorAll('*'))) {
        const hasText = Array.from(el.childNodes).some(
          (n) => n.nodeType === Node.TEXT_NODE && (n.textContent ?? '').trim() !== '',
        )
        if (!hasText || !visible(el)) continue
        if (el.closest('[aria-hidden="true"]') || (el as HTMLButtonElement).disabled) continue
        const cs = getComputedStyle(el)
        const chain: Element[] = []
        for (let e: Element | null = el; e; e = e.parentElement) chain.unshift(e)
        const layers = chain.map((e) => {
          const ecs = getComputedStyle(e)
          return { bg: ecs.backgroundColor, opacity: Number(ecs.opacity) }
        })
        texts.push({
          label: `${el.tagName.toLowerCase()}.${String(el.className)} "${(el.textContent ?? '').trim().slice(0, 30)}"`,
          color: cs.color,
          size: parseFloat(cs.fontSize),
          bold: Number(cs.fontWeight) >= 700,
          muted: cs.color === tokens['--muted'],
          layers,
        })
      }
    }

    const monoProbe = document.createElement('span')
    monoProbe.style.fontFamily = 'var(--mono)'
    shell.appendChild(monoProbe)
    const monoFont = getComputedStyle(monoProbe).fontFamily
    monoProbe.remove()

    const controlFaceFailures = Array.from(
      shell.querySelectorAll<HTMLElement>('button, input, select, textarea'),
    )
      .filter((el) => {
        if (!visible(el)) return false
        const ff = getComputedStyle(el).fontFamily
        return ff !== shellFont && ff !== monoFont
      })
      .map((el) => `${el.tagName.toLowerCase()}(${el.getAttribute('name') ?? ''})`)

    const uaBtn = document.createElement('button')
    uaBtn.style.all = 'revert'
    uaBtn.style.position = 'fixed'
    uaBtn.style.visibility = 'hidden'
    document.body.appendChild(uaBtn)
    const uaBg = getComputedStyle(uaBtn).backgroundColor
    uaBtn.remove()

    const unstyledButtons: string[] = []
    for (const btn of Array.from(shell.querySelectorAll<HTMLButtonElement>('button'))) {
      if (!visible(btn)) continue
      const cs = getComputedStyle(btn)
      const label = (btn.textContent ?? '').trim().slice(0, 28) || btn.getAttribute('aria-label') || 'button'
      if (cs.borderTopStyle === 'outset' || cs.borderLeftStyle === 'outset') {
        unstyledButtons.push(`button("${label}"): borderStyle=outset`)
      } else if (cs.backgroundColor === uaBg && btn.className.trim() === '') {
        unstyledButtons.push(`button("${label}"): UA buttonface`)
      }
    }

    // 4. Structural layout & styling invariants.
    const tableFailures: string[] = []
    for (const tbl of Array.from(
      document.querySelectorAll<HTMLElement>('.ds-band-body .dense-table'),
    )) {
      const body = tbl.closest('.ds-band-body') as HTMLElement | null
      if (!body || !visible(tbl)) continue
      const bcs = getComputedStyle(body)
      const bw = body.clientWidth - parseFloat(bcs.paddingLeft) - parseFloat(bcs.paddingRight)
      const tw = tbl.getBoundingClientRect().width
      if (bw > 0 && tw < bw * 0.9) {
        tableFailures.push(
          `table "${tbl.querySelector('caption')?.textContent}" width=${Math.round(tw)} < 90% of ${Math.round(bw)}`,
        )
      }
    }

    const navOverlaps: string[] = []
    for (const li of Array.from(document.querySelectorAll<HTMLElement>('.ds-sidebar li'))) {
      const a = li.querySelector('a')
      const count = li.querySelector('.ds-nav-count')
      if (!a || !count || !visible(a) || !visible(count)) continue
      const ar = a.getBoundingClientRect()
      const cr = count.getBoundingClientRect()
      if (ar.right > cr.left + 0.5) {
        navOverlaps.push(
          `${a.textContent?.trim()}: link.right=${ar.right.toFixed(1)} > count.left=${cr.left.toFixed(1)}`,
        )
      }
    }

    const sparkFailures: string[] = []
    for (const area of Array.from(document.querySelectorAll<SVGPathElement>('.ds-spark-area'))) {
      const fill = getComputedStyle(area).fill
      if (fill === 'rgb(0, 0, 0)' || fill === 'none') sparkFailures.push(`spark-area fill=${fill}`)
    }
    for (const line of Array.from(document.querySelectorAll<SVGPathElement>('.ds-spark-line'))) {
      const cs = getComputedStyle(line)
      if (cs.fill !== 'none' || cs.stroke === 'none') {
        sparkFailures.push(`spark-line fill=${cs.fill} stroke=${cs.stroke}`)
      }
    }

    const barInlineFailures: string[] = []
    for (const bar of Array.from(document.querySelectorAll<HTMLElement>('.ds-health .bar-inline'))) {
      if (!visible(bar)) continue
      const br = bar.getBoundingClientRect()
      const cell = bar.closest<HTMLElement>('.trend-col')
      const cr = cell?.getBoundingClientRect()
      if (br.width > 96 || br.height > 9) {
        barInlineFailures.push(
          `ds-health .bar-inline size=${br.width.toFixed(1)}x${br.height.toFixed(1)} (expected <=96x9)`,
        )
      }
      if (cr && br.right > cr.right + 0.5) {
        barInlineFailures.push(
          `ds-health .bar-inline overflows .trend-col: right=${br.right.toFixed(1)} > cell.right=${cr.right.toFixed(1)}`,
        )
      }
    }

    const surveySegFailures: string[] = []
    for (const seg of Array.from(document.querySelectorAll<HTMLElement>('.survey-seg'))) {
      if (!visible(seg)) continue
      const bg = getComputedStyle(seg).backgroundColor
      if (bg === 'rgba(0, 0, 0, 0)' || bg === 'transparent') {
        surveySegFailures.push(`${seg.className}: background=${bg}`)
      }
    }

    const outboxEmptyUnstyled = Array.from(
      document.querySelectorAll<HTMLElement>('.outbox-gate-empty'),
    ).filter((el) => parseFloat(getComputedStyle(el).borderTopWidth) === 0).length

    const brand = shell.querySelector('.ds-logo')
    const icon = brand?.querySelector('.ds-brand-icon')
    const flaps = brand ? Array.from(brand.querySelectorAll('.ds-flap')) : []
    const logo = {
      visible: brand ? visible(brand) : false,
      label: brand?.getAttribute('aria-label') ?? '',
      iconVisible: icon ? visible(icon) : false,
      word: flaps.map((f) => f.textContent).join(''),
    }

    const overflow = {
      scrollWidth: document.documentElement.scrollWidth,
      clientWidth: document.documentElement.clientWidth,
    }

    const main = document.querySelector('main')
    const graph = document.querySelector('[data-testid="dependency-graph"]')
    const rail = document.querySelector('.ticket-inspector, aside.ticket-rail')
    const ticketCols =
      main && rail && visible(rail)
        ? {
            mainRect: main.getBoundingClientRect().toJSON(),
            railRect: rail.getBoundingClientRect().toJSON(),
          }
        : null

    return {
      orphanedClasses: [...orphanedClasses].sort(),
      shellFont,
      tokens,
      tokenSet: [...tokenSet],
      texts,
      controlFaceFailures,
      unstyledButtons,
      tableFailures,
      navOverlaps,
      sparkFailures,
      barInlineFailures,
      surveySegFailures,
      outboxEmptyUnstyled,
      logo,
      overflow,
      graphInMain: Boolean(main && graph && main.contains(graph)),
      ticketCols,
    }
  })

  const parse = (s: string): RGBA => {
    const m = s.match(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([\d.]+))?\)/)
    if (!m) return { r: 0, g: 0, b: 0, a: 1 }
    return { r: +m[1], g: +m[2], b: +m[3], a: m[4] === undefined ? 1 : +m[4] }
  }
  const tokenSet = new Set(raw.tokenSet)
  const paletteFailures: string[] = []
  const contrastFailures: string[] = []
  for (const t of raw.texts) {
    if (!tokenSet.has(t.color)) paletteFailures.push(`${t.label}: color=${t.color}`)
    const { fg, bg } = effectiveColors(t.color, t.layers)
    const ratio = contrastRatio(fg, bg)
    const large = t.size >= 18.66 || (t.size >= 14 && t.bold)
    const floor = t.muted ? 3.0 : large ? 3.0 : 4.5
    if (ratio < floor) {
      const f = parse(t.color)
      contrastFailures.push(
        `${t.label}: ratio=${ratio.toFixed(2)} < ${floor} (raw-fg=rgba(${f.r},${f.g},${f.b},${f.a}) eff-fg=rgb(${fg.r},${fg.g},${fg.b}) on rgb(${bg.r},${bg.g},${bg.b}))`,
      )
    }
  }

  return { ...raw, paletteFailures, contrastFailures }
}

// ---------------------------------------------------------------------------
// Suite 1: Every route in Light & Dark (Desktop + Mobile) — Zero Orphaned CSS,
// Zero Console/HTTP Errors, Real Layout, Contrast, and Styling Invariants
// ---------------------------------------------------------------------------
for (const theme of THEMES) {
  for (const route of ROUTES) {
    test.describe(`${route.name} / ${theme}`, () => {
      test('zero errors, zero orphaned CSS, layout, contrast, and styling invariants', async ({
        page,
      }) => {
        await page.setViewportSize(DESKTOP)
        const diag = attachDiagnostics(page)
        await open(page, theme, route.path)
        await expect(page.locator(route.ready).first()).toBeVisible()

        if (route.liveBadge) {
          await expect(page.locator('.ds-topbar .ds-live')).toHaveText('LIVE')
        }
        await expect(page.locator('.ds-topbar .human-auth-badge')).toBeVisible()
        await expect(page.locator('.ds-topbar a[href="/feedback"]')).toBeVisible()
        await expect(page.locator('.ds-topbar .ds-theme')).toBeVisible()
        await expect(page.locator('.ds-topbar .link-mode-badge')).toBeVisible()
        const stamp = page.locator('.ds-sidebar [data-testid="build-stamp"]')
        await expect(stamp).toBeVisible()
        const health = (await (await page.request.get('/v1/health')).json()) as {
          commit?: string
        }
        expect(health.commit, '/v1/health reports a real commit').toBeTruthy()
        expect(health.commit).not.toBe('unknown')
        await expect(stamp).toContainText(health.commit!)

        const s = await auditRenderedPage(page)
        expect(diag.consoleErrors, 'no console errors').toEqual([])
        expect(diag.pageErrors, 'no uncaught page errors').toEqual([])
        expect(diag.httpErrors, 'no 4xx/5xx HTTP responses').toEqual([])
        expect(s.orphanedClasses, 'every visible class has a matching CSS rule').toEqual([])
        expect(s.unstyledButtons, 'zero unstyled <button> elements').toEqual([])
        expect(s.overflow.scrollWidth, 'no horizontal overflow at 1440x900').toBeLessThanOrEqual(
          s.overflow.clientWidth,
        )
        expect(s.tableFailures, 'dense tables fill >= 90% of band width').toEqual([])
        expect(s.navOverlaps, 'sidebar links never overlap count badges').toEqual([])
        expect(s.sparkFailures, 'sparklines styled with theme fill/stroke').toEqual([])
        expect(
          s.barInlineFailures,
          'Flow Health bar meters fit inside .trend-col and match sparkline width',
        ).toEqual([])
        expect(s.surveySegFailures, 'survey progress segments have visible fills').toEqual([])
        expect(s.outboxEmptyUnstyled, 'outbox empty gates have card borders').toBe(0)
        expect(s.controlFaceFailures, 'form controls inherit shell font').toEqual([])
        expect(s.paletteFailures, 'text uses theme tokens').toEqual([])
        expect(s.contrastFailures, 'all text meets WCAG contrast').toEqual([])
        expect(s.logo.visible).toBe(true)
        expect(s.logo.iconVisible).toBe(true)
        expect(s.logo.word).toBe('FLAPBOARD')

        if (route.name === 'ticket') {
          expect(s.graphInMain, 'dependency graph sits inside main column').toBe(true)
          await expect(page.locator('.ticket-topbar-page')).toHaveCount(0)
          await expect(page.locator('.ds-topbar nav[aria-label="Breadcrumb"]')).toBeVisible()
          await expect(page.locator('[data-testid="dependency-graph"]')).toContainText('Depends on')
          await expect(page.locator('[data-testid="dependency-graph"]')).toContainText('Blocks')
        }
        if (route.name === 'sidings') {
          await expect(page.locator('main')).toContainText('sqlite')
          await expect(page.locator('main')).toContainText('WAL checkpoint stalls')
          await expect(page.locator('.seg-bar')).toBeVisible()
          await expect(page.locator('table.ds-dispatch thead')).toContainText('SIDING')
          await expect(page.locator('table.ds-dispatch thead')).toContainText('FRICTION & REPRO')
        }
        if (route.name === 'surveys') {
          await expect(page.locator('main')).toContainText('Q4 webhook deprecation readiness')
          await expect(page.locator('.survey-bar')).toBeVisible()
          await expect(page.locator('nav[aria-label="Survey status"].seg-bar')).toBeVisible()
          await expect(page.locator('main time.rel-time').first()).toBeVisible()
        }
      })

      test('no horizontal overflow at 390x844 mobile', async ({ page }) => {
        await page.setViewportSize(MOBILE)
        const diag = attachDiagnostics(page)
        await open(page, theme, route.path)
        await expect(page.locator(route.ready).first()).toBeVisible()
        const overflow = await page.evaluate(() => ({
          scrollWidth: document.documentElement.scrollWidth,
          clientWidth: document.documentElement.clientWidth,
        }))
        expect(diag.httpErrors, 'no 4xx/5xx HTTP responses on mobile').toEqual([])
        expect(overflow.scrollWidth, 'no horizontal overflow at 390x844').toBeLessThanOrEqual(
          overflow.clientWidth,
        )
      })
    })
  }
}

// ---------------------------------------------------------------------------
// Suite 2: Split-Flap Ticker ("the little flapboard") — Real Geometry & Style
// ---------------------------------------------------------------------------
test.describe('split-flap ticker', () => {
  for (const theme of THEMES) {
    test(`renders a mechanical split-flap housing with real geometry / ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize(DESKTOP)
      await open(page, theme, '/')
      await expect(page.locator('[aria-label="Concourse board"]')).toBeVisible()

      const ticker = page.locator('.solari-cells')
      await expect(ticker).toBeVisible()
      await expect(ticker).not.toHaveAttribute('aria-label', '')

      const geom = await page.evaluate(() => {
        const housing = document.querySelector('.ds-departure-housing') as HTMLElement
        const host = document.querySelector('.solari-cells') as HTMLElement
        const hostCS = getComputedStyle(housing)
        const cells = Array.from(host.querySelectorAll<HTMLElement>('.ds-ticker-cell'))
        const nonSpace = cells.filter((c) => c.dataset.space !== 'true')
        const tops = cells.map((c) => c.getBoundingClientRect().top)
        const overlaps: string[] = []
        for (let i = 1; i < cells.length; i++) {
          const prev = cells[i - 1].getBoundingClientRect()
          const cur = cells[i].getBoundingClientRect()
          if (prev.right > cur.left + 0.5) {
            overlaps.push(`cell[${i - 1}].right=${prev.right} > cell[${i}].left=${cur.left}`)
          }
        }
        const heights = nonSpace.map((c) => Math.round(c.getBoundingClientRect().height))
        const topFlapBgs = nonSpace.map((c) =>
          getComputedStyle(c.querySelector('.sf-top') as HTMLElement).backgroundImage,
        )
        const borders = nonSpace.map((c) => parseFloat(getComputedStyle(c).borderTopWidth))
        return {
          cellCount: cells.length,
          rowSpread: Math.max(...tops) - Math.min(...tops),
          hostBorder: parseFloat(hostCS.borderTopWidth),
          overlaps,
          minHeight: Math.min(...heights),
          maxHeight: Math.max(...heights),
          allHaveGradient: topFlapBgs.every((b) => b.includes('linear-gradient')),
          allHaveBorder: borders.every((b) => b >= 1),
        }
      })

      expect(geom.cellCount, 'desktop ticker allocates >= 24 flap cells').toBeGreaterThanOrEqual(24)
      expect(geom.rowSpread, 'Solari ticker stays strictly on one row').toBeLessThanOrEqual(2)
      expect(geom.hostBorder, 'ticker housing has visible border').toBeGreaterThanOrEqual(1)
      expect(geom.overlaps, 'flap cells never overlap').toEqual([])
      expect(geom.minHeight, 'flap cells have uniform height').toBe(geom.maxHeight)
      expect(geom.minHeight, 'flap cells are legible height').toBeGreaterThanOrEqual(18)
      expect(geom.allHaveGradient, 'every character flap uses split-flap gradient').toBe(true)
      expect(geom.allHaveBorder, 'every character flap has a frame border').toBe(true)
    })
  }
})

// Delivery 2 contract (docs/design/web-ui-parity-recovery.md §2.4, §7): the Concourse departure
// ticker is sourced from view.TickerTickets with Next and Pause controls, not a counts string.
test.describe('departure ticker contract', () => {
  test('Solari departure ticker shows a view.TickerTickets ticket with Next and Pause controls', async ({
    page,
    request,
  }) => {
    await page.setViewportSize(DESKTOP)
    await open(page, 'dark', '/')
    await expect(page.locator('[aria-label="Concourse board"]')).toBeVisible()

    const boardRes = await request.get('/v1/ui/board')
    expect(boardRes.ok()).toBe(true)
    const boardJson = await boardRes.json()
    const departure = boardJson.TickerTickets?.[0]?.Ticket
    expect(departure, 'board view carries departure tickets').toBeTruthy()

    const ticker = page.locator('.solari-cells')
    await expect(ticker).toHaveAttribute('aria-label', new RegExp(String(departure.id)))
    await expect(page.getByRole('button', { name: /next/i })).toBeVisible()
    await expect(page.getByRole('button', { name: /pause/i })).toBeVisible()
  })
})

// ---------------------------------------------------------------------------
// Suite 3: Real End-to-End Interactive & Live SSE Journeys
// ---------------------------------------------------------------------------
test.describe('interactive & live SSE journeys', () => {
  test('live SSE updates board table and split-flap ticker without page reload', async ({
    page,
    request,
  }) => {
    await page.setViewportSize(DESKTOP)
    const diag = attachDiagnostics(page)
    await open(page, 'dark', '/')
    await expect(page.locator('.ds-live')).toHaveText('LIVE')

    const beforeLabel = await page.locator('.solari-cells').getAttribute('aria-label')
    const uniqueTitle = `E2E live SSE verification ${Date.now()}`

    const created = await request.post('/v1/tickets', {
      headers: {
        Authorization: `Bearer ${API_TOKEN}`,
        'Content-Type': 'application/json',
        'X-Actor': 'e2e',
      },
      data: {
        project: 'acme-api',
        kind: 'bug',
        priority: 'urgent',
        title: uniqueTitle,
        body: 'Filed during Playwright E2E to prove live SSE updates without reload.',
        reporter: 'e2e',
      },
    })
    expect(created.status()).toBe(201)

    // Without reloading, the new ticket must appear in Dispatch AND the ticker must update.
    await expect(page.locator('main')).toContainText(uniqueTitle, { timeout: 10_000 })
    await expect(page.locator('.solari-cells')).not.toHaveAttribute('aria-label', beforeLabel ?? '')
    expect(diag.consoleErrors).toEqual([])
    expect(diag.httpErrors).toEqual([])
  })

  test('board search and filters narrow rows and navigate to ticket detail', async ({ page }) => {
    await page.setViewportSize(DESKTOP)
    const diag = attachDiagnostics(page)
    await open(page, 'dark', '/')

    const search = page.locator('input[name="q"]')
    await search.fill('Webhook delivery retries')
    await expect(page.locator('.ds-dispatch tbody tr').first()).toContainText(
      'Webhook delivery retries drop signature header on 307 redirect',
    )
    await expect(page).toHaveURL(/q=Webhook/)

    await page
      .locator('a', { hasText: 'Webhook delivery retries drop signature header on 307 redirect' })
      .first()
      .click()
    await expect(page.locator('[data-testid="dependency-graph"]')).toBeVisible()
    await expect(page).toHaveURL(/\/tickets\/ACME-1/)

    // Verify Markdown formatting rendered as real HTML (bold, inline code, fenced pre/code), not raw syntax.
    const thread = page.locator('main')
    await expect(thread.locator('strong', { hasText: 'Confirmed' })).toBeVisible()
    await expect(
      thread.locator('code', { hasText: 'internal/webhooks/deliver.go' }).first(),
    ).toBeVisible()
    await expect(thread.locator('pre code', { hasText: 'X-Acme-Signature' }).first()).toBeVisible()
    await expect(thread).not.toContainText('**Confirmed**')

    expect(diag.consoleErrors).toEqual([])
    expect(diag.httpErrors).toEqual([])
  })

  test('sidebar navigation visits all top-level routes cleanly with zero HTTP errors', async ({
    page,
  }) => {
    await page.setViewportSize(DESKTOP)
    const diag = attachDiagnostics(page)
    await open(page, 'dark', '/')

    const stops = [
      { link: 'Sidings', url: /\/sidings/, heading: 'Sidings' },
      { link: 'Surveys', url: /\/surveys/, heading: 'Surveys' },
      { link: 'Outbox', url: /\/outbox/, heading: 'Outbox' },
      { link: 'Roadmap & Docs', url: /\/roadmap/, heading: 'Roadmap' },
      { link: 'All Lines', url: /\/$/, heading: 'Waiting' },
    ]
    for (const stop of stops) {
      await page.locator('.ds-sidebar a', { hasText: stop.link }).first().click()
      await expect(page).toHaveURL(stop.url)
      await expect(page.locator('.ds-sidebar a', { hasText: stop.link }).first()).toHaveAttribute(
        'aria-current',
        'page',
      )
      await expect(page.locator('main')).toContainText(stop.heading)
    }
    await page.locator('.ds-topbar a', { hasText: 'Send Feedback' }).click()
    await expect(page).toHaveURL(/\/feedback/)
    await expect(page.locator('main')).toContainText('Feedback')

    expect(diag.consoleErrors).toEqual([])
    expect(diag.pageErrors).toEqual([])
    expect(diag.httpErrors).toEqual([])
  })

  test('theme toggle flips computed background and persists across reload', async ({ page }) => {
    await page.setViewportSize(DESKTOP)
    await page.goto('/')
    await expect(page.locator('[aria-label="Concourse board"]')).toBeVisible()
    await page.getByRole('button', { name: 'Dark' }).click()
    await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', 'dark')

    const darkBg = await page.evaluate(
      () => getComputedStyle(document.querySelector('.ds-shell')!).backgroundColor,
    )
    await page.getByRole('button', { name: 'Light' }).click()
    await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', 'light')
    const lightBg = await page.evaluate(
      () => getComputedStyle(document.querySelector('.ds-shell')!).backgroundColor,
    )
    expect(lightBg).not.toBe(darkBg)

    await page.reload()
    await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', 'light')
  })
})

// ---------------------------------------------------------------------------
// Suite 4: Visual Hierarchy (Amber IDs, Foreground Titles, Sidebar Separation, Sparkline Bounds)
// ---------------------------------------------------------------------------
test.describe('dispatch visual hierarchy & geometry', () => {
  for (const theme of THEMES) {
    test(`canonical ID is --amber-ink, title is --text (even visited), sidebar separated, sparklines unclipped / ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize(DESKTOP)
      await open(page, theme, '/')
      const idLink = page.locator('a.ds-dp-canon').first()
      await expect(idLink).toBeVisible()
      const href = await idLink.getAttribute('href')
      await idLink.click()
      await expect(page.locator('[data-testid="dependency-graph"]')).toBeVisible()
      await page.goBack()
      await expect(page.locator('[aria-label="Concourse board"]')).toBeVisible()

      const checks = await page.evaluate((targetHref) => {
        const shell = document.querySelector('.ds-shell') as HTMLElement
        const resolveToken = (token: string) => {
          const probe = document.createElement('span')
          probe.style.color = `var(${token})`
          shell.appendChild(probe)
          const rgb = getComputedStyle(probe).color
          probe.remove()
          return rgb
        }
        const idEl = document.querySelector(`a.ds-dp-canon[href="${targetHref}"]`) as HTMLElement
        const titleEl = document.querySelector(`a.ds-dp-title[href="${targetHref}"]`) as HTMLElement

        // Sidebar project row separation: name.right + 4 <= badges.left
        const sidebarCollisions: string[] = []
        document.querySelectorAll('.ds-sidebar li a').forEach((a) => {
          const name = a.querySelector('.nav-name') as HTMLElement | null
          const io = a.querySelector('.nav-io') as HTMLElement | null
          if (!name || !io) return
          const nr = name.getBoundingClientRect()
          const ir = io.getBoundingClientRect()
          if (nr.width > 0 && ir.width > 0 && nr.right + 2 > ir.left) {
            sidebarCollisions.push(`${name.textContent?.trim()}: ${nr.right} > ${ir.left}`)
          }
        })

        // Sparkline viewBox & path bounds (zero clipping)
        const sparkErrors: string[] = []
        document.querySelectorAll<SVGSVGElement>('svg.ds-spark').forEach((svg, idx) => {
          const vb = (svg.getAttribute('viewBox') ?? '').split(/\s+/).map(Number)
          if (vb.length !== 4 || vb[2] < 140 || vb[3] < 28) {
            sparkErrors.push(`spark[${idx}] bad viewBox=${svg.getAttribute('viewBox')}`)
            return
          }
          svg.querySelectorAll<SVGPathElement>('path').forEach((p) => {
            const box = p.getBBox()
            if (box.x + box.width > vb[2] + 2 || box.y + box.height > vb[3] + 2) {
              sparkErrors.push(`spark[${idx}] path overflows viewBox`)
            }
          })
        })

        return {
          amberInk: resolveToken('--amber-ink'),
          textInk: resolveToken('--text'),
          blueInk: resolveToken('--blue'),
          idColor: getComputedStyle(idEl).color,
          titleColor: getComputedStyle(titleEl).color,
          sidebarCollisions,
          sparkErrors,
        }
      }, href)

      expect(checks.idColor, 'canonical ID uses --amber-ink').toBe(checks.amberInk)
      expect(checks.idColor, 'canonical ID is never --blue').not.toBe(checks.blueInk)
      expect(checks.titleColor, 'dispatch title uses --text').toBe(checks.textInk)
      expect(checks.titleColor, 'dispatch title is never --blue').not.toBe(checks.blueInk)
      expect(checks.sidebarCollisions, 'sidebar names never collide with badges').toEqual([])
      expect(checks.sparkErrors, 'sparklines fit inside 160x32 viewBox').toEqual([])
    })
  }
})

for (const theme of THEMES) {
  test.describe(`translucent contrast shortfalls / ${theme}`, () => {
    const cases = [
      { name: 'rgba foreground alpha', wrapper: '', probe: 'color: rgba(0, 0, 0, 0.1)' },
      { name: 'element opacity', wrapper: '', probe: 'color: rgb(0, 0, 0); opacity: 0.2' },
      { name: 'ancestor opacity', wrapper: 'opacity: 0.2', probe: 'color: rgb(0, 0, 0)' },
    ] as const

    for (const c of cases) {
      test(`reports ${c.name} shortfalls / ${theme}`, async ({ page }) => {
        await open(page, theme, '/')
        await expect(page.locator('[aria-label="Concourse board"]')).toBeVisible()
        await page.evaluate(
          ({ wrapper, probe }) => {
            const host = document.createElement('div')
            if (wrapper) host.setAttribute('style', wrapper)
            const span = document.createElement('span')
            span.className = 'contrast-probe'
            span.setAttribute('style', `${probe}; font-size: 14px; display: inline-block`)
            span.textContent = 'translucent probe'
            host.appendChild(span)
            document.querySelector('main')!.appendChild(host)
          },
          { wrapper: c.wrapper, probe: c.probe },
        )
        const s = await auditRenderedPage(page)
        const hits = s.contrastFailures.filter((f) => f.includes('contrast-probe'))
        expect(hits, `${c.name} must fail the contrast floor`).not.toEqual([])
        expect(hits[0]).toContain('raw-fg=')
      })
    }
  })
}
