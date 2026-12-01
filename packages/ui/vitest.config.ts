import { defineConfig } from 'vitest/config'

export default defineConfig({
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    // Keep CI/dev boxes calm: the suite is small, two workers are plenty.
    maxWorkers: 2,
  },
})
