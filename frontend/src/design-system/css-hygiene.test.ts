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

  it('lets segmented controls wrap at mobile widths', () => {
    const dispatch = read('dispatch.css')
    const mobile = dispatch.slice(dispatch.indexOf('@media (max-width: 860px)'))
    expect(mobile).toMatch(/\.ds-seg\s*\{[^}]*flex-wrap:\s*wrap/)
  })
})
