import { defineConfig } from '@playwright/test';

/**
 * Tests against a real NOVA instead of the mock. They need the interface built
 * and two programs:
 *   npm run build
 *   go build -o /tmp/nv-e2e/nova ./cmd/nova
 *   go build -tags novadev -o /tmp/nv-e2e/nova-dev ./cmd/nova
 *   NOVA_BIN=/tmp/nv-e2e npx playwright test -c playwright.real.config.ts
 */
export default defineConfig({
  testDir: 'e2e-real',
  timeout: 120_000,
  expect: { timeout: 20_000 },
  retries: 0,
  workers: 1,
  reporter: 'line',
  use: { viewport: { width: 1280, height: 900 }, reducedMotion: 'reduce', colorScheme: 'light', acceptDownloads: true },
});
