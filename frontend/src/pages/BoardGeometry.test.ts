import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import process from 'node:process'
import { describe, expect, it } from 'vitest'

// §11.8 (PR-20): Board desktop vertical geometry. jsdom does not load CSS, so the
// rules are checked against the stylesheet source (Vitest runs with frontend/ as cwd).
const css = readFileSync(resolve(process.cwd(), 'src/pages/instruments.css'), 'utf8')
const departure = readFileSync(resolve(process.cwd(), 'src/design-system/departure.css'), 'utf8')

const ruleBody = (source: string, selector: string): string | undefined => {
  const start = source.indexOf(`${selector} {`)
  if (start < 0) return undefined
  return source.slice(start, source.indexOf('}', start))
}

describe('Board desktop vertical geometry (§11.8)', () => {
  it('drops the departure head bottom margin on Board so it does not stack with the page gap', () => {
    const body = ruleBody(css, '.concourse-page > .ds-page-head')
    expect(body).toBeDefined()
    expect(body).toMatch(/margin-bottom:\s*0\s*;/)
  })

  it('keeps the departure band margin at zero', () => {
    expect(ruleBody(departure, '.ds-departure')).toMatch(/margin:\s*0\s*;/)
  })

  it('keeps the desktop paired instruments split at 1.45fr 1fr', () => {
    expect(css).toMatch(/grid-template-columns:\s*minmax\(0,\s*1\.45fr\)\s*minmax\(0,\s*1fr\)/)
  })
})
