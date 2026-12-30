import { describe, expect, it } from 'vitest'
import { safeExternalHref } from './safeUrl'

describe('safeExternalHref', () => {
  it('passes http and https URLs through', () => {
    expect(safeExternalHref('https://github.com/org/repo')).toBe('https://github.com/org/repo')
    expect(safeExternalHref('http://example.com')).toBe('http://example.com')
  })

  it('drops hostile schemes and protocol-relative values', () => {
    for (const bad of [
      'javascript:alert(1)',
      'JAVASCRIPT:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      'vbscript:msgbox(1)',
      '//evil.example/x',
      'ftp://example.com/x',
      '',
      '   ',
      null,
      undefined,
    ]) {
      expect(safeExternalHref(bad as string | null | undefined)).toBeUndefined()
    }
  })
})
