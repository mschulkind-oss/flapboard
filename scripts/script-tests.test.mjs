import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';

// A test below a subdirectory would be orphaned by the top-level shell glob.
test('check-ci runs every Node script test without orphan tests', () => {
  const justfile = readFileSync(new URL('../Justfile', import.meta.url), 'utf8');
  assert.match(justfile, /^check-ci:.*\bscript-tests\b/m);
  assert.match(justfile, /^script-tests:\n\s+node --test scripts\/\*\.test\.mjs$/m);
  const tests = readdirSync(new URL('.', import.meta.url), { recursive: true })
    .filter(path => path.endsWith('.test.mjs'));
  assert.ok(tests.length > 0);
  assert.deepEqual(tests.filter(path => path.includes('/')), [], 'nested tests are not run by check-ci');
});
