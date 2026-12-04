import { availableParallelism } from 'node:os';

/** Shared Vitest pool, caching, and CI reporter defaults across JS workspace packages. */
export function sharedVitestConfig(junitOutputFile: string) {
  return {
    fsModuleCache: true,
    reporters: process.env.CI ? ['default', 'junit'] : ['default'],
    outputFile: { junit: junitOutputFile },
    // Bound the worker pool even on an otherwise idle host, and yield when sibling
    // verification gates (`pnpm test:fast`) share the host's CPUs.
    maxWorkers: process.env.OMC_SHARED_CPU
      ? Math.min(2, availableParallelism())
      : Math.min(4, availableParallelism()),
  };
}
