import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import path from 'path';
import { resolveApiTarget, resolveBasePath } from '../../scripts/dev/api-target.mjs';
import { syncLobeIcons } from '../../scripts/build/sync-lobe-icons.mjs';
import { bundleGraphPlugin } from '../../scripts/build/bundle-graph.mjs';
import { bootManifestPlugin } from '../../scripts/build/boot-manifest.mjs';
import { bareBaseRedirectPlugin, devHmrResiliencePlugin, devRuntimeConfigPlugin } from '../../scripts/dev/dev-base-redirect.mjs';
import { compactLocaleCatalogsPlugin } from '../../scripts/build/compact-locales.mjs';

const repoRoot = path.resolve(__dirname, '..', '..');
const devBasePath = resolveBasePath(repoRoot);
const apiPrefix = `${devBasePath}api/`;
const apiProxyPattern = `^${apiPrefix.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`;

// Workers Builds caps open files at 1024. Leave room for Vite's dependency
// manifest reads while both the page and worker graphs load modules.
const MAX_PARALLEL_FILE_OPS = 128;

// https://vitejs.dev/config/
export default defineConfig(({ command }) => ({
  plugins: [
    {
      name: 'sync-lobe-icons',
      enforce: 'pre',
      // Public files are indexed before buildStart on a cold development boot.
      configResolved() {
        syncLobeIcons({ quiet: true });
      },
    },
    tailwindcss(),
    react(),
    bundleGraphPlugin(repoRoot),
    bootManifestPlugin(repoRoot),
    bareBaseRedirectPlugin(),
    devHmrResiliencePlugin(),
    devRuntimeConfigPlugin(devBasePath),
    compactLocaleCatalogsPlugin(repoRoot),
  ],
  // Development follows OMCPA_BASE_PATH so an existing local environment and the
  // backend agree on the entry, runtime API paths and proxy. New environments use
  // the root. Production output stays relative so Go can embed it at either location.
  base: command === 'serve' ? devBasePath : './',
  resolve: {
    alias: [
      { find: '@', replacement: path.resolve(__dirname, './src') },
      // The official renderer mounts its own inspector widget in development builds. It is a
      // third-party overlay in the corner the composer's controls use (and the browser checks
      // click in), so the package resolves to a component that draws nothing; a production build
      // drops the import entirely.
      { find: '@openuidev/devtools', replacement: path.resolve(__dirname, './src/features/agent/conversation/openui/inspectorOff.tsx') },
      {
        find: /^monaco-editor$/,
        replacement: path.resolve(__dirname, './node_modules/monaco-editor/esm/vs/editor/editor.api.js'),
      },
      {
        find: /^monaco-editor\/esm\/vs\/(.*)/,
        replacement: path.resolve(__dirname, './node_modules/monaco-editor/esm/vs/$1'),
      },
    ],
  },
  // The worker imports CommonJS dependencies that the page's entry graph never visits.
  // Prebundle its dependency graph so development workers are as offline-safe as built ones.
  optimizeDeps: {
    // Optimizing the icon import map promotes thousands of lazy icons into shared
    // eager chunks. Keep this ESM map native so a workspace loads only its icons.
    exclude: ['lucide-react/dynamicIconImports.mjs'],
    include: [
      'monaco-yaml > @vscode/l10n',
      'monaco-yaml > jsonc-parser',
      'monaco-yaml > monaco-worker-manager/worker',
      'monaco-yaml > path-browserify',
      'monaco-yaml > prettier/plugins/estree',
      'monaco-yaml > prettier/plugins/yaml',
      'monaco-yaml > prettier/standalone',
      'monaco-yaml > vscode-languageserver-textdocument',
      'monaco-yaml > vscode-languageserver-types',
      'monaco-yaml > vscode-uri',
    ],
  },
  worker: {
    rollupOptions: {
      maxParallelFileOps: MAX_PARALLEL_FILE_OPS,
    },
  },
  server: {
    port: 5173,
    // Bind all network interfaces (0.0.0.0) so LAN and Tailscale devices can access
    // the dev server, while keeping backend services bound safely to 127.0.0.1.
    host: '0.0.0.0',
    strictPort: true,
    proxy: {
      // A regex rather than the plain prefix '/api', because the dev server's
      // proxy matches string keys by prefix and would otherwise swallow the SPA
      // route '/api-keys'. The API surface is always '/api/<something>' (the Go
      // router hangs every route off '/api/'), so requiring the trailing slash
      // keeps the two apart.
      [apiProxyPattern]: {
        // Follow OMCPA_LISTEN_ADDR so a taken default port only needs a .env
        // change; OMCPA_API_TARGET overrides the resolved address.
        target: resolveApiTarget(repoRoot),
        // Keep the browser's Host so the backend's same-origin check still
        // matches the Origin header on login and other mutating requests.
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    assetsDir: 'assets',
    sourcemap: false,
    chunkSizeWarningLimit: 1200,
    rollupOptions: {
      maxParallelFileOps: MAX_PARALLEL_FILE_OPS,
      output: {
        // Merge tiny shared micro-chunks (<20 KiB) while pinning heavy lazy runtimes to
        // dedicated chunks so cold boots collapse from 88 JS requests down to ~15 without
        // bloating startup JS or violating loading boundaries.
        experimentalMinChunkSize: 20_000,
        manualChunks: (id, { getModuleInfo }) => {
          // Vite's shared preload helper is called by every `React.lazy` route, so
          // wherever it lands becomes an eager dependency of the entry. Left to
          // Rollup it can be merged into a chart chunk, dragging the whole chart
          // runtime into the entry graph and modulepreloaded it on every route -
          // exactly the eager load the lazy import below is meant to avoid. Pinning
          // it to its own tiny chunk keeps the entry's static graph free of charts.
          if (id.includes('vite/preload-helper')) {
            return 'vendor-preload';
          }
          // The SVG chart runtime shared by Dashboard and Insights stays lazy.
          // Match the final /node_modules/ segment so pnpm's .pnpm/recharts@.../node_modules/clsx
          // does not drag shared startup utilities (clsx, react-is) into the lazy chart chunk.
          const normId = id.replaceAll('\\', '/');
          const lastNmOffset = normId.lastIndexOf('/node_modules/');
          const resolvedPkgPath = lastNmOffset >= 0 ? normId.slice(lastNmOffset) : '';
          if (/^\/node_modules\/(?:recharts|d3-[^/]+)\//.test(resolvedPkgPath)) {
            return 'vendor-charts';
          }
          // A workspace's dynamic icon directory is one deferred catalog, not thousands
          // of tiny files in the embedded binary. Statically imported console icons stay
          // with their consumers instead of joining that catalog.
          if (id.includes('node_modules/lucide-react/') && getModuleInfo(id)?.dynamicImporters.some(
            (importer) => /lucide-react\/.*dynamicIconImports/.test(importer),
          )) {
            return 'workspace-icons';
          }
          // Keep react-dom/server (used only by lazy conversation HTML export) out of eager startup vendor-react.
          if (
            id.includes('commonjsHelpers') ||
            (/^\/node_modules\/(?:react|react-dom|react-is|react-router|react-router-dom|scheduler|use-sync-external-store|clsx|tailwind-merge)\//.test(resolvedPkgPath) &&
              !resolvedPkgPath.includes('react-dom-server') &&
              !resolvedPkgPath.includes('/server.'))
          ) {
            return 'vendor-react';
          }
          if (
            /^\/node_modules\/(?:@base-ui\/utils|@floating-ui\/[^/]+|tabbable)\//.test(resolvedPkgPath) ||
            (/^\/node_modules\/@base-ui\/react\//.test(resolvedPkgPath) && !resolvedPkgPath.includes('/combobox/'))
          ) {
            return 'vendor-ui';
          }
          // Consolidate lazy runtime libraries (motion, drag-and-drop, syntax highlighting) so
          // route transitions avoid micro-chunk waterfalls while keeping startup JS lean.
          if (/^\/node_modules\/(?:framer-motion|motion-dom|motion-utils)\//.test(resolvedPkgPath)) {
            return 'vendor-motion';
          }
          if (/^\/node_modules\/@dnd-kit\//.test(resolvedPkgPath)) {
            return 'vendor-dnd';
          }
          if (/^\/node_modules\/(?:highlight\.js|lowlight)\//.test(resolvedPkgPath)) {
            return 'vendor-highlight';
          }
          // Let shared UI and icon modules follow their consumers. A package-wide chunk
          // promotes route-only controls and the Agent's icon catalog into every startup.
          if (id.includes('node_modules/@tanstack/react-query')) {
            return 'vendor-query';
          }
          // Keep Trends' stylesheet pinned to its own lazy chunk so Rollup never folds it into
          // the entry CSS when another lazy route shares an icon or utility.
          if (normId.endsWith('/features/trends/trends.module.css')) {
            return 'trends';
          }
          // A deferred catalog keeps its language's name: the acceptance probes fail one language's
          // chunk by that name, which a shared `index-*` name cannot express. Pinning `zh` to its
          // own eager chunk keeps Rollup from folding `zh` into one of the deferred locale chunks
          // that import its key table via `compactLocaleCatalogsPlugin`.
          const localeChunk = id.match(/\/i18n\/locales\/([^/]+)\//)?.[1];
          if (localeChunk && localeChunk !== 'en') {
            return localeChunk;
          }
        },
      },
    },
  },
}));
