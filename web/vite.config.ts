import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  plugins: [svelte()],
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
