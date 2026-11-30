import { execSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import preact from '@preact/preset-vite';
import { defineConfig, type Plugin } from 'vite';
import { VitePWA } from 'vite-plugin-pwa';

function readAppVersion(): string {
  if (process.env.MR_VERSION?.trim()) return process.env.MR_VERSION.trim();
  try {
    const pkg = JSON.parse(readFileSync(resolve(import.meta.dirname, 'package.json'), 'utf8')) as {
      version?: string;
    };
    if (pkg.version) return pkg.version;
  } catch {
    // ignore
  }
  return '1.2.0';
}

function readGitCommit(): string {
  if (process.env.GITHUB_SHA) return process.env.GITHUB_SHA.slice(0, 7);
  try {
    return execSync('git rev-parse --short HEAD', { stdio: ['ignore', 'pipe', 'ignore'] })
      .toString('utf8')
      .trim();
  } catch {
    return 'local';
  }
}

const appVersion = readAppVersion();
const buildTime = new Date().toISOString();
const gitCommit = readGitCommit();

function emitVersionJsonPlugin(): Plugin {
  return {
    name: 'miniremote-emit-version-json',
    closeBundle() {
      const outPath = resolve(import.meta.dirname, 'dist', 'version.json');
      const payload = JSON.stringify({ version: appVersion, buildTime, commit: gitCommit }, null, 2) + '\n';
      writeFileSync(outPath, payload, 'utf8');
    },
  };
}

export default defineConfig({
  base: './',
  define: {
    __APP_VERSION__: JSON.stringify(appVersion),
    __BUILD_TIME__: JSON.stringify(buildTime),
    __GIT_COMMIT__: JSON.stringify(gitCommit),
  },
  plugins: [
    preact(),
    VitePWA({
      registerType: 'prompt',
      injectRegister: false,
      includeAssets: [
        'icons/icon.svg',
        'icons/icon-192.png',
        'icons/icon-512.png',
        'icons/icon-maskable-512.png',
        'icons/apple-touch-icon-180.png',
      ],
      manifest: {
        id: './',
        name: 'MiniRemote',
        short_name: 'MiniRemote',
        description: 'Điều khiển máy Windows từ xa qua Internet (P2P mã hoá đầu cuối)',
        theme_color: '#0f172a',
        background_color: '#0f172a',
        display: 'standalone',
        orientation: 'any',
        start_url: './',
        scope: './',
        icons: [
          {
            src: './icons/icon-192.png',
            sizes: '192x192',
            type: 'image/png',
            purpose: 'any',
          },
          {
            src: './icons/icon-512.png',
            sizes: '512x512',
            type: 'image/png',
            purpose: 'any',
          },
          {
            src: './icons/icon-maskable-512.png',
            sizes: '512x512',
            type: 'image/png',
            purpose: 'maskable',
          },
        ],
      },
      workbox: {
        cleanupOutdatedCaches: true,
        clientsClaim: true,
        globPatterns: ['**/*.{js,css,html,svg,png,webmanifest}'],
        globIgnores: ['**/version.json'],
        navigateFallback: null,
        runtimeCaching: [
          {
            urlPattern: /version\.json$/,
            handler: 'NetworkOnly',
          },
        ],
      },
    }),
    emitVersionJsonPlugin(),
  ],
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
