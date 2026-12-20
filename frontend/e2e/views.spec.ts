import { readFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'

// Data comes from start-server.sh: `seed-demo` plus two edges: ACME-1 depends on ACME-2, and ACME-3 depends on ACME-1.
const TICKET = 'ACME-1'
const SEEDED_AT = readFileSync(new URL('../../.e2e-store/seeded-at', import.meta.url), 'utf8').trim()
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
  return page.evaluate(() => {
    type RGBA = [number, number, number, number]
    const parse = (c: string): RGBA => {
      const m = c.match(/rgba?\(([^)]+)\)/)
      if (!m) return [0, 0, 0, 0]
      const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number)
      return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1]
    }
    const lum = ([r, g, b]: RGBA) => {
      const f = (v: number) => {
        const s = v / 255
        return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4)
      }
      return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b)
    }
    const ratio = (a: RGBA, b: RGBA) => {
      const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x)
      return (hi + 0.05) / (lo + 0.05)
    }
    // Composite background layers from the root down to the element; transparent layers add nothing.
    const effectiveBg = (el: Element): RGBA => {
      const chain: Element[] = []
      for (let e: Element | null = el; e; e = e.parentElement) chain.unshift(e)
      let base: RGBA = [255, 255, 255, 1]
      for (const e of chain) {
        const [r, g, b, a] = parse(getComputedStyle(e).backgroundColor)
        if (a > 0) base = [r * a + base[0] * (1 - a), g * a + base[1] * (1 - a), b * a + base[2] * (1 - a), 1]
      }
      return base
    }
    const visible = (el: Element) => {
      const r = el.getBoundingClientRect()
      return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== 'hidden'
    }
    const shell = document.querySelector('.ds-shell') as HTMLElement
    const shellFont = getComputedStyle(shell).fontFamily

    // Token colors resolved on .ds-shell (per theme), normalized to computed rgb() strings via a probe.
    const tokenNames = [
      '--bg', '--sidebar-bg', '--panel', '--panel-alt', '--border', '--border-strong', '--text',
      '--text-secondary', '--muted', '--amber', '--amber-ink', '--green', '--blue', '--purple',
      '--teal', '--red', '--chip-bg', '--head-bg', '--code-bg', '--label-bg', '--label-text', '--btn-ink',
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

    const contrastFailures: string[] = []
    let textChecked = 0
    const textRoots = Array.from(document.querySelectorAll('.ds-topbar, header, main'))
    for (const root of textRoots) {
      for (const el of Array.from(root.querySelectorAll('*'))) {
        const hasText = Array.from(el.childNodes).some(
          (n) => n.nodeType === Node.TEXT_NODE && (n.textContent ?? '').trim() !== '',
        )
        if (!hasText || !visible(el)) continue
        if (el.closest('[aria-hidden="true"]') || (el as HTMLButtonElement).disabled) continue
        const cs = getComputedStyle(el)
        const size = parseFloat(cs.fontSize)
        const bold = Number(cs.fontWeight) >= 700
        // DESIGN.md §2: 3:1 for large text, --muted annotations (resolved from .ds-shell) and sub-13px chrome; 4.5:1 otherwise.
        const large = size >= 24 || (size >= 18.66 && bold)
        const muted = cs.color === tokens['--muted']
        const floor = large || muted || size < 13 ? 3 : 4.5
        const fg = parse(cs.color)
        const bg = effectiveBg(el)
        const r = ratio([fg[0], fg[1], fg[2], 1], bg)
        textChecked++
        if (r < floor) {
          contrastFailures.push(
            `${el.tagName.toLowerCase()}.${String(el.className)} "${(el.textContent ?? '').trim().slice(0, 30)}" ` +
              `fg=${cs.color} bg=rgb(${bg.slice(0, 3).map(Math.round).join(', ')}) ratio=${r.toFixed(2)} floor=${floor}`,
          )
        }
      }
    }

    const controls = Array.from(
      shell.querySelectorAll<HTMLElement>('button, input, select, textarea'),
    ).filter((el) => visible(el))
    const controlFaceFailures = controls
      .filter((el) => getComputedStyle(el).fontFamily !== shellFont)
      .map((el) => `${el.tagName.toLowerCase()}.${String(el.className)} font=${getComputedStyle(el).fontFamily}`)

    const colorFailures: string[] = []
    for (const el of controls) {
      const cs = getComputedStyle(el)
      const tag = el.tagName.toLowerCase()
      const label = `${tag}.${String(el.className)} "${(el.textContent ?? '').trim().slice(0, 24)}"`
      if (tag === 'button') {
        // Buttons resolve to token colors (transparent is allowed for background and border only).
        for (const [prop, v] of [['background-color', cs.backgroundColor], ['color', cs.color], ['border-color', cs.borderColor]] as const) {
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
    const tiles = Array.from(document.querySelectorAll('.ds-flap')).map((t) => (t.textContent ?? '').trim())

    return {
      shellFont,
      textChecked,
      contrastFailures,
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
        expect(s.overflow.scrollWidth, 'no horizontal overflow at 1440x900').toBeLessThanOrEqual(s.overflow.clientWidth)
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
      })

      test('no horizontal overflow at 390x844', async ({ page }) => {
        await page.setViewportSize(MOBILE)
        await open(page, theme, view.path)
        await expect(page.locator(view.ready).first()).toBeVisible()
        const s = await readStyles(page)
        expect(s.overflow.scrollWidth, 'no horizontal overflow at 390x844').toBeLessThanOrEqual(s.overflow.clientWidth)
      })

      test('visual snapshot', async ({ page }) => {
        await open(page, theme, view.path)
        await expect(page.locator(view.ready).first()).toBeVisible()
        await expect(page).toHaveScreenshot(`${view.name}-${theme}.png`, { fullPage: true })
        if (view.name === 'ticket') {
          await expect(page.locator('[data-testid="dependency-graph"]')).toHaveScreenshot(`graph-${theme}.png`)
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
        const blue = getComputedStyle(document.querySelector('.ds-shell')!).getPropertyValue('--blue').trim()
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
