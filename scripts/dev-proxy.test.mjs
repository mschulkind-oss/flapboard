import { test } from 'node:test';
import assert from 'node:assert/strict';
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { spawnSync } from 'node:child_process';

test('just dev sends the public PORT to Vite and keeps Go on an internal port', () => {
  const dir = mkdtempSync(join(tmpdir(), 'flapboard-dev-proxy-'));
  try {
    copyFileSync(new URL('../Justfile', import.meta.url), join(dir, 'Justfile'));
    mkdirSync(join(dir, '.dev-store/store'), { recursive: true });
    writeFileSync(join(dir, '.dev-store/config.yaml'), '');
    mkdirSync(join(dir, 'bin'));
    writeFileSync(join(dir, 'bin/overmind'), '#!/bin/sh\nprintf "%s\\n" "$PORT" "$FLAPBOARD_BIND" "$FLAPBOARD_BACKEND" "$FLAPBOARD_FRONTEND_HOST" "$*"\n', { mode: 0o755 });
    const env = { ...process.env, PATH: `${join(dir, 'bin')}:${process.env.PATH}`, PORT: '18444' };
    delete env.FLAPBOARD_BIND;
    delete env.FLAPBOARD_BACKEND;
    const result = spawnSync('just', ['dev'], { cwd: dir, env, encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout, '18444\n127.0.0.1:8313\nhttp://127.0.0.1:8313\n0.0.0.0\nstart --no-port\n');
    const vite = readFileSync(new URL('../frontend/vite.config.ts', import.meta.url), 'utf8');
    assert.match(vite, /port: Number\(process\.env\.PORT \?\? 8312\)/);
    assert.match(vite, /strictPort: true/);
    assert.match(vite, /'\/v1': backend/);
    assert.match(vite, /'\/ui': backend/);
    const procfile = readFileSync(new URL('../Procfile', import.meta.url), 'utf8');
    assert.match(procfile, /FLAPBOARD_BIND:-127\.0\.0\.1:8313/);
    assert.match(procfile, /frontend: npm run dev -w frontend/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
