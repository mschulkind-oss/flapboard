import { defineConfig } from 'vite'
import { configDefaults } from 'vitest/config'
import react from '@vitejs/plugin-react'

// `vite build` writes to frontend/dist. `just web-sync` mirrors that output
// into web/dist, the directory web/embed.go embeds into the Go binary.
const backend = process.env.FLAPBOARD_BACKEND ?? 'http://127.0.0.1:8312'

export default defineConfig({
  plugins: [react()],
  cacheDir: '.tmp/vite',
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
  server: {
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
