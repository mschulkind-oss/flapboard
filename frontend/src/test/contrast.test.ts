import { describe, expect, it } from 'vitest'
import {
  CANVAS,
  contrastRatio,
  effectiveColors,
  parseRGBA,
  sourceOver,
  type Layer,
} from './contrast'

const WHITE = 'rgb(255, 255, 255)'
const BLACK = 'rgb(0, 0, 0)'
const TRANSPARENT = 'rgba(0, 0, 0, 0)'

// Opaque text-vs-background ratio, the calculation the E2E check used before compositing existed.
const opaqueRatio = (fg: string, bg: string) => contrastRatio(parseRGBA(fg), parseRGBA(bg))

const ratioFor = (fg: string, layers: Layer[]) => {
  const eff = effectiveColors(fg, layers)
  return contrastRatio(eff.fg, eff.bg)
}

describe('parseRGBA', () => {
  it('parses rgb() and rgba() with comma and space syntax', () => {
    expect(parseRGBA('rgb(10, 20, 30)')).toEqual([10, 20, 30, 1])
    expect(parseRGBA('rgba(10, 20, 30, 0.5)')).toEqual([10, 20, 30, 0.5])
    expect(parseRGBA('rgb(10 20 30)')).toEqual([10, 20, 30, 1])
  })

  it('parses slash-separated alpha, including percent alpha', () => {
    expect(parseRGBA('rgb(10 20 30 / 0.25)')).toEqual([10, 20, 30, 0.25])
    expect(parseRGBA('rgb(10 20 30 / 40%)')).toEqual([10, 20, 30, 0.4])
    expect(parseRGBA('rgba(10, 20, 30, 60%)')).toEqual([10, 20, 30, 0.6])
  })

  it('clamps alpha to [0, 1]', () => {
    expect(parseRGBA('rgba(0, 0, 0, 2)')[3]).toBe(1)
    expect(parseRGBA('rgba(0, 0, 0, -1)')[3]).toBe(0)
    expect(parseRGBA('rgb(0 0 0 / 150%)')[3]).toBe(1)
  })

  it('throws on colors it cannot parse instead of treating them as transparent', () => {
    expect(() => parseRGBA('hotpink')).toThrow(/unsupported CSS color/)
  })
})

describe('sourceOver', () => {
  it('composites straight-alpha colors with Porter-Duff source-over', () => {
    expect(sourceOver([0, 0, 0, 0.5], [255, 255, 255, 1])).toEqual([127.5, 127.5, 127.5, 1])
    expect(sourceOver([0, 0, 0, 0], [10, 20, 30, 0.5])).toEqual([10, 20, 30, 0.5])
    expect(sourceOver([0, 0, 0, 0], [0, 0, 0, 0])).toEqual([0, 0, 0, 0])
  })
})

describe('contrast on opaque tokens', () => {
  it('measures canonical dark theme text on the panel surface', () => {
    // DESIGN.md §2 measures --text on --panel at 11.79 in dark.
    expect(ratioFor('rgb(206, 214, 226)', [{ bg: 'rgb(22, 27, 36)', opacity: 1 }])).toBeCloseTo(
      11.79,
      1,
    )
  })

  it('measures canonical light theme text on the panel surface', () => {
    // DESIGN.md §2 measures --text on --panel at 14.68 in light.
    expect(ratioFor('rgb(31, 36, 45)', [{ bg: 'rgb(250, 248, 244)', opacity: 1 }])).toBeCloseTo(
      14.68,
      1,
    )
  })

  it('matches the WCAG contrast of black on white', () => {
    expect(opaqueRatio(BLACK, WHITE)).toBeCloseTo(21, 5)
  })
})

describe('translucent foreground', () => {
  it('composites rgba() text over its background, catching a shortfall the opaque calculation misses', () => {
    const layers: Layer[] = [{ bg: WHITE, opacity: 1 }]
    expect(opaqueRatio('rgb(0, 0, 0)', WHITE)).toBeCloseTo(21, 5)
    // 10% black over white is light grey, far below 4.5:1.
    expect(ratioFor('rgba(0, 0, 0, 0.1)', layers)).toBeLessThan(2)
  })

  it('treats slash alpha and percent alpha the same as rgba() alpha', () => {
    const layers: Layer[] = [{ bg: WHITE, opacity: 1 }]
    const base = ratioFor('rgba(0, 0, 0, 0.5)', layers)
    expect(ratioFor('rgb(0 0 0 / 0.5)', layers)).toBeCloseTo(base, 10)
    expect(ratioFor('rgb(0 0 0 / 50%)', layers)).toBeCloseTo(base, 10)
  })

  it('keeps a fully opaque foreground unchanged by compositing', () => {
    const layers: Layer[] = [{ bg: WHITE, opacity: 1 }]
    expect(ratioFor('rgb(0, 0, 0)', layers)).toBeCloseTo(21, 5)
  })
})

describe('element opacity isolation groups', () => {
  it('fades an opaque-looking text element with opacity < 1 onto its backdrop', () => {
    // Black text over a transparent element inside a white page: opacity 0.2 makes the text light grey.
    const layers: Layer[] = [
      { bg: WHITE, opacity: 1 },
      { bg: TRANSPARENT, opacity: 0.2 },
    ]
    expect(opaqueRatio(BLACK, WHITE)).toBeCloseTo(21, 5)
    expect(ratioFor(BLACK, layers)).toBeLessThan(2)
  })

  it('fades an opaque background along with the text when the element itself has opacity < 1', () => {
    // Opaque dark chip (text white) at opacity 0.5 over white: both colors blend toward white, so the ratio shrinks.
    const layers: Layer[] = [
      { bg: WHITE, opacity: 1 },
      { bg: 'rgb(0, 0, 0)', opacity: 0.5 },
    ]
    const ratio = ratioFor('rgb(255, 255, 255)', layers)
    expect(ratio).toBeLessThan(21)
    expect(ratio).toBeGreaterThan(1)
  })
})

describe('ancestor opacity isolation groups', () => {
  it('fades transparent-background children through an ancestor with opacity < 1', () => {
    const layers: Layer[] = [
      { bg: WHITE, opacity: 1 },
      { bg: TRANSPARENT, opacity: 0.2 },
      { bg: TRANSPARENT, opacity: 1 },
    ]
    expect(ratioFor(BLACK, layers)).toBeLessThan(2)
  })

  it('fades opaque-background children through an ancestor with opacity < 1 over an outer backdrop', () => {
    // Opaque black child inside a half-faded wrapper over a white page: the child shows as grey.
    const layers: Layer[] = [
      { bg: WHITE, opacity: 1 },
      { bg: TRANSPARENT, opacity: 0.5 },
      { bg: BLACK, opacity: 1 },
    ]
    const eff = effectiveColors('rgb(255, 255, 255)', layers)
    // The child's black is blended 50% toward the white backdrop, so the background is 128 grey.
    // White text inside the child group is faded with it but still lands on white.
    expect(eff.bg[0]).toBeCloseTo(127.5, 5)
    expect(eff.fg[0]).toBeCloseTo(255, 5)
  })
})

describe('stacked translucent backgrounds', () => {
  it('composites --head-bg over --panel before measuring the dark theme text', () => {
    // --head-bg (rgba(0,0,0,0.24)) over --panel (#161b24) is darker than the panel alone.
    const layers: Layer[] = [
      { bg: 'rgb(22, 27, 36)', opacity: 1 },
      { bg: 'rgba(0, 0, 0, 0.24)', opacity: 1 },
    ]
    const eff = effectiveColors('rgb(206, 214, 226)', layers)
    expect(eff.bg[0]).toBeCloseTo(22 * 0.76, 5)
    expect(eff.bg[2]).toBeCloseTo(36 * 0.76, 5)
    expect(contrastRatio(eff.fg, eff.bg)).toBeGreaterThan(
      opaqueRatio('rgb(206, 214, 226)', 'rgb(22, 27, 36)'),
    )
  })

  it('accumulates alpha over the opaque canvas', () => {
    const eff = effectiveColors(TRANSPARENT, [{ bg: 'rgba(0, 0, 0, 0.5)', opacity: 1 }])
    expect(eff.bg).toEqual(sourceOver([0, 0, 0, 0.5], CANVAS))
  })
})

describe('fully transparent text', () => {
  it('yields 1.0 for rgba(..., 0) foreground', () => {
    const layers: Layer[] = [{ bg: 'rgb(22, 27, 36)', opacity: 1 }]
    expect(ratioFor('rgba(206, 214, 226, 0)', layers)).toBeCloseTo(1, 10)
  })

  it('yields 1.0 for opacity: 0 on the text element', () => {
    const layers: Layer[] = [
      { bg: WHITE, opacity: 1 },
      { bg: TRANSPARENT, opacity: 0 },
    ]
    expect(ratioFor(BLACK, layers)).toBeCloseTo(1, 10)
  })
})
