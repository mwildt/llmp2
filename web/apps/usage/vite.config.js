import { defineConfig } from 'vite';

export default defineConfig({
  base: '/usage/',
  build: { outDir: 'dist', emptyOutDir: true },
  server: { proxy: { '/api': 'http://localhost:8080' } },
});
