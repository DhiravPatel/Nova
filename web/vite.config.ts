import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vitest/config';
import { appTexts } from './vite.texts.ts';

const root = fileURLToPath(new URL('.', import.meta.url));
const server = process.env['NOVA_SERVER'] ?? 'http://127.0.0.1:8443';

export default defineConfig(({ mode }) => ({
  root,
  plugins: [appTexts(root), react(), tailwindcss()],
  resolve: { alias: { '@': `${root}src` } },
  server: {
    host: '127.0.0.1',
    // The server only accepts its own address as Origin, so the proxy sends it.
    proxy: mode === 'mock' ? undefined : { '/api': { target: server, ws: true, changeOrigin: true, headers: { origin: server } } },
  },
  // No data: fonts and no inline preload code, because the CSP forbids both.
  build: { target: 'es2023', assetsInlineLimit: 0, modulePreload: { polyfill: false }, manifest: true, reportCompressedSize: false },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.{ts,tsx}'],
    setupFiles: ['src/testing/setup.ts'],
    css: false,
    testTimeout: 60_000,
  },
}));
