import { defineConfig } from '@playwright/test';

/**
 * Tests against a real NOVA instead of the mock. They need the interface built
 * and two programs:
 *   npm run build
 *   go build -o /tmp/nv-e2e/nova ./cmd/nova
 *   go build -tags novadev -o /tmp/nv-e2e/nova-dev ./cmd/nova
 *   NOVA_BIN=/tmp/nv-e2e npx playwright test -c playwright.real.config.ts
 */
const away = process.env['NOVA_URL'] ? Number(new URL(process.env['NOVA_URL']).port) : 0;
/**
 * The page leads to the previews at the port that the server names, 8444. If the tunnel ends at other ports than on the
 * server, it has to carry the previews at the port behind its own, and the browser is led there: whatever listens at
 * 8444 on this computer is somebody else's.
 */
const led = away && away !== 8443 ? [`--host-resolver-rules=MAP 127.0.0.1:8444 127.0.0.1:${away + 1},MAP localhost:8444 127.0.0.1:${away + 1}`] : [];

export default defineConfig({
  testDir: 'e2e-real',
  timeout: 120_000,
  expect: { timeout: 20_000 },
  retries: 0,
  workers: 1,
  reporter: 'line',
  use: { viewport: { width: 1280, height: 900 }, reducedMotion: 'reduce', colorScheme: 'light', acceptDownloads: true, actionTimeout: 60_000, launchOptions: { args: led } },
});
