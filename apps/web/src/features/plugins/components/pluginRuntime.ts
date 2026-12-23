import {
  normalizePluginRuntimeGeneration,
  type PluginItem,
  type PluginsResponse,
} from '../../../shared/types/plugin';

/**
 * Waiting for the gateway to act on a plugin switch.
 *
 * CPA accepts the write at once and loads or unloads the plugin afterwards, so the list
 * read straight after a switch can still show the old state. The console reads again
 * until the running state agrees, and says when it gave up, rather than showing a
 * plugin as stopped that is about to run.
 */

export const PLUGIN_RUNTIME_TIMEOUT_MS = 15_000;
export const PLUGIN_RUNTIME_INTERVAL_MS = 500;
export const PLUGIN_RUNTIME_BACKOFF_MS = [250, 500, 1000, 1500] as const;

export type PluginRuntimeStatus = 'ready' | 'system-disabled' | 'timeout';

export interface PluginRuntimeWait {
  status: PluginRuntimeStatus;
  response: PluginsResponse;
}

interface PluginRuntimeClock {
  now: () => number;
  sleep: (milliseconds: number) => Promise<void>;
}

const BROWSER_CLOCK: PluginRuntimeClock = {
  now: () => Date.now(),
  sleep: (milliseconds) => new Promise((resolve) => { window.setTimeout(resolve, milliseconds); }),
};

/** Whether the list shows the plugin in the state the switch asked for. */
export function pluginRuntimeStatus(response: PluginsResponse, pluginId: string, isEnabled: boolean): PluginRuntimeStatus | 'pending' {
  const plugin = response.plugins.find((item) => item.id === pluginId);
  // The stored switch has to agree as well as the runtime: with the plugin system off a
  // plugin is stopped whichever way its switch points, so a list read before the write
  // landed would otherwise confirm a change that is not there yet.
  if (!isEnabled) return !plugin || (!plugin.enabled && !plugin.effective_enabled) ? 'ready' : 'pending';
  if (!plugin?.enabled) return 'pending';
  // With the plugin system off nothing loads, however long the console waits.
  if (!response.plugins_enabled) return 'system-disabled';
  return plugin.registered && plugin.effective_enabled ? 'ready' : 'pending';
}

export async function waitForPluginRuntime(
  pluginId: string,
  isEnabled: boolean,
  readPlugins: () => Promise<PluginsResponse>,
  clock: PluginRuntimeClock = BROWSER_CLOCK,
  timeoutMs = PLUGIN_RUNTIME_TIMEOUT_MS,
  intervalMs: number | readonly number[] = PLUGIN_RUNTIME_BACKOFF_MS,
): Promise<PluginRuntimeWait> {
  const deadline = clock.now() + timeoutMs;
  let response = await readPlugins();
  let attempt = 0;
  for (;;) {
    const status = pluginRuntimeStatus(response, pluginId, isEnabled);
    if (status !== 'pending') return { status, response };
    const remaining = deadline - clock.now();
    if (remaining <= 0) return { status: 'timeout', response };
    const stepMs = typeof intervalMs === 'number'
      ? intervalMs
      : (intervalMs[Math.min(attempt, intervalMs.length - 1)] ?? PLUGIN_RUNTIME_INTERVAL_MS);
    attempt += 1;
    await clock.sleep(Math.min(stepMs, remaining));
    response = await readPlugins();
  }
}

/**
 * Whether a plugin serves anything. A panic-fused plugin can stay loaded and switched on while
 * CPA stops calling it, so every surface that says "running" reads this rather than the switch.
 */
export function isPluginRunning(plugin: Pick<PluginItem, 'effective_enabled' | 'fused'>): boolean {
  return plugin.effective_enabled && plugin.fused !== true;
}

/** What CPA v8.1.29+ reports about the copy it has loaded; older gateways report none of it. */
export interface PluginRuntimeIdentity {
  generation?: string;
  artifactSHA256?: string;
  priority?: number;
}

/** The loaded copy's identity, or `undefined` when the gateway reports none of its fields. */
export function pluginRuntimeIdentity(
  plugin: Pick<PluginItem, 'runtime_generation' | 'artifact_sha256' | 'priority'>,
): PluginRuntimeIdentity | undefined {
  const identity: PluginRuntimeIdentity = {
    generation: normalizePluginRuntimeGeneration(plugin.runtime_generation),
    artifactSHA256: plugin.artifact_sha256 || undefined,
    // An explicit 0 is a priority like any other.
    priority: plugin.priority ?? undefined,
  };
  return Object.values(identity).some((value) => value !== undefined) ? identity : undefined;
}

/** Hex digits of an artifact digest the drawer shows; the full digest is a hover or a copy away. */
export const ARTIFACT_DIGEST_PREFIX_LENGTH = 12;

export function shortArtifactDigest(digest: string): string {
  return digest.length > ARTIFACT_DIGEST_PREFIX_LENGTH ? `${digest.slice(0, ARTIFACT_DIGEST_PREFIX_LENGTH)}…` : digest;
}
