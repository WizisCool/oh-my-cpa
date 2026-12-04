/**
 * Declarative registry of official AI provider endpoints recognized from a
 * provider's Base URL. Consolidating host and capability detection here lets
 * protocol guidance, brand-mark selection, and balance/limit inspection share
 * one source of truth instead of duplicating ad-hoc URL checks per provider.
 */

export type KnownProviderId = 'opencode' | 'deepseek' | 'openrouter';

export interface OfficialProviderSpec {
  readonly id: KnownProviderId;
  readonly name: string;
  readonly iconId: string;
  readonly hosts: readonly string[];
  readonly pathPrefixes?: readonly string[];
  readonly requiresSessionHeader?: boolean;
  readonly supportsBalance?: boolean;
  /**
   * Narrows `supportsBalance` to the endpoint paths whose account the query describes: OpenCode's
   * host serves both the Go subscription and the Zen pay-as-you-go lane, and only Go reports usage.
   */
  readonly balancePathPrefixes?: readonly string[];
  /**
   * The balance is read with a separate account key rather than the provider's API keys, and
   * stays off until the operator stores it. `createURL` is where the provider issues that key.
   */
  readonly balanceKey?: { readonly createURL: string };
}

export const OFFICIAL_PROVIDERS: readonly OfficialProviderSpec[] = [
  {
    id: 'opencode',
    name: 'OpenCode',
    iconId: 'OpenCode',
    hosts: ['opencode.ai'],
    requiresSessionHeader: true,
    supportsBalance: true,
    // Go is served at /inference/go and, for older clients, /zen/go; plain /zen is Zen.
    balancePathPrefixes: ['/inference/go', '/zen/go'],
  },
  {
    id: 'deepseek',
    name: 'DeepSeek',
    iconId: 'DeepSeek',
    hosts: ['api.deepseek.com'],
    supportsBalance: true,
  },
  {
    id: 'openrouter',
    name: 'OpenRouter',
    iconId: 'OpenRouter',
    hosts: ['openrouter.ai'],
    supportsBalance: true,
    balanceKey: { createURL: 'https://openrouter.ai/settings/management-keys' },
  },
] as const;

export function parseOfficialHTTPSURL(baseURL: string | undefined): URL | null {
  const trimmed = (baseURL ?? '').trim();
  if (!trimmed) return null;
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return null;
  }
  if (parsed.protocol !== 'https:') return null;
  if (parsed.username !== '' || parsed.password !== '') return null;
  if (parsed.port !== '' && parsed.port !== '443') return null;
  const host = parsed.hostname.toLowerCase().replace(/\.$/, '');
  if (!host) return null;
  return parsed;
}

function normalizedHostname(url: URL): string {
  return url.hostname.toLowerCase().replace(/\.$/, '');
}

function matchesAnyPathPrefix(pathname: string, prefixes: readonly string[]): boolean {
  const cleanPath = pathname.replace(/\/+$/, '');
  for (const prefix of prefixes) {
    const cleanPrefix = prefix.replace(/\/+$/, '');
    if (!cleanPrefix) return true;
    if (cleanPath === cleanPrefix || cleanPath.startsWith(`${cleanPrefix}/`)) {
      return true;
    }
  }
  return false;
}

// One stable object per provider for an endpoint outside its balance paths, so a recognised spec
// can be compared and memoised by identity.
const WITHOUT_BALANCE = new Map<KnownProviderId, OfficialProviderSpec>(
  OFFICIAL_PROVIDERS
    .filter((spec) => spec.balancePathPrefixes?.length)
    .map((spec) => [spec.id, { ...spec, supportsBalance: false }] as const),
);

/**
 * Matches an official provider specification from an HTTPS endpoint URL. The spec's
 * `supportsBalance` describes this endpoint: it is false on a path outside `balancePathPrefixes`.
 */
export function recognizeOfficialProvider(baseURL: string | undefined): OfficialProviderSpec | undefined {
  const parsed = parseOfficialHTTPSURL(baseURL);
  if (!parsed) return undefined;
  const host = normalizedHostname(parsed);
  for (const spec of OFFICIAL_PROVIDERS) {
    if (!spec.hosts.includes(host)) continue;
    if (spec.pathPrefixes && spec.pathPrefixes.length > 0 && !matchesAnyPathPrefix(parsed.pathname, spec.pathPrefixes)) {
      continue;
    }
    if (spec.balancePathPrefixes?.length && !matchesAnyPathPrefix(parsed.pathname, spec.balancePathPrefixes)) {
      return WITHOUT_BALANCE.get(spec.id) ?? spec;
    }
    return spec;
  }
  return undefined;
}

/** True when `baseURL` resolves to the named official provider's HTTPS endpoint. */
export function isOfficialProviderEndpoint(id: KnownProviderId, baseURL: string | undefined): boolean {
  return recognizeOfficialProvider(baseURL)?.id === id;
}
