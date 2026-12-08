import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';

const here = dirname(fileURLToPath(import.meta.url));

// Vite writes its build output into the Go `internal/assets/dist` directory so
// that `//go:embed all:dist` in `internal/assets/assets.go` picks it up.
export default defineConfig({
  plugins: [react()],
  // The dev server forwards API requests to the daemon; changeOrigin makes
  // the Host header one the daemon accepts.
  server: {
    proxy: { '/api': { target: 'http://127.0.0.1:7417', changeOrigin: true } },
  },
  build: {
    outDir: resolve(here, '../internal/assets/dist'),
    emptyOutDir: true,
  },
});
