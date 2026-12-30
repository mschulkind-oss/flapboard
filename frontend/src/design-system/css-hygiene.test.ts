import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative, resolve, sep } from 'node:path'
import process from 'node:process'
import { describe, expect, it } from 'vitest'

// Static CSS <-> TSX and var(--token) hygiene over frontend/src. Fails on dead
// class selectors, undefined class names, and var(--token) references with no
// matching custom-property definition. Vitest runs with frontend/ as cwd.

// Raw contents of every source file under frontend/src, keyed by path relative to src/.
const SRC = resolve(process.cwd(), 'src')
if (!existsSync(join(SRC, 'design-system', 'tokens.css'))) {
  throw new Error(`css-hygiene: expected frontend/src under cwd, got ${SRC}`)
}

const walk = (dir: string, out: string[] = []): string[] => {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) walk(full, out)
    else if (/\.(css|ts|tsx)$/.test(name)) out.push(full)
  }
  return out
}

const allFiles = walk(SRC).map((f) => ({
  path: relative(SRC, f).split(sep).join('/'),
  text: readFileSync(f, 'utf8'),
}))

const cssFiles = allFiles.filter((f) => f.path.endsWith('.css'))
const sourceFiles = allFiles.filter(
  (f) => /\.(ts|tsx)$/.test(f.path) && !/\.test\.(ts|tsx)$/.test(f.path),
)

const stripComments = (css: string) => css.replace(/\/\*[\s\S]*?\*\//g, '')

// Class names that appear in selector preludes (text before '{'), not in declarations.
const cssSelectorClasses = (css: string): Set<string> => {
  const found = new Set<string>()
  for (const block of stripComments(css).split('}')) {
    const prelude = block.split('{')[0] ?? ''
    if (prelude.trim().startsWith('@')) continue
    for (const m of prelude.matchAll(/\.(-?[_a-zA-Z][_a-zA-Z0-9-]*)/g)) found.add(m[1]!)
  }
  return found
}

interface ClassUse {
  /** Fully static class names, e.g. `ds-badge` from className="ds-badge". */
  statics: Set<string>
  /** Static prefixes of template-built names, e.g. `prio-` from `prio-${v}`. */
  prefixes: Set<string>
}

// Balanced-brace slice starting at `open` (which must be '{'); returns the index of the matching '}'.
const matchBrace = (src: string, open: number): number => {
  let depth = 0
  for (let i = open; i < src.length; i++) {
    if (src[i] === '{') depth++
    else if (src[i] === '}') {
      depth--
      if (depth === 0) return i
    }
  }
  return src.length - 1
}

const addStaticText = (text: string, use: ClassUse) => {
  for (const raw of text.split(/\s+/)) {
    if (!raw) continue
    if (raw.includes('\u0000')) {
      const prefix = raw.split('\u0000')[0] ?? ''
      if (prefix) use.prefixes.add(prefix)
    } else {
      use.statics.add(raw)
    }
  }
}

// Class names from one className expression: template literals (static text, with each
// ${...} marked), plus quoted literals that are not comparison operands (kind === 'x').
// Quoted literals inside a ${...} interpolation are conditional, not static, so they are
// excluded from the quoted-literal scan (the template is blanked out first).
const TEMPLATE = /`((?:[^`$]|\$(?!\{)|\$\{[^}]*\})*)`/g
const classesInExpr = (expr: string, use: ClassUse) => {
  for (const tpl of expr.matchAll(TEMPLATE)) {
    addStaticText(tpl[1]!.replace(/\$\{[^}]*\}/g, '\u0000'), use)
  }
  const outsideTemplates = expr.replace(TEMPLATE, ' ')
  for (const lit of outsideTemplates.matchAll(/(["'])([^"']*)\1/g)) {
    const before = outsideTemplates.slice(0, lit.index)
    if (/[=!]==?\s*$/.test(before)) continue
    addStaticText(lit[2]!, use)
  }
}

const tsxClassUse = (src: string): ClassUse => {
  const use: ClassUse = { statics: new Set(), prefixes: new Set() }
  for (const m of src.matchAll(/className\s*=\s*/g)) {
    const at = (m.index ?? 0) + m[0].length
    if (src[at] === '{') {
      classesInExpr(src.slice(at, matchBrace(src, at) + 1), use)
    } else if (src[at] === '"' || src[at] === "'") {
      const end = src.indexOf(src[at]!, at + 1)
      addStaticText(src.slice(at + 1, end), use)
    }
  }
  return use
}

const referencedBy = (use: ClassUse, selector: string) =>
  use.statics.has(selector) || [...use.prefixes].some((p) => selector.startsWith(p))

const allUse = (files: { text: string }[]): ClassUse => {
  const merged: ClassUse = { statics: new Set(), prefixes: new Set() }
  for (const f of files) {
    const u = tsxClassUse(f.text)
    for (const c of u.statics) merged.statics.add(c)
    for (const p of u.prefixes) merged.prefixes.add(p)
  }
  return merged
}

const cssDefinedVars = (css: string): Set<string> => {
  const found = new Set<string>()
  for (const m of stripComments(css).matchAll(/(--[_a-zA-Z][_a-zA-Z0-9-]*)\s*:/g)) found.add(m[1]!)
  return found
}

const cssVarRefs = (css: string): Set<string> => {
  const found = new Set<string>()
  for (const m of stripComments(css).matchAll(/var\(\s*(--[_a-zA-Z][_a-zA-Z0-9-]*)/g))
    found.add(m[1]!)
  return found
}

describe('CSS hygiene', () => {
  it('every .ds-* selector in tokens.css is referenced by non-test TSX', () => {
    const tokens = cssFiles.find((f) => f.path === 'design-system/tokens.css')!
    const use = allUse(sourceFiles)
    const dead = [...cssSelectorClasses(tokens.text)]
      .filter((c) => c.startsWith('ds-') && !referencedBy(use, c))
      .sort()
    expect(dead).toEqual([])
  })

  it('every class selector in colocated component/page CSS is referenced by non-test TSX', () => {
    const use = allUse(sourceFiles)
    const dead: string[] = []
    for (const f of cssFiles) {
      if (f.path === 'design-system/tokens.css') continue
      for (const c of cssSelectorClasses(f.text)) {
        if (!referencedBy(use, c)) dead.push(`${f.path}: .${c}`)
      }
    }
    expect(dead.sort()).toEqual([])
  })

  it('every className in non-test TSX has a matching CSS selector', () => {
    const selectors = new Set<string>()
    for (const f of cssFiles) for (const c of cssSelectorClasses(f.text)) selectors.add(c)
    const undefinedClasses: string[] = []
    for (const f of sourceFiles) {
      for (const c of tsxClassUse(f.text).statics) {
        if (!selectors.has(c)) undefinedClasses.push(`${f.path}: ${c}`)
      }
    }
    expect(undefinedClasses.sort()).toEqual([])
  })

  it('every var(--token) reference resolves to a custom property defined in CSS', () => {
    const defined = new Set<string>()
    for (const f of cssFiles) for (const v of cssDefinedVars(f.text)) defined.add(v)
    const undefinedRefs: string[] = []
    for (const f of cssFiles) {
      for (const v of cssVarRefs(f.text)) {
        if (!defined.has(v)) undefinedRefs.push(`${f.path}: var(${v})`)
      }
    }
    expect(undefinedRefs.sort()).toEqual([])
  })
})

// Settled design 11.3 mobile geometry: the 390px topbar toggle is at least 32px tall, and the
// Board flow-window segmented control may wrap instead of forcing horizontal overflow.
describe('mobile geometry budgets (design 11.3)', () => {
  const read = (p: string) => readFileSync(join(SRC, 'design-system', p), 'utf8')

  it('keeps the mobile nav toggle at least 32px tall', () => {
    const shell = read('shell.css')
    const mobile = shell.slice(shell.indexOf('@media (max-width: 860px)'))
    expect(mobile).toMatch(/\.ds-nav-toggle\s*\{[^}]*min-height:\s*32px/)
  })

  it('keeps inline DispatchTable filter chips out of the mobile 28px control rule', () => {
    const shell = read('shell.css')
    const mobile = shell.slice(shell.indexOf('@media (max-width: 860px)'))
    const rule = mobile.match(/([^{}]*)\{[^}]*min-height:\s*28px/)?.[1] ?? ''
    expect(rule).not.toMatch(/\.ds-dp-filter\b/)
    expect(rule).toMatch(/\.ds-topbar-right button/)
    expect(rule).toMatch(/\.ds-filter-chips button/)
  })

  it('tightens mobile topbar spacing without shrinking the nav toggle', () => {
    const shell = read('shell.css')
    const mobile = shell.slice(shell.indexOf('@media (max-width: 860px)'))
    expect(mobile).toMatch(/\.ds-topbar\s*\{[^}]*padding:/)
    expect(mobile).toMatch(/\.ds-nav-toggle\s*\{\s*min-height:\s*32px/)
  })

  it('lets segmented controls wrap at mobile widths', () => {
    const dispatch = read('dispatch.css')
    const mobile = dispatch.slice(dispatch.indexOf('@media (max-width: 860px)'))
    expect(mobile).toMatch(/\.ds-seg\s*\{[^}]*flex-wrap:\s*wrap/)
  })
})

// PR-21 (design 11.7.2): DispatchTable desktop metadata tracks are bounded so the flexible
// DISPATCH title track keeps its share; the canonical ID stays unclipped.
describe('dispatch desktop title-column budgets (PR-21)', () => {
  const dispatch = readFileSync(join(SRC, 'design-system', 'dispatch.css'), 'utf8')
  const desktop = dispatch.slice(
    dispatch.indexOf('@media (min-width: 861px)'),
    dispatch.indexOf('.ds-dp-time {'),
  )

  it('uses 6px 8px cell padding on the dispatch table', () => {
    expect(dispatch).toMatch(/\.ds-dispatch th,\s*\.ds-dispatch td\s*\{\s*padding:\s*6px 8px;/)
  })

  it('wraps the STATE track within a 140px max-width', () => {
    expect(desktop).toMatch(/\.ds-dispatch td\.ds-dp-state\s*\{[^}]*max-width:\s*140px/)
    expect(desktop).toMatch(
      /\.ds-dispatch td\.ds-dp-state \.state-cluster\s*\{[^}]*flex-wrap:\s*wrap/,
    )
  })

  it('bounds LINE chips and REPORTER with ellipsis overflow', () => {
    expect(desktop).toMatch(
      /\.ds-dispatch td\.ds-dp-line \.ds-dp-chip\s*\{[^}]*max-width:[^}]*text-overflow:\s*ellipsis/,
    )
    expect(desktop).toMatch(
      /\.ds-dispatch td\.ds-dp-reporter\s*\{[^}]*max-width:[^}]*text-overflow:\s*ellipsis/,
    )
  })

  it('never clips the canonical ID or makes the DISPATCH track fixed-width', () => {
    expect(dispatch).not.toMatch(/\.ds-dp-id\s*\{[^}]*(overflow|max-width|text-overflow)/)
    expect(dispatch).toMatch(/\.ds-dispatch \.ds-dp-dispatch\s*\{\s*width:\s*100%/)
  })
})

// Collision hygiene (AR-8 c2). A "bare" definition is a top-level, non-@media selector whose
// only compound is `.class` (no descendant/child/sibling combinator), so ancestor and
// container-scoped selectors like `.ds-shell a` or `.concourse-page > .ds-page-head` are not
// counted. @media responsive overrides are exempt by design.
interface TopRule {
  selectors: string
  body: string
  inMedia: boolean
}

// Every style rule (top-level or nested in @media), with its prelude and declaration body.
const topLevelRules = (css: string): TopRule[] => {
  const text = stripComments(css)
  const rules: TopRule[] = []
  const stack: { prelude: string; openAt: number; inMedia: boolean; rule: boolean }[] = []
  let start = 0
  for (let i = 0; i < text.length; i++) {
    const ch = text[i]
    if (ch === '{') {
      const prelude = text.slice(start, i).trim().split(/[;}]/).pop()!.trim()
      const inMedia =
        stack.some((f) => f.prelude.startsWith('@media')) || prelude.startsWith('@media')
      stack.push({ prelude, openAt: i, inMedia, rule: !prelude.startsWith('@') })
      start = i + 1
    } else if (ch === '}') {
      const f = stack.pop()
      if (f?.rule)
        rules.push({ selectors: f.prelude, body: text.slice(f.openAt + 1, i), inMedia: f.inMedia })
      start = i + 1
    } else if (ch === ';') {
      start = i + 1
    }
  }
  return rules
}

const bareClasses = (prelude: string): string[] => {
  const out: string[] = []
  for (const raw of prelude.split(',')) {
    const sel = raw.trim().split(/[\s>+~]/)[0] ?? ''
    if (raw.trim() !== sel) continue
    const m = /^\.(-?[_a-zA-Z][_a-zA-Z0-9-]*)/.exec(sel)
    if (m) out.push(m[1]!)
  }
  return out
}

describe('CSS collision hygiene (AR-8 c2)', () => {
  it('no bare top-level class is defined by more than one stylesheet outside @media', () => {
    const owners = new Map<string, Set<string>>()
    for (const f of cssFiles) {
      for (const r of topLevelRules(f.text)) {
        if (r.inMedia) continue
        for (const c of bareClasses(r.selectors)) {
          owners.set(c, (owners.get(c) ?? new Set()).add(f.path))
        }
      }
    }
    const dup = [...owners.entries()]
      .filter(([, files]) => files.size > 1)
      .map(([c, files]) => `.${c}: ${[...files].sort().join(', ')}`)
      .sort()
    expect(dup).toEqual([])
  })
})

// Literal, table-display, and link-sink hygiene (AR-8 c2 b/c/d).
const TABLE_TAG = /(^|[\s,>+~(])(table|thead|tbody|tfoot|tr|td|th)(?![\w-])/
const TABLE_CLASS = /\.(dense-table|ds-dispatch|ds-health|survey-metrics)(?![\w-])/
const DISPLAY_FLEX_GRID_BLOCK = /\bdisplay\s*:\s*(inline-(flex|grid)|flex|grid|block)\b/
const DISPLAY_FLEX_GRID = /\bdisplay\s*:\s*(inline-(flex|grid)|flex|grid)\b/

// Internal targets: static `#` fragments, single-slash app paths (not protocol-relative `//`),
// and templates whose https:// origin is fixed. Everything else must go through a URL guard.
const isGuardedHref = (expr: string): boolean => {
  const e = expr.trim()
  if (/^(safeExternalHref|safeLinkHref)\s*\(/.test(e)) return true
  const quoted = /^(['"`])([\s\S]*)\1$/.exec(e)
  if (!quoted) return false
  const value = quoted[2]!
  const dynamic = value.includes('${')

  // A fragment is allowed only when it is literally present in source. A static app path must
  // establish its first path segment before interpolation; `/${path}` could become `//host`.
  if (value.startsWith('#')) return !dynamic
  if (value.startsWith('/') && !value.startsWith('//')) {
    if (!dynamic) return true
    return /^\/[A-Za-z0-9._~?#-]/.test(value)
  }

  // `https://github.com/${path}` is safe because the authority is fixed. Reject
  // `https://${host}/path`, whose variable can supply a different (or protocol-shaped) origin.
  if (!value.startsWith('https://')) return false
  const authorityEnd = value.slice('https://'.length).search(/[/?#]/)
  const authority =
    authorityEnd < 0
      ? value.slice('https://'.length)
      : value.slice('https://'.length, 'https://'.length + authorityEnd)
  return (
    /^[A-Za-z0-9.-]+(?::[0-9]+)?$/.test(authority) &&
    (!dynamic || value.indexOf('${') > 'https://'.length + authority.length)
  )
}

describe('CSS literal, table-display, and link-sink hygiene (AR-8 c2)', () => {
  it('keeps hardcoded #hex and rgb()/rgba() colors inside tokens.css', () => {
    const offenders: string[] = []
    for (const f of cssFiles) {
      if (f.path === 'design-system/tokens.css') continue
      for (const m of stripComments(f.text).matchAll(/#[0-9a-fA-F]{3,8}\b|\brgba?\([^)]*\)/g)) {
        offenders.push(`${f.path}: ${m[0]}`)
      }
    }
    expect(offenders.sort()).toEqual([])
  })

  it('never sets flex, grid, or block display on table selectors or table classes', () => {
    const offenders: string[] = []
    for (const f of cssFiles) {
      for (const r of topLevelRules(f.text)) {
        // Judge the subject (last compound): `.ds-health .state-link` styles a link, not a table.
        const subject = r.selectors.split(',').map(
          (x) =>
            x
              .trim()
              .split(/[\s>+~]+/)
              .pop() ?? '',
        )
        const isTable = subject.some((c) => TABLE_TAG.test(` ${c}`) || TABLE_CLASS.test(c))
        if (!isTable) continue
        const body = r.body
        if (DISPLAY_FLEX_GRID_BLOCK.test(body) && !r.inMedia) {
          offenders.push(`${f.path}: ${r.selectors}`)
        }
        if (DISPLAY_FLEX_GRID.test(body) && r.inMedia) {
          offenders.push(`${f.path}: ${r.selectors} (flex/grid in @media)`)
        }
      }
    }
    expect(offenders.sort()).toEqual([])
  })

  it('only accepts static or fixed-origin href expressions', () => {
    expect(isGuardedHref("'#section'")).toBe(true)
    expect(isGuardedHref("'/tickets/ACME-1'")).toBe(true)
    expect(isGuardedHref('`/tickets/${encodeURIComponent(id)}`')).toBe(true)
    expect(isGuardedHref('`https://github.com/${path}`')).toBe(true)
    expect(isGuardedHref('`/${path}`')).toBe(false)
    expect(isGuardedHref('`https://${host}/path`')).toBe(false)
  })

  it('guards every dynamic <a href={...}> sink in non-test TSX', () => {
    const offenders: string[] = []
    for (const f of sourceFiles) {
      for (const m of f.text.matchAll(/href=\{/g)) {
        const at = m.index ?? 0
        if (!/<a\s[^<>]*$/.test(f.text.slice(0, at))) continue
        const open = at + 'href='.length
        const expr = f.text.slice(open + 1, matchBrace(f.text, open))
        if (!isGuardedHref(expr)) offenders.push(`${f.path}: href={${expr.trim()}}`)
      }
    }
    expect(offenders.sort()).toEqual([])
  })
})
