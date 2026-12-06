const testResetters = new Set<() => void>();

/**
 * Registers a zero-cost module state reset callback that executes only in Vitest
 * workers (`MODE === 'test'`). Tree-shaken cleanly out of production bundles.
 */
export function registerTestResetter(reset: () => void): void {
  if (import.meta.env.MODE === 'test') {
    testResetters.add(reset);
  }
}

export function runTestResetters(): void {
  for (const reset of testResetters) {
    reset();
  }
}
