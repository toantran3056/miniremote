import { resolve } from 'node:path';
import preact from '@preact/preset-vite';
import { defineConfig } from 'vite';

export default defineConfig({
  base: './',
  plugins: [preact()],
  build: {
    rollupOptions: {
      input: {
        main: resolve(import.meta.dirname, 'index.html'),
        viewer: resolve(import.meta.dirname, 'viewer.html'),
        debugSignal: resolve(import.meta.dirname, 'debug-signal.html'),
        debugRtc: resolve(import.meta.dirname, 'debug-rtc.html'),
      },
    },
  },
});
