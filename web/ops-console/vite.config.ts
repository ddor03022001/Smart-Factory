import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      '/api/v1/sites': 'http://localhost:8081',
      '/api/v1/warehouses': 'http://localhost:8081',
      '/api/v1/spatial': 'http://localhost:8081',
      '/api/v1/maps': 'http://localhost:8081',
      '/api': 'http://localhost:8080',
      '/healthz': 'http://localhost:8080',
    },
  },
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts'],
  },
});
