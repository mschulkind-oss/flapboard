import { execSync } from 'node:child_process'
import { defineConfig } from 'vite'
import { configDefaults } from 'vitest/config'
import react from '@vitejs/plugin-react'

function resolveGitCommit(): string {
  if (process.env.FLAPBOARD_BUILD_COMMIT) return process.env.FLAPBOARD_BUILD_COMMIT
  try {
    return execSync('git rev-parse --short HEAD', { stdio: ['ignore', 'pipe', 'ignore'] })
      .toString()
      .trim()
  } catch {
    return 'unknown'
  }
}

const uiCommit = resolveGitCommit()
const uiBuiltAt = process.env.FLAPBOARD_BUILD_TIME ?? new Date().toISOString()

// `vite build` writes to frontend/dist. `just web-sync` mirrors that output
// into web/dist, the directory web/embed.go embeds into the Go binary.
const backend = process.env.FLAPBOARD_BACKEND ?? 'http://127.0.0.1:8313'

export default defineConfig({
  plugins: [react()],
  define: {
    __FLAPBOARD_UI_COMMIT__: JSON.stringify(uiCommit),
    __FLAPBOARD_UI_BUILT_AT__: JSON.stringify(uiBuiltAt),
  },
  cacheDir: '.tmp/vite',
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
  server: {
    host: process.env.FLAPBOARD_FRONTEND_HOST ?? '0.0.0.0',
    port: Number(process.env.PORT ?? 8312),
    strictPort: true,
    proxy: {
      '/v1': backend,
      '/ui': backend,
    },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
    css: false,
    // Playwright specs run under `just e2e`, never under Vitest.
    exclude: [...configDefaults.exclude, 'e2e/**'],
  },
})
