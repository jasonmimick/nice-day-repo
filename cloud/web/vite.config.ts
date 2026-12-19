// SPDX-License-Identifier: Apache-2.0
/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { mockApi } from './mock/plugin.ts'

// `vite --mode mock` serves the console with an in-memory API (mock/), no backend.
// `vite` (dev) proxies API calls to a local `cloud all` on :8080.
export default defineConfig(({ mode }) => ({
  plugins: [react(), ...(mode === 'mock' ? [mockApi()] : [])],
  build: {
    outDir: 'dist',
    sourcemap: false,
    // The Go api serves dist/ with a CSP that forbids inline scripts.
    modulePreload: { polyfill: false },
  },
  server: {
    port: 5173,
    proxy:
      mode === 'mock'
        ? undefined
        : {
            '/api': 'http://localhost:8080',
            '/auth': 'http://localhost:8080',
            '/setup': { target: 'http://localhost:8080', bypass: (req) => (req.method === 'GET' ? req.url : undefined) },
          },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}', 'mock/**/*.test.ts'],
  },
}))
