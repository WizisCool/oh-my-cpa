import type { QueryClient } from '@tanstack/react-query';
import { registerBootstrapPreferences } from './client';
import { QUERY_KEYS } from './queryKeys';
import { parseTimeZone, primeTimeZone } from '../utils/time';
import { writeAuthShellHint } from '../utils/reloadRecovery';
import type { HealthStatus } from '../types/resource';
import type { PluginsResponse } from '../types/plugin';
import type { SystemRepositoryResponse, SystemUpdatesResponse } from '../types/system';
import type { PricingAttention } from '../types/pricing';
import type { IdentityDirectoryResponse } from '../types/identityDirectory';
import type { ManagementAuthFilesResponse } from '../types/managementAuthFile';
import type { QuotaOverviewResponse } from '../types/quota';

export interface SpaBootstrapPayload {
  authenticated?: boolean;
  preferences?: {
    preferences?: Record<string, unknown>;
    time_zone?: { server_timezone?: string };
  };
  layout_revision?: number;
  health?: HealthStatus;
  plugins?: PluginsResponse;
  updates?: SystemUpdatesResponse;
  repository?: SystemRepositoryResponse;
  pricing_attention?: PricingAttention;
  identity_directory?: IdentityDirectoryResponse;
  auth_files?: ManagementAuthFilesResponse;
  quota?: QuotaOverviewResponse;
}

declare global {
  interface Window {
    __OMCPA_BOOTSTRAP__?: SpaBootstrapPayload;
  }
}

let consumed = false;
let cachedBootstrap: SpaBootstrapPayload | null = null;

/**
 * Reads and clears the server-embedded secret-free bootstrap snapshot at most once.
 * Returns null in static/demo/test environments where no server bootstrap was injected.
 */
export function readSpaBootstrap(): SpaBootstrapPayload | null {
  if (consumed) return cachedBootstrap;
  consumed = true;
  if (typeof window === 'undefined') return null;
  const raw = window.__OMCPA_BOOTSTRAP__;
  if (!raw || typeof raw !== 'object') return null;
  cachedBootstrap = raw;
  try {
    delete window.__OMCPA_BOOTSTRAP__;
  } catch {
    window.__OMCPA_BOOTSTRAP__ = undefined;
  }
  return cachedBootstrap;
}

export function hasAuthenticatedBootstrap(): boolean {
  return readSpaBootstrap()?.authenticated === true;
}

/**
 * Synchronously seeds TanStack Query and timezone state from the server-embedded HTML
 * bootstrap snapshot before React's first render so authenticated cold boots skip
 * serial session, preferences, health, plugins, updates, repository, and attention round trips.
 */
export function hydrateBootstrapCache(queryClient: QueryClient): boolean {
  const bootstrap = readSpaBootstrap();
  if (!bootstrap?.authenticated) return false;

  const seededAt = Date.now();
  writeAuthShellHint(true);

  if (bootstrap.preferences) {
    const rev = typeof bootstrap.layout_revision === 'number' && bootstrap.layout_revision > 0
      ? String(bootstrap.layout_revision)
      : undefined;
    const prefs = registerBootstrapPreferences(bootstrap.preferences, rev);
    queryClient.setQueryData(QUERY_KEYS.preferences, prefs, { updatedAt: seededAt });
    const selected = parseTimeZone(prefs.omc_timezone) || '';
    const server = parseTimeZone(prefs.omc_server_timezone) || 'UTC';
    primeTimeZone(selected, server);
  }

  if (bootstrap.health) {
    queryClient.setQueryData(['health'], bootstrap.health, { updatedAt: seededAt });
  }
  if (bootstrap.plugins) {
    queryClient.setQueryData(QUERY_KEYS.plugins, bootstrap.plugins, { updatedAt: seededAt });
  }
  if (bootstrap.updates) {
    // When plugin hydration did not finish before the HTML bootstrap deadline on a
    // management-capable deployment, age the seeded update timestamp past the 60s
    // SSE-ready throttle (still well inside the 1h staleTime) so the initial `ready`
    // frame revalidates plugin_update_available immediately without an extra mount fetch.
    const pluginsHydrationPending =
      !bootstrap.plugins
      && bootstrap.health?.cpa_management_api !== 'unsupported'
      && bootstrap.health?.cpa_management_api !== 'disabled';
    const updatesUpdatedAt = pluginsHydrationPending ? Math.max(1, seededAt - 60_000) : seededAt;
    queryClient.setQueryData(['system-updates'], bootstrap.updates, { updatedAt: updatesUpdatedAt });
  }
  if (bootstrap.repository) {
    queryClient.setQueryData(['system-repository'], bootstrap.repository, { updatedAt: seededAt });
  }
  if (bootstrap.pricing_attention) {
    queryClient.setQueryData(['pricing-attention'], bootstrap.pricing_attention, { updatedAt: seededAt });
  }
  if (bootstrap.identity_directory) {
    queryClient.setQueryData(QUERY_KEYS.identityDirectory, bootstrap.identity_directory, { updatedAt: seededAt });
  }
  if (bootstrap.auth_files) {
    queryClient.setQueryData(QUERY_KEYS.authFiles, bootstrap.auth_files, { updatedAt: seededAt });
  }
  if (bootstrap.quota) {
    queryClient.setQueryData(QUERY_KEYS.quota, bootstrap.quota, { updatedAt: seededAt });
  }

  return true;
}

/** Test-only reset helper for unit tests that inject synthetic bootstrap payloads. */
export function resetSpaBootstrapForTest(): void {
  consumed = false;
  cachedBootstrap = null;
}
