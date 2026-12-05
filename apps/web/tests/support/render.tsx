import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, type RenderResult } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { onTestFinished } from 'vitest';
import { DEFAULT_REDUCED_MOTION, setReducedMotionPreference } from '../../src/shared/utils/motionPreference';
import { I18nProvider } from '../../src/shared/i18n';
import {
  clearActiveConfirmModal,
  clearAllToasts,
  ConfirmDialogHost,
  Toaster,
} from '../../src/shared/components/feedback';
import { TooltipProvider } from '../../src/shared/components/ui/tooltip';

export interface RenderOptions {
  /** Wraps the tree in a router at this entry. */
  route?: string;
  /** Renders under React.StrictMode, which double-invokes effects as development does. */
  isStrict?: boolean;
  /** A client to share between mounts, so a remount can read what the first one cached. */
  client?: QueryClient;
}

/** Keep real readouts in the DOM without animating them or caching a mock in shared modules. */
export function preferReducedMotionForTest() {
  setReducedMotionPreference('on');
  onTestFinished(() => setReducedMotionPreference(DEFAULT_REDUCED_MOTION));
}

const clients: QueryClient[] = [];

export function createTestQueryClient() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity }, mutations: { retry: false } } });
  clients.push(client);
  return client;
}

/** Called by `setup.ts` after each test, once the tree has been unmounted. */
export function clearTestQueryClients() {
  for (const client of clients.splice(0)) client.clear();
  clearAllToasts();
  clearActiveConfirmModal();
}

/**
 * Renders inside the providers every console surface runs under: the query client, the
 * console's language and the feedback hosts. Each mount gets its own client unless one is
 * passed; every client is cleared after the test.
 */
export function renderWithOmc(ui: React.ReactNode, options: RenderOptions = {}): RenderResult & { client: QueryClient } {
  const client = options.client ?? createTestQueryClient();
  const routed = options.route === undefined ? ui : <MemoryRouter initialEntries={[options.route]}>{ui}</MemoryRouter>;
  const tree = (
    <QueryClientProvider client={client}>
      <I18nProvider>
        <TooltipProvider delay={350} closeDelay={0}>
          <Toaster />
          <ConfirmDialogHost />
          {routed}
        </TooltipProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
  return { ...render(options.isStrict ? <React.StrictMode>{tree}</React.StrictMode> : tree), client };
}
