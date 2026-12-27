import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import path from 'node:path';

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
      '@design': path.resolve(__dirname, '../design'),
    },
  },
  // ?raw imports from ui/ (assets/js), as in vite.config.ts.
  server: { fs: { allow: ['..'] } },
  test: {
    // Dates read as a reader in UTC sees them; day.test.ts covers other zones.
    env: { TZ: 'UTC' },
    environment: 'jsdom',
    setupFiles: ['./vitest.setup.ts'],
    globals: true,
  },
});
