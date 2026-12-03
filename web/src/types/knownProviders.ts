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
    supportsBalance: false,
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

/** Matches an official provider specification from an HTTPS endpoint URL. */
export function recognizeOfficialProvider(baseURL: string | undefined): OfficialProviderSpec | undefined {
  const parsed = parseOfficialHTTPSURL(baseURL);
  if (!parsed) return undefined;
  const host = normalizedHostname(parsed);
  for (const spec of OFFICIAL_PROVIDERS) {
    if (!spec.hosts.includes(host)) continue;
    if (spec.pathPrefixes && spec.pathPrefixes.length > 0 && !matchesAnyPathPrefix(parsed.pathname, spec.pathPrefixes)) {
      continue;
    }
    return spec;
  }
  return undefined;
}

/** True when `baseURL` resolves to the named official provider's HTTPS endpoint. */
export function isOfficialProviderEndpoint(id: KnownProviderId, baseURL: string | undefined): boolean {
  return recognizeOfficialProvider(baseURL)?.id === id;
}
