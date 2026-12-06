import { createRequire } from 'node:module';
import { dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import { sharedVitestConfig } from '../../packages/config/vitest.shared.ts';

const require = createRequire(import.meta.url);

// Tests do not load the product Vite config or stage its browser assets and services.
export default defineConfig({
  root: fileURLToPath(new URL('../../', import.meta.url)),
  test: {
    ...sharedVitestConfig('tmp/frontend-tests/junit.xml'),
    projects: [
      {
        resolve: {
          alias: {
            '@': fileURLToPath(new URL('./src', import.meta.url)),
          },
        },
        test: {
          name: 'logic',
          include: ['apps/web/tests/**/*.test.ts'],
          environment: 'node',
          isolate: false,
          setupFiles: ['./apps/web/tests/setup.node.ts'],
        },
      },
      {
        plugins: [react()],
        // React belongs to web's workspace; plugin deduplication must not resolve
        // against the runner's repository root, which does not install React.
        resolve: {
          alias: {
            '@': fileURLToPath(new URL('./src', import.meta.url)),
            react: dirname(require.resolve('react/package.json')),
            'react-dom': dirname(require.resolve('react-dom/package.json')),
          },
        },
        test: {
          name: 'components',
          include: ['apps/web/tests/**/*.component.test.tsx'],
          environment: 'jsdom',
          environmentOptions: { jsdom: { url: 'http://localhost/' } },
          isolate: false,
          // Multi-step StrictMode + Base UI dialog/select workflows (~1.8s solo)
          // cross 5s when four jsdom workers contend on 2-4 vCPU runners.
          testTimeout: 15_000,
          setupFiles: ['./apps/web/tests/setup.ts'],
        },
      },
    ],
  },
});
