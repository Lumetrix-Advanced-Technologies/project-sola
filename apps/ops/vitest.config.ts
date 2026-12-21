import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

// ../../deploy/web: the web security headers of all three apps (no workspace of its own; kb/runbooks/web-hosting.md)

export default defineConfig({
  plugins: [react()],
  test: {
    environment: 'jsdom',
    setupFiles: ['../../packages/ui/src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}', '../../deploy/web/**/*.test.ts'],
    maxWorkers: 2,
  },
})
