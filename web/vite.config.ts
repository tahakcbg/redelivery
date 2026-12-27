import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  plugins: [svelte()],
  server: {
    fs: { allow: ['..'] },
    proxy: Object.fromEntries(
      ['/source.json', '/trace.json'].map((path) => [
        path,
        { target: 'http://127.0.0.1:4100', changeOrigin: true },
      ]),
    ),
  },
  build: {
    outDir: '../internal/inspector/dist',
    emptyOutDir: false,
    target: 'es2024',
    rolldownOptions: {
      output: {
        entryFileNames: 'assets/inspector.js',
        assetFileNames: 'assets/inspector[extname]',
      },
    },
  },
  test: { include: ['src/**/*.test.ts'] },
});
