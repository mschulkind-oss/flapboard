import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { contrastRatio, effectiveColors, type Layer, type RGBA } from '../src/test/contrast'

// Data comes from start-server.sh: `seed-demo` plus two edges: ACME-1 depends on ACME-2, and ACME-3 depends on ACME-1.
const TICKET = 'ACME-1'
const SEEDED_AT = readFileSync(
  new URL('../../.e2e-store/seeded-at', import.meta.url),
  'utf8',
).trim()
const THEMES = ['light', 'dark'] as const
type Theme = (typeof THEMES)[number]

const VIEWS = [
  { name: 'board', path: '/', ready: '[aria-label="Concourse board"]' },
  { name: 'ticket', path: `/tickets/${TICKET}`, ready: '[data-testid="dependency-graph"]' },
  { name: 'outbox', path: '/outbox', ready: '[aria-label="Outbox"]' },
] as const

const MOBILE = { width: 390, height: 844 }

// Opens a view in one theme with the clock frozen at seed time, so relative ages stay stable.
async function open(page: Page, theme: Theme, path: string) {
  await page.clock.setFixedTime(new Date(SEEDED_AT))
  await page.addInitScript((t) => window.localStorage.setItem('flapboard-theme', t), theme)
  const answered = page.waitForResponse((r) => r.url().includes('/v1/ui/') && r.ok())
  await page.goto(path)
  await answered
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
  await expect(page.locator('.ds-shell')).toHaveAttribute('data-theme', theme)
}

// Computed-style checks that run in the browser. Colors come from the rendered page, never from hex literals.
async function readStyles(page: Page) {
  const raw = await page.evaluate(() => {
    const visible = (el: Element) => {
      const r = el.getBoundingClientRect()
      return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== 'hidden'
    }
    const shell = document.querySelector('.ds-shell') as HTMLElement
    const shellFont = getComputedStyle(shell).fontFamily

    // Token colors resolved on .ds-shell (per theme), normalized to computed rgb() strings via a probe.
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

    // Each checked text element carries its color, size, muted flag, and root-to-element layer chain.
    // Contrast is composited in Node from the shared helper, so the browser never does its own math.
    const texts: Array<{
      label: string
      color: string
      size: number
      bold: boolean
      muted: boolean
      layers: Layer[]
    }> = []
    const textRoots = Array.from(document.querySelectorAll('.ds-topbar, header, main'))
    for (const root of textRoots) {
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

    const controls = Array.from(
      shell.querySelectorAll<HTMLElement>('button, input, select, textarea'),
    ).filter((el) => visible(el))
    const controlFaceFailures = controls
      .filter((el) => getComputedStyle(el).fontFamily !== shellFont)
      .map(
        (el) =>
          `${el.tagName.toLowerCase()}.${String(el.className)} font=${getComputedStyle(el).fontFamily}`,
      )

    const colorFailures: string[] = []
    for (const el of controls) {
      const cs = getComputedStyle(el)
      const tag = el.tagName.toLowerCase()
      const label = `${tag}.${String(el.className)} "${(el.textContent ?? '').trim().slice(0, 24)}"`
      if (tag === 'button') {
        // Buttons resolve to token colors (transparent is allowed for background and border only).
        for (const [prop, v] of [
          ['background-color', cs.backgroundColor],
          ['color', cs.color],
          ['border-color', cs.borderColor],
        ] as const) {
          const ok = tokenSet.has(v) || (prop !== 'color' && v === 'rgba(0, 0, 0, 0)')
          if (!ok) colorFailures.push(`${label} ${prop}=${v} is not a theme token`)
        }
      } else {
        // Text inputs, selects and textareas take the panel, text and strong-border tokens.
        const want: Array<[string, string, string]> = [
          ['background-color', cs.backgroundColor, tokens['--panel']],
          ['color', cs.color, tokens['--text']],
          ['border-color', cs.borderColor, tokens['--border-strong']],
        ]
        for (const [prop, got, expected] of want) {
          if (got !== expected) colorFailures.push(`${label} ${prop}=${got} expected ${expected}`)
        }
      }
    }

    const logo = document.querySelector('.ds-logo') as HTMLElement | null
    const icon = document.querySelector('.ds-brand-icon') as HTMLElement | null
    const tiles = Array.from(document.querySelectorAll('.ds-flap')).map((t) =>
      (t.textContent ?? '').trim(),
    )

    return {
      shellFont,
      texts,
      controlCount: controls.length,
      controlFaceFailures,
      controlColorFailures: colorFailures,
      overflow: {
        scrollWidth: document.documentElement.scrollWidth,
        clientWidth: document.documentElement.clientWidth,
      },
      logo: {
        visible: !!logo && visible(logo),
        label: logo?.getAttribute('aria-label') ?? null,
        iconVisible: !!icon && visible(icon),
        word: tiles.join(''),
      },
      graphInMain: (() => {
        const graph = document.querySelector('[data-testid="dependency-graph"]')
        const main = document.querySelector('main.ds-main')
        if (!graph || !main) return null
        const g = graph.getBoundingClientRect()
        const m = main.getBoundingClientRect()
        return g.left >= m.left && g.right <= m.right
      })(),
    }
  })

  // DESIGN.md §2: 3:1 for large text, --muted annotations (resolved from .ds-shell) and sub-13px chrome; 4.5:1 otherwise.
  // Foreground alpha and element/ancestor opacity are composited onto the effective background before the ratio.
  const contrastFailures: string[] = []
  for (const t of raw.texts) {
    const large = t.size >= 24 || (t.size >= 18.66 && t.bold)
    const floor = large || t.muted || t.size < 13 ? 3 : 4.5
    const eff = effectiveColors(t.color, t.layers)
    const r = contrastRatio(eff.fg, eff.bg)
    if (r < floor) {
      const faded = t.layers.filter((l) => l.opacity < 1).map((l) => l.opacity)
      const translucent = parseAlpha(t.color) < 1 || faded.length > 0
      const detail = translucent ? ` raw-fg=${t.color} opacity=[${faded.join(', ')}]` : ''
      contrastFailures.push(
        `${t.label} fg=rgb(${rgbText(eff.fg)}) bg=rgb(${rgbText(eff.bg)}) ratio=${r.toFixed(2)} floor=${floor}${detail}`,
      )
    }
  }
  return { ...raw, textChecked: raw.texts.length, contrastFailures }
}

function parseAlpha(color: string): number {
  const p = color
    .match(/rgba?\(([^)]+)\)/)?.[1]
    .split(/[\s,/]+/)
    .filter(Boolean)
  return p && p.length > 3 ? Number(p[3]) : 1
}

function rgbText([r, g, b]: RGBA): string {
  return [r, g, b].map((v) => Math.round(v)).join(', ')
}

for (const theme of THEMES) {
  for (const view of VIEWS) {
    test.describe(`${view.name} / ${theme}`, () => {
      test('computed styles, contrast, brand, and layout', async ({ page }) => {
        await open(page, theme, view.path)
        await expect(page.locator(view.ready).first()).toBeVisible()
        const s = await readStyles(page)
        expect(s.contrastFailures, 'contrast floor (WCAG 2.2 AA)').toEqual([])
        expect(s.controlFaceFailures, 'buttons and inputs use the design font').toEqual([])
        expect(s.controlColorFailures, 'buttons and inputs use theme token colors').toEqual([])
        expect(s.overflow.scrollWidth, 'no horizontal overflow at 1440x900').toBeLessThanOrEqual(
          s.overflow.clientWidth,
        )
        expect(s.logo.visible).toBe(true)
        expect(s.logo.label).toBe('Flapboard — Concourse')
        expect(s.logo.iconVisible).toBe(true)
        expect(s.logo.word).toBe('FLAPBOARD')
        if (view.name === 'ticket') {
          expect(s.graphInMain, 'dependency graph inside main column').toBe(true)
          const graph = page.locator('[data-testid="dependency-graph"]')
          await expect(graph).toContainText('Depends on')
          await expect(graph).toContainText('Blocks')
        }
        // Real-browser regressions: live SSE, full-width tables, styled sparklines, non-overlapping nav badges, styled outbox rows.
        if (view.name === 'board' || view.name === 'ticket') {
          await expect(page.locator('.ds-live')).toHaveText('LIVE')
        }
        const structural = await page.evaluate(() => {
          const tableFailures: string[] = []
          for (const tbl of Array.from(document.querySelectorAll<HTMLElement>('.ds-band-body .dense-table'))) {
            const body = tbl.closest('.ds-band-body') as HTMLElement | null
            if (!body) continue
            const bw = body.clientWidth - parseFloat(getComputedStyle(body).paddingLeft) - parseFloat(getComputedStyle(body).paddingRight)
            if (bw > 0 && tbl.getBoundingClientRect().width < bw * 0.9) {
              tableFailures.push(`table "${tbl.querySelector('caption')?.textContent}" width=${Math.round(tbl.getBoundingClientRect().width)} < 90% of ${Math.round(bw)}`)
            }
          }
          const navOverlaps: string[] = []
          for (const li of Array.from(document.querySelectorAll<HTMLElement>('.ds-sidebar li'))) {
            const a = li.querySelector('a')
            const count = li.querySelector('.ds-nav-count')
            if (!a || !count) continue
            const ar = a.getBoundingClientRect()
            const cr = count.getBoundingClientRect()
            if (ar.right > cr.left + 0.5) {
              navOverlaps.push(`${a.textContent?.trim()}: link.right=${ar.right.toFixed(1)} > count.left=${cr.left.toFixed(1)}`)
            }
          }
          const sparkFailures: string[] = []
          for (const area of Array.from(document.querySelectorAll<SVGPathElement>('.ds-spark-area'))) {
            const fill = getComputedStyle(area).fill
            if (fill === 'rgb(0, 0, 0)' || fill === 'none') {
              sparkFailures.push(`spark-area fill=${fill}`)
            }
          }
          for (const line of Array.from(document.querySelectorAll<SVGPathElement>('.ds-spark-line'))) {
            const cs = getComputedStyle(line)
            if (cs.fill !== 'none' || cs.stroke === 'none') {
              sparkFailures.push(`spark-line fill=${cs.fill} stroke=${cs.stroke}`)
            }
          }
          const outboxEmptyUnstyled = Array.from(
            document.querySelectorAll<HTMLElement>('.outbox-gate-empty'),
          ).filter((el) => parseFloat(getComputedStyle(el).borderTopWidth) === 0).length
          return { tableFailures, navOverlaps, sparkFailures, outboxEmptyUnstyled }
        })
        expect(structural.tableFailures, 'tables fill their band width').toEqual([])
        expect(structural.navOverlaps, 'sidebar links do not overlap count badges').toEqual([])
        expect(structural.sparkFailures, 'sparklines styled with theme fill/stroke').toEqual([])
        expect(structural.outboxEmptyUnstyled, 'empty outbox gates have card borders').toBe(0)
      })

      test('no horizontal overflow at 390x844', async ({ page }) => {
        await page.setViewportSize(MOBILE)
        await open(page, theme, view.path)
        await expect(page.locator(view.ready).first()).toBeVisible()
        const s = await readStyles(page)
        expect(s.overflow.scrollWidth, 'no horizontal overflow at 390x844').toBeLessThanOrEqual(
          s.overflow.clientWidth,
        )
      })

      test('visual snapshot', async ({ page }) => {
        await open(page, theme, view.path)
        await expect(page.locator(view.ready).first()).toBeVisible()
        await expect(page).toHaveScreenshot(`${view.name}-${theme}.png`, { fullPage: true })
        if (view.name === 'ticket') {
          await expect(page.locator('[data-testid="dependency-graph"]')).toHaveScreenshot(
            `graph-${theme}.png`,
          )
        }
      })
    })
  }
}

test.describe('visited links', () => {
  for (const theme of THEMES) {
    test(`visited ticket link keeps the theme link color / ${theme}`, async ({ page }) => {
      await open(page, theme, '/')
      // BoardPage links to DisplayID (e.g. /tickets/ACME-1-<slug>), so select by that rendered URL.
      const link = page.locator(`a[href^="/tickets/${TICKET}-"]`).first()
      await expect(link).toBeVisible()
      const href = await link.getAttribute('href')
      await link.click()
      await expect(page.locator(`[data-testid="dependency-graph"]`)).toBeVisible()
      await page.goBack()
      await expect(page.locator('[aria-label="Concourse board"]')).toBeVisible()
      const shot = await page.locator(`a[href="${href}"]`).first().screenshot()
      const dominant = await page.evaluate(async (b64) => {
        const bmp = await createImageBitmap(
          new Blob([Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))], { type: 'image/png' }),
        )
        const c = new OffscreenCanvas(bmp.width, bmp.height)
        const ctx = c.getContext('2d')!
        ctx.drawImage(bmp, 0, 0)
        const px = ctx.getImageData(0, 0, bmp.width, bmp.height).data
        const counts = new Map<string, number>()
        for (let i = 0; i < px.length; i += 4) {
          const k = `${px[i]},${px[i + 1]},${px[i + 2]}`
          counts.set(k, (counts.get(k) ?? 0) + 1)
        }
        const sorted = [...counts.entries()].sort((a, b) => b[1] - a[1])
        // The most common color is the background; the most common other color is the link text.
        const fg = sorted.find(([k]) => k !== sorted[0][0])?.[0] ?? sorted[0][0]
        const blue = getComputedStyle(document.querySelector('.ds-shell')!)
          .getPropertyValue('--blue')
          .trim()
        return { fg: fg.split(',').map(Number), blue, bg: sorted[0][0].split(',').map(Number) }
      }, shot.toString('base64'))
      const hex = dominant.blue.replace('#', '')
      const expected = [0, 2, 4].map((i) => parseInt(hex.slice(i, i + 2), 16))
      const near = (a: number[], b: number[]) => a.every((v, i) => Math.abs(v - b[i]) <= 48)
      expect(near(dominant.fg, [85, 26, 139]), 'not the browser default visited purple').toBe(false)
      expect(near(dominant.fg, expected), `link text near --blue ${dominant.blue}`).toBe(true)
    })
  }
})

// Real-browser regression: translucent text must be composited before the contrast floor is applied.
// Probes are inline-styled nodes appended to the loaded view, so shipped CSS and snapshots are untouched.
for (const theme of THEMES) {
  test.describe(`translucent contrast shortfalls / ${theme}`, () => {
    const cases = [
      { name: 'rgba foreground alpha', wrapper: '', probe: 'color: rgba(0, 0, 0, 0.1)' },
      { name: 'element opacity', wrapper: '', probe: 'color: rgb(0, 0, 0); opacity: 0.2' },
      { name: 'ancestor opacity', wrapper: 'opacity: 0.2', probe: 'color: rgb(0, 0, 0)' },
    ] as const

    for (const c of cases) {
      test(`reports ${c.name} shortfalls in contrastFailures / ${theme}`, async ({ page }) => {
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
        const s = await readStyles(page)
        const hits = s.contrastFailures.filter((f) => f.includes('contrast-probe'))
        expect(hits, `${c.name} must fail the contrast floor`).not.toEqual([])
        expect(hits[0]).toContain('raw-fg=')
      })
    }
  })
}
