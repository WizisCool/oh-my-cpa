import { afterEach, vi } from 'vitest';
import { runTestResetters } from '../src/shared/utils/testReset';

afterEach(() => {
  if (vi.isFakeTimers()) {
    vi.useRealTimers();
  }
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  runTestResetters();
});
