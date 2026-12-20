// Pure CSS color, compositing, and WCAG 2.2 contrast helpers for the E2E contrast floor and its unit tests.
// Never imported by src/main.tsx or any production module: it stays out of the production bundle.

export type RGBA = [number, number, number, number]

// The opaque white canvas that every composited result is finally placed on.
export const CANVAS: RGBA = [255, 255, 255, 1]

export interface Layer {
  bg: string
  opacity: number
}

const clamp01 = (v: number) => Math.min(1, Math.max(0, v))

// Parses a computed or authored rgb()/rgba() color. Supports comma and space syntax, slash-separated
// alpha, and percentage alpha, with alpha clamped to [0, 1]. Throws on anything else so a bad color
// fails loudly instead of silently becoming transparent.
export function parseRGBA(input: string): RGBA {
  const m = input.trim().match(/^rgba?\(\s*([^)]+?)\s*\)$/i)
  if (!m) throw new Error(`unsupported CSS color: ${input}`)
  const body = m[1]
  let channels: string[]
  let alphaText: string | undefined
  if (body.includes('/')) {
    const [rgb, a] = body.split('/')
    channels = rgb
      .trim()
      .split(/[\s,]+/)
      .filter(Boolean)
    alphaText = a.trim()
  } else {
    const parts = body.split(/[\s,]+/).filter(Boolean)
    channels = parts.slice(0, 3)
    alphaText = parts.length > 3 ? parts[3] : undefined
  }
  if (channels.length !== 3) throw new Error(`unsupported CSS color: ${input}`)
  const [r, g, b] = channels.map((c) => {
    const n = Number(c)
    if (!Number.isFinite(n)) throw new Error(`unsupported CSS color: ${input}`)
    return n
  })
  let a = 1
  if (alphaText !== undefined) {
    const isPercent = alphaText.endsWith('%')
    const n = Number(isPercent ? alphaText.slice(0, -1) : alphaText)
    if (!Number.isFinite(n)) throw new Error(`unsupported CSS color: ${input}`)
    a = clamp01(isPercent ? n / 100 : n)
  }
  return [r, g, b, a]
}

// Straight-alpha Porter-Duff "source over": src is composited over dst.
export function sourceOver(src: RGBA, dst: RGBA): RGBA {
  const [sr, sg, sb, sa] = src
  const [dr, dg, db, da] = dst
  const outA = sa + da * (1 - sa)
  if (outA === 0) return [0, 0, 0, 0]
  const mix = (s: number, d: number) => (s * sa + d * da * (1 - sa)) / outA
  return [mix(sr, dr), mix(sg, dg), mix(sb, db), outA]
}

// Composites the text color over its ancestor-to-element layer chain and over the opaque canvas.
// `layers` is ordered root-to-element, matching the DOM ancestor chain from the document root down to the
// text element. The walk runs element-first (innermost to outermost). At each element, both accumulators
// (the foreground starting at fgColor, the background starting transparent) are composited over that
// element's backgroundColor, then the group alpha is multiplied by its clamped opacity, which isolates the
// element and its subtree. Finally both accumulators are composited over the opaque canvas.
export function effectiveColors(fgColor: string, layers: Layer[]): { fg: RGBA; bg: RGBA } {
  let fgAcc: RGBA = parseRGBA(fgColor)
  let bgAcc: RGBA = [0, 0, 0, 0]
  for (let i = layers.length - 1; i >= 0; i--) {
    const { bg, opacity } = layers[i]
    const layerBg = parseRGBA(bg)
    const alpha = clamp01(opacity)
    fgAcc = sourceOver(fgAcc, layerBg)
    bgAcc = sourceOver(bgAcc, layerBg)
    fgAcc = [fgAcc[0], fgAcc[1], fgAcc[2], fgAcc[3] * alpha]
    bgAcc = [bgAcc[0], bgAcc[1], bgAcc[2], bgAcc[3] * alpha]
  }
  return {
    fg: sourceOver(fgAcc, CANVAS),
    bg: sourceOver(bgAcc, CANVAS),
  }
}

// WCAG 2.2 relative luminance of an opaque color.
export function relativeLuminance([r, g, b]: RGBA): number {
  const f = (v: number) => {
    const s = v / 255
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4)
  }
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b)
}

// WCAG 2.2 contrast ratio (L1 + 0.05) / (L2 + 0.05), with L1 the lighter color.
export function contrastRatio(fg: RGBA, bg: RGBA): number {
  const [hi, lo] = [relativeLuminance(fg), relativeLuminance(bg)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}
