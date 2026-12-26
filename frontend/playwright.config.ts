import { defineConfig } from '@playwright/test'

// Real-browser checks. Run only through `just e2e`, which executes this config inside the
// pinned mcr.microsoft.com/playwright image so visual snapshots match across machines.
export const E2E_PORT = Number(process.env.FLAPBOARD_E2E_PORT ?? 8317)

export default defineConfig({
  testDir: './e2e',
  forbidOnly: true,
  retries: 0,
  workers: 1,
  reporter: [['list'], ['html', { open: 'never' }]],
  outputDir: 'test-results',
  use: {
    // localhost, not 127.0.0.1: the human login cookie is host-scoped and browser page loads on
    // the loopback IP are canonicalized to localhost, so the signed-in session must live there.
    baseURL: `http://localhost:${E2E_PORT}`,
    browserName: 'chromium',
    viewport: { width: 1440, height: 900 },
  },
  webServer: {
    command: 'sh e2e/start-server.sh',
    url: `http://127.0.0.1:${E2E_PORT}/v1/health`,
    reuseExistingServer: false,
    timeout: 120_000,
  },
})
