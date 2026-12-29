import { defineConfig } from '@playwright/test';

// Several people at work at the same time: NOVA_E2E_PORT=5301 npm run test:e2e
const port = process.env['NOVA_E2E_PORT'] ?? '5199';
const url = `http://127.0.0.1:${port}`;

export default defineConfig({
  testDir: 'e2e',
  timeout: 30_000,
  retries: 0,
  reporter: 'line',
  use: { baseURL: url, viewport: { width: 1280, height: 800 }, reducedMotion: 'reduce', colorScheme: 'light' },
  webServer: { command: `npm run dev:mock -- --port ${port}`, url, reuseExistingServer: true, timeout: 90_000 },
});
