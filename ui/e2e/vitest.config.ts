import { defineConfig } from 'vitest/config';

// Unit tests for the Pages Functions' pure modules (functions/_lib).
export default defineConfig({
  test: {
    include: ['unit/**/*.test.ts'],
    environment: 'node',
  },
});
