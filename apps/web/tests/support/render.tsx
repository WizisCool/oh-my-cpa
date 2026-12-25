import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, waitFor, type RenderResult } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { expect, onTestFinished } from 'vitest';
import { DEFAULT_REDUCED_MOTION, setReducedMotionPreference } from '../../src/shared/utils/motionPreference';
import { I18nProvider } from '../../src/shared/i18n';
import { ConsoleDirectionProvider } from '../../src/shared/i18n/ConsoleDirectionProvider';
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

function findSelectListbox(trigger: HTMLElement): HTMLElement | null {
  const controlsId = trigger.getAttribute('aria-controls');
  if (controlsId) {
    const controlled = document.getElementById(controlsId);
    if (!controlled) return null;
    return controlled.getAttribute('role') === 'listbox'
      ? controlled
      : controlled.querySelector<HTMLElement>('[role="listbox"]');
  }
  return document.querySelector<HTMLElement>('[data-slot="select-list"][role="listbox"]');
}

/**
 * Opens a Base UI `Select` trigger using click activation and verifies that the popup expands
 * and mounts its listbox before querying options.
 */
export async function openSelect(trigger: HTMLElement): Promise<HTMLElement> {
  const label =
    trigger.getAttribute('aria-label')
    || trigger.getAttribute('data-testid')
    || trigger.textContent?.trim()
    || 'combobox';
  const isInitiallyDisabled =
    (trigger as HTMLButtonElement).disabled || trigger.getAttribute('aria-disabled') === 'true';
  expect(
    isInitiallyDisabled,
    `Select "${label}" trigger is disabled before opening`,
  ).toBe(false);
  expect(
    trigger.getAttribute('aria-expanded'),
    `Select "${label}" trigger is already expanded before opening`,
  ).not.toBe('true');

  fireEvent.click(trigger);

  if (trigger.getAttribute('aria-expanded') === 'true') {
    const listbox = findSelectListbox(trigger);
    if (listbox) return listbox;
  }

  return waitFor(() => {
    const expanded = trigger.getAttribute('aria-expanded');
    const popupOpen = trigger.hasAttribute('data-popup-open');
    const nextControlsId = trigger.getAttribute('aria-controls');
    const isDisabled = (trigger as HTMLButtonElement).disabled || trigger.getAttribute('aria-disabled') === 'true';
    expect(
      expanded,
      `Select "${label}" failed to expand after click (aria-expanded=${String(expanded)}, data-popup-open=${popupOpen}, disabled=${isDisabled}, aria-controls=${String(nextControlsId)})`,
    ).toBe('true');
    const listbox = findSelectListbox(trigger);
    expect(
      listbox,
      `Select "${label}" expanded (aria-expanded=true) but its listbox (aria-controls=${String(nextControlsId)}) did not mount`,
    ).not.toBeNull();
    return listbox!;
  });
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
        <ConsoleDirectionProvider>
          <TooltipProvider delay={350}>
            <Toaster />
            <ConfirmDialogHost />
            {routed}
          </TooltipProvider>
        </ConsoleDirectionProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
  return { ...render(options.isStrict ? <React.StrictMode>{tree}</React.StrictMode> : tree), client };
}
