import type { ManagementOverviewProvider, ManagementOverviewTypeCount } from '../../../shared/types/management';
import { resolveProviderMark, type BrandMark } from '../../../shared/types/brandMark';
import type { ProviderItem } from '../../../shared/types/providers';
import type { TrafficBucket, WindowCredentialTraffic, WindowProviderTraffic } from '../../../shared/types/dashboard';
import { type PluginOAuthLogos } from '../../../shared/types/pluginOAuthProviders';
import { CREDENTIAL_PROVIDERS, getCredentialProviderMetadata, providerDisplayName } from '../../../shared/types/providerMetadata';
import { formatMinuteSpan } from '../../../shared/utils/dateTimeFormat';

export type ProviderKind = 'oauth' | 'ai_provider';
export type ProviderManagementTarget = 'auth_files' | 'api_connections';

export interface AggregatedProvider extends BrandMark {
  /** Stable unique key for React lists, e.g. "oauth:codex", "traffic:vertex", or "configured:openai-compat-0" */
  key: string;
  /** Raw id from overview or provider item, e.g. "codex", "cline", "antigravity" */
  id: string;
  /** Configured provider id from settings if matched, e.g. "openai-compat-0" */
  providerId?: string;
  /** Display title, e.g. "Codex", "Meta", "Devin", "Cline", "Inception", "DeepSeek" */
  name: string;
  /** Whether this is an OAuth channel or a non-OAuth provider/service-account channel */
  kind: ProviderKind;
  /** Management route that owns this row's credentials (`/auth-files` vs `/api-connections`).
   *  File-backed credentials such as Vertex service accounts are managed under `/auth-files`
   *  even though they are not OAuth channels. */
  managementTarget: ProviderManagementTarget;
  /** Provider family, e.g. "codex", "meta", "openai-compatibility", "claude", "gemini" */
  family: string;
  /** Brand icon id resolved for LobeIcon */
  iconId: string;
  /** Logo the plugin owning this provider publishes. Outranks `iconId`, including a
   *  stored icon override: the console does not own a plugin provider's identity. */
  logo?: string;
  /** Number of credentials / API keys / accounts */
  credentials: number;
  /** Total requests in window */
  total: number;
  /** Successful requests */
  success: number;
  /** Failed requests */
  failure: number;
  /** Success rate (0 - 100), or null if no requests */
  successRate: number | null;
  /** The same traffic per bucket of the window's activity grid, ascending, idle buckets omitted */
  buckets: TrafficBucket[];
  /** Whether the channel is disabled: its own toggle is off, or the gateway
   *  holds no enabled credential for it */
  disabled: boolean;
  /** Number of models configured on this provider, if known */
  modelsCount?: number;
  /** List of model names configured, if known */
  models?: string[];
  /** Base URL if known */
  baseUrl?: string;
  /** Protocol label, e.g. "OAuth", "OpenAI Chat Completions", "Anthropic Messages" */
  protocol?: string;
}

export interface ProviderSummaryStats {
  totalProviders: number;
  totalCredentials: number;
  totalRequests: number;
  totalSuccess: number;
  totalFailure: number;
  overallSuccessRate: number | null;
  oauthCount: number;
  aiProviderCount: number;
}

const OPENAI_COMPATIBILITY_FAMILY = 'openai-compatibility';

/**
 * Built-in and known OAuth channels and their protocols. Their names come from
 * `providerDisplayName`, the source the OAuth page reads too.
 */
export const OAUTH_CHANNEL_META: Record<string, { protocol: string }> = {
  codex: { protocol: 'OpenAI Responses (OAuth)' },
  meta: { protocol: 'Meta Muse (OAuth)' },
  devin: { protocol: 'Cognition Devin (OAuth)' },
  antigravity: { protocol: 'Antigravity (OAuth)' },
  kimi: { protocol: 'Moonshot Kimi (OAuth)' },
  anthropic: { protocol: 'Anthropic Claude (OAuth)' },
  claude: { protocol: 'Anthropic Claude (OAuth)' },
  xai: { protocol: 'xAI Grok (OAuth)' },
  copilot: { protocol: 'GitHub Copilot (OAuth)' },
  'google-ultra': { protocol: 'Google AI Ultra (OAuth)' },
  codebuddy: { protocol: 'Codebuddy (OAuth)' },
};

const OAUTH_CHANNEL_META_BY_NORM: Record<string, { canonicalId: string; protocol: string }> = {
  ...Object.fromEntries(
    Object.entries(OAUTH_CHANNEL_META).map(([key, meta]) => [normalizeProviderKey(key), { canonicalId: key, ...meta }]),
  ),
  googleaiultra: { canonicalId: 'google-ultra', protocol: 'Google AI Ultra (OAuth)' },
};


/** Normalize provider keys for robust matching across CPA prefix variants. */
export function normalizeProviderKey(str: string | undefined): string {
  return (str || '')
    .toLowerCase()
    .trim()
    .replace(/^openai-compat(ibility|ible)?-/, '')
    .replace(/[\s\-_.:/]/g, '');
}

/** Judge whether an ID or account type represents an OAuth channel. */
export function isOAuthChannel(id: string, accountType?: string, pluginOAuthIds?: Set<string>): boolean {
  const norm = normalizeProviderKey(id);
  if (accountType && accountType.toLowerCase().trim() === 'oauth') return true;
  if (OAUTH_CHANNEL_META_BY_NORM[norm]) return true;
  if (pluginOAuthIds && (pluginOAuthIds.has(norm) || pluginOAuthIds.has((id || '').toLowerCase().trim()))) return true;
  return false;
}

/** Resolve user-friendly channel name for an OAuth channel or provider. */
export function resolveChannelName(id: string, pluginTitles?: ReadonlyMap<string, string>): string {
  const pluginTitle = pluginTitles?.get(getCredentialProviderMetadata(id).id);
  if (pluginTitle) return pluginTitle;
  const known = [(id || '').toLowerCase().trim(), normalizeProviderKey(id)]
    .find((key) => Object.prototype.hasOwnProperty.call(CREDENTIAL_PROVIDERS, key));
  if (known) {
    return CREDENTIAL_PROVIDERS[known].label;
  }
  return (id || '').trim();
}

/**
 * mergeTrafficBuckets sums the buckets of every share a row is credited with - several keys, or a
 * key and its label - into one ascending list, one entry per bucket start.
 */
export function mergeTrafficBuckets(buckets: readonly TrafficBucket[]): TrafficBucket[] {
  const byStart = new Map<number, TrafficBucket>();
  for (const bucket of buckets) {
    const merged = byStart.get(bucket.start_ms);
    if (merged) {
      merged.total += bucket.total;
      merged.failure += bucket.failure;
    } else {
      byStart.set(bucket.start_ms, { ...bucket });
    }
  }
  return [...byStart.values()].sort((a, b) => a.start_ms - b.start_ms);
}

/** One block of a provider's activity strip: a bucket of the grid, idle or not. */
export interface ActivityBlock {
  startMs: number;
  endMs: number;
  total: number;
  failure: number;
  /** 0-100, or null for a bucket that served nothing. */
  successRate: number | null;
}

/**
 * activityBlocks lays a row's sparse buckets on the window's grid, oldest first.
 *
 * The grid is the server's: buckets start on multiples of `bucketMs` since the epoch, so the first
 * block can begin before the window does and covers only its later part. A bucket outside the grid
 * cannot occur for the window it was read with; one that does is dropped rather than folded into a
 * neighbour, which would move its failures in time.
 */
export function activityBlocks(buckets: readonly TrafficBucket[], fromMs: number, toMs: number, bucketMs: number): ActivityBlock[] {
  if (!(bucketMs > 0) || toMs <= fromMs) return [];
  const byStart = new Map<number, TrafficBucket>();
  let boundaryTotal = 0;
  let boundaryFailure = 0;
  for (const bucket of buckets) {
    // The dashboard's range is inclusive at its closing instant. When that instant is also a
    // bucket edge, the server reports the final bucket at `toMs`, outside the half-open display
    // grid. Fold it into the closing block so the strip's totals agree with the row's total.
    if (bucket.start_ms === toMs) {
      boundaryTotal += bucket.total;
      boundaryFailure += bucket.failure;
      continue;
    }
    byStart.set(bucket.start_ms, bucket);
  }
  const blocks: ActivityBlock[] = [];
  for (let start = Math.floor(fromMs / bucketMs) * bucketMs; start < toMs; start += bucketMs) {
    const bucket = byStart.get(start);
    const total = bucket?.total ?? 0;
    const failure = bucket?.failure ?? 0;
    blocks.push({
      startMs: Math.max(start, fromMs),
      endMs: Math.min(start + bucketMs, toMs),
      total,
      failure,
      successRate: total > 0 ? (Math.max(0, total - failure) / total) * 100 : null,
    });
  }
  const closing = blocks.at(-1);
  if (closing && boundaryTotal > 0) {
    closing.total += boundaryTotal;
    closing.failure += boundaryFailure;
    closing.successRate = (Math.max(0, closing.total - closing.failure) / closing.total) * 100;
  }
  return blocks;
}

/** A window's bucket grid, which every row's activity strip is laid on, and each bucket's label. */
export interface TrafficGrid {
  fromMs: number;
  toMs: number;
  bucketMs: number;
  labels: readonly string[];
}

/**
 * trafficGrid resolves the grid a windowed read was answered on, once for every row that shares
 * it; `undefined` when the read carries no grid, so no strip claims the rows sat idle.
 */
export function trafficGrid(fromMs: number, toMs: number, bucketMs: number, timeZone: string): TrafficGrid | undefined {
  if (!(bucketMs > 0) || toMs <= fromMs) return undefined;
  const labels = activityBlocks([], fromMs, toMs, bucketMs).map((block) => formatMinuteSpan(block.startMs, block.endMs, timeZone));
  return { fromMs, toMs, bucketMs, labels };
}

export interface AggregateProvidersOptions {
  overviewProviders?: ManagementOverviewProvider[];
  windowProviders?: WindowProviderTraffic[];
  /** API-key traffic by auth index; the only traffic a configured provider's keys are credited. */
  windowCredentials?: WindowCredentialTraffic[];
  configuredProviders?: ProviderItem[];
  customIcons?: Record<string, string>;
  /** The gateway's per-type credential tally. `undefined` means it could not be read; an empty
   *  list is a reading, and says the gateway holds no auth-file credential at all. */
  authFilesByType?: ManagementOverviewTypeCount[];
  pluginOAuthIds?: Set<string>;
  pluginLogos?: PluginOAuthLogos;
  /** Titles plugins publish for the providers they register, keyed by provider key */
  pluginTitles?: ReadonlyMap<string, string>;
  /** Whether the sanitized provider catalog read is unsettled (error, missing, or refetching). */
  isProviderCatalogUnknown?: boolean;
}

/**
 * aggregateProviders merges live traffic/credentials with all active configured AI providers.
 *
 * Rules:
 * 1. ONLY active channels currently configured in CPA or possessing valid credentials are displayed.
 *    Deleted channels (those removed from settings and lacking any active credentials) are NEVER displayed.
 * 2. Each channel is unified under its canonical identity; no channel is ever displayed twice.
 * 3. OAuth channels (Codex, Meta, Devin, Antigravity, Kimi, Codebuddy, etc.) use their proper channel names and icons.
 * 4. If windowProviders is supplied (from the dashboard time-range selector), traffic stats reflect that exact window.
 *    A configured provider is credited only with what its own keys served (`windowCredentials`, by auth
 *    index) and, for an OpenAI-compatible provider, the label CPA gives it alone. Never by family: CPA
 *    labels every key of a family and that family's OAuth channel alike, so a family match would credit
 *    a provider nobody has called yet with the channel's traffic.
 * 5. All active configured AI providers are displayed (including disabled ones), even if 0 requests in the
 *    window. A row reads as disabled when its own toggle is off, or when the gateway reports every
 *    credential of its type disabled.
 * 6. Enabled rows always precede disabled ones; inside each group rows sort by request volume
 *    descending, then credentials descending, then name ascending. A disabled channel's requests are
 *    history rather than capacity in play, so its volume never lifts it above one that still serves.
 */
export function aggregateProviders({
  overviewProviders = [],
  windowProviders,
  windowCredentials = [],
  configuredProviders = [],
  customIcons = {},
  authFilesByType: authFilesTally,
  pluginOAuthIds,
  pluginLogos = {},
  pluginTitles,
  isProviderCatalogUnknown = false,
}: AggregateProvidersOptions): AggregatedProvider[] {
  const result: AggregatedProvider[] = [];
  // Once the tally has been read it is the only evidence an auth-file channel exists: the live
  // overview counts every key CPA's usage lists under a family's label, API keys included.
  const hasCredentialTally = authFilesTally !== undefined;
  const authFilesByType = authFilesTally ?? [];
  const claimedKeys = new Set<string>();

  // 1. Build unified traffic lookup map (windowProviders overrides overviewProviders for the window).
  //
  //    Two identities are kept per row, because the label CPA writes is an identity and
  //    `normalizeProviderKey` is not: that helper strips separators, which would merge the labels of
  //    two providers named `deep-seek` and `deepseek` - which CPA does label apart. `exactTrafficMap`
  //    is keyed by the label as the server folded it (lowercased and trimmed, separators kept), and
  //    is what an OpenAI-compatible row's own label is looked up in. `trafficMap` keeps the
  //    normalized key for channel rows, including the containment fallback they have always used.
  type ProviderTrafficEntry = {
    label: string;
    total: number;
    success: number;
    failure: number;
    successRate: number | null;
    buckets: TrafficBucket[];
    consumed: boolean;
  };
  const trafficMap = new Map<string, ProviderTrafficEntry>();
  const exactTrafficMap = new Map<string, ProviderTrafficEntry>();

  /** foldedLabel is the identity the server folds a label to: lowercase, trimmed, prefix removed. */
  const foldedLabel = (value: string): string => value.toLowerCase().trim().replace(/^openai-compatible-/, '').trim();

  const addTraffic = (
    id: string,
    total: number,
    success: number,
    failure: number,
    successRate: number | null,
    buckets: TrafficBucket[] = [],
  ): void => {
    const entry: ProviderTrafficEntry = { label: foldedLabel(id), total, success, failure, successRate, buckets, consumed: false };
    const key = normalizeProviderKey(id);
    if (!trafficMap.has(key)) trafficMap.set(key, entry);
    if (entry.label && !exactTrafficMap.has(entry.label)) exactTrafficMap.set(entry.label, entry);
  };

  const hasWindowData = Array.isArray(windowProviders);
  if (hasWindowData) {
    for (const wp of windowProviders!) {
      addTraffic(wp.id, wp.total, wp.success, wp.failure, wp.success_rate, wp.buckets);
    }
  } else {
    // The overview totals are not split by serving key: this path is taken while the windowed read is
    // absent (first paint, or a partial failure), and its numbers are label totals that still include
    // the requests API keys answered. The window read replaces them the moment it arrives.
    for (const op of overviewProviders) {
      addTraffic(op.id, op.total, op.success, op.failure, op.success_rate);
    }
  }

  // Helper to resolve traffic by exact folded label without containment fallback
  const resolveExactTraffic = (id: string) => {
    const entry = exactTrafficMap.get(foldedLabel(id));
    if (entry && !entry.consumed) {
      entry.consumed = true;
      return entry;
    }
    return {
      total: 0,
      success: 0,
      failure: 0,
      successRate: null,
      buckets: [] as TrafficBucket[],
    };
  };

  // Helper to resolve traffic for any candidate keys (ensures each traffic record is assigned to at most one provider)
  const resolveTraffic = (candidateKeys: (string | undefined)[]) => {
    // Exact match first
    for (const candidate of candidateKeys) {
      if (!candidate) continue;
      const entry = trafficMap.get(normalizeProviderKey(candidate));
      if (entry && !entry.consumed) {
        entry.consumed = true;
        return entry;
      }
    }
    // Substring / containment match
    for (const candidate of candidateKeys) {
      if (!candidate) continue;
      const cleanCandidate = normalizeProviderKey(candidate);
      if (!cleanCandidate || cleanCandidate.length < 3) continue;
      for (const [trafficKey, entry] of trafficMap.entries()) {
        if (!entry.consumed && (trafficKey === cleanCandidate || trafficKey.includes(cleanCandidate) || cleanCandidate.includes(trafficKey))) {
          entry.consumed = true;
          return entry;
        }
      }
    }
    return {
      total: 0,
      success: 0,
      failure: 0,
      successRate: null,
      buckets: [] as TrafficBucket[],
    };
  };

  /** providerIndexes is the runtime auth indexes the provider DTO publishes for its own keys. */
  const providerIndexes = (provider: ProviderItem): string[] =>
    provider.auth_indexes?.length ? provider.auth_indexes : provider.auth_index ? [provider.auth_index] : [];

  // The two halves of the windowed read come from one response and are only meaningful together:
  // `credentials[]` is the part of the label rows that the server split out by serving key, so
  // crediting keys without those labels would count the same requests twice.
  const credentialTraffic = new Map<string, WindowCredentialTraffic>();
  if (hasWindowData) {
    for (const credential of windowCredentials) {
      if (credential.auth_index) credentialTraffic.set(credential.auth_index, credential);
    }
  }

  const sharedIndexCount = new Map<string, number>();
  for (const provider of configuredProviders) {
    for (const index of providerIndexes(provider)) {
      sharedIndexCount.set(index, (sharedIndexCount.get(index) ?? 0) + 1);
    }
  }

  /**
   * takeOwnKeyTraffic credits a provider with the requests its own keys served. An index two configured
   * providers both publish is an ambiguity, not an ordered claim: CPA derives a credential's runtime
   * index from the credential itself, so the same key entered twice under one name resolves to one
   * index. Crediting whichever row comes first would print a number that depends on the order of the
   * provider list; a record two rows can both claim is credited to neither.
   */
  const takeOwnKeyTraffic = (provider: ProviderItem) => {
    let total = 0;
    let failure = 0;
    const buckets: TrafficBucket[] = [];
    for (const index of providerIndexes(provider)) {
      const credential = credentialTraffic.get(index);
      if (!credential) continue;
      credentialTraffic.delete(index);
      if ((sharedIndexCount.get(index) ?? 0) > 1) continue;
      total += credential.total;
      failure += credential.failure;
      buckets.push(...(credential.buckets ?? []));
    }
    return { total, failure, buckets };
  };

  /**
   * takeCompatibilityLabelTraffic credits an OpenAI-compatible provider with the records CPA
   * labelled `openai-compatible-<name>`: the ones no key index claims, because the credential that
   * answered them is gone. Exact label only - a family name, a display name or a substring would be
   * a guess, and a wrong one reads as real traffic. An entry CPA holds without a name is labelled
   * with the shared `openai-compatibility` bucket instead, which no one provider can claim.
   */
  const takeCompatibilityLabelTraffic = (provider: ProviderItem) => {
    const none = { total: 0, failure: 0, buckets: [] as TrafficBucket[] };
    if (provider.family !== OPENAI_COMPATIBILITY_FAMILY || !provider.upstream_name) return none;
    const entry = exactTrafficMap.get(foldedLabel(provider.upstream_name));
    if (!entry || entry.consumed) return none;
    entry.consumed = true;
    return { total: entry.total, failure: entry.failure, buckets: entry.buckets };
  };

  const summarizeTraffic = (...shares: { total: number; failure: number; buckets: TrafficBucket[] }[]) => {
    const total = shares.reduce((sum, share) => sum + share.total, 0);
    const failure = shares.reduce((sum, share) => sum + share.failure, 0);
    const success = Math.max(0, total - failure);
    return {
      total,
      success,
      failure,
      successRate: total > 0 ? (success / total) * 100 : null,
      buckets: mergeTrafficBuckets(shares.flatMap((share) => share.buckets)),
    };
  };

  // 2. Build credentials lookup map. The gateway's own per-type tally - how many
  //    credentials a type holds and how many of them are switched off - is kept
  //    beside it, because that tally is what tells a channel switched off
  //    wholesale from one whose remaining credentials still serve.
  //    CPA files the runtime entries of configured `{family}-api-key` keys under
  //    the family's type too, so the tally is split: a channel row counts and
  //    reads only the auth files, a configured family row only its API keys.
  //    A tally that predates the split carries no API-key share and is read whole.
  const credsMap = new Map<string, number>();
  const authFileCredsMap = new Map<string, { count: number; disabled: number }>();
  const apiKeyCredsMap = new Map<string, { count: number; disabled: number }>();
  const preSplitTypes = new Set<string>();
  for (const item of authFilesByType) {
    if (!item.type || item.count <= 0) continue;
    const key = normalizeProviderKey(item.type);
    const apiKeys = item.api_keys ?? 0;
    const apiKeysDisabled = item.api_keys_disabled ?? 0;
    const files = { count: item.count - apiKeys, disabled: (item.disabled || 0) - apiKeysDisabled };
    if (files.count > 0) {
      credsMap.set(key, files.count);
      authFileCredsMap.set(key, files);
    }
    if (item.api_keys === undefined) {
      preSplitTypes.add(key);
    }
    apiKeyCredsMap.set(
      key,
      item.api_keys === undefined ? { count: item.count, disabled: item.disabled || 0 } : { count: apiKeys, disabled: apiKeysDisabled },
    );
  }
  // The live count mixes in API keys, so it stands in for an auth-file count only
  // while the tally itself is unknown.
  if (!hasCredentialTally) {
    for (const op of overviewProviders) {
      if (op.credentials > 0) {
        const key = normalizeProviderKey(op.id);
        if (!credsMap.has(key)) credsMap.set(key, op.credentials);
      }
    }
  }

  const resolveCredentials = (candidateKeys: (string | undefined)[], fallback = 0): number => {
    for (const candidate of candidateKeys) {
      if (!candidate) continue;
      const key = normalizeProviderKey(candidate);
      if (credsMap.has(key)) {
        return credsMap.get(key)!;
      }
    }
    return fallback;
  };

  /**
   * areAllCredentialsDisabled answers "does the gateway hold no enabled
   * credential for this provider?"
   *
   * Exact normalized keys only. Unlike traffic, which falls back to containment
   * matching because CPA labels a queue by upstream name, this claim rests on the
   * credentials of one auth-file type; a looser match would read a channel as off
   * on another channel's evidence. The keys are ordered by how directly they name
   * the row's own credentials, and the first type CPA actually holds credentials
   * for is the one that answers: summing a second, different type would let one
   * channel's live file vouch for another channel's switched-off set.
   */
  const areAllCredentialsDisabled = (
    candidateKeys: (string | undefined)[],
    tally: Map<string, { count: number; disabled: number }> = authFileCredsMap,
  ): boolean => {
    for (const candidate of candidateKeys) {
      if (!candidate) continue;
      const health = tally.get(normalizeProviderKey(candidate));
      if (health && health.count > 0) return health.disabled >= health.count;
    }
    return false;
  };

  /**
   * cpaName is the name CPA itself carries for a provider, and the only name a row may hold an
   * identity through. An OpenAI-compatible entry's records are labelled with this name, and the
   * console lets an operator override the display name it shows instead: a rename must not hand a
   * relay the channel whose name it borrows. CPA names the positional families itself, and only an
   * OpenAI-compatible entry carries this name in its payload.
   */
  const cpaName = (provider: ProviderItem): string =>
    provider.family === OPENAI_COMPATIBILITY_FAMILY ? (provider.upstream_name || '').trim() : '';

  /**
   * ownedCredentialKeys names the auth-file types a configured provider may take
   * its disabled state from.
   *
   * A configured provider is not itself a credential type, and the tally covers
   * every auth-file type: matching on the provider's names alone would let an
   * openai-compatibility relay that happens to be called "gemini" read as off
   * while its own key still serves. A `{family}-api-key` provider's family names
   * the credentials it holds, and a row the console presents as a channel holds
   * that channel's files; no other name of a configured row does.
   */
  const ownedCredentialKeys = (provider: ProviderItem, isOAuth: boolean): string[] => {
    const keys = [normalizeProviderKey(provider.family)];
    if (!isOAuth) return keys;
    const identity = cpaName(provider);
    if (identity && isOAuthChannel(identity, undefined, pluginOAuthIds)) {
      keys.push(normalizeProviderKey(identity));
    }
    return keys;
  };

  // Helper to register all aliases of a provider as claimed
  const markClaimed = (...keys: (string | undefined)[]) => {
    for (const k of keys) {
      if (!k) continue;
      const norm = normalizeProviderKey(k);
      if (norm) claimedKeys.add(norm);
    }
  };

  const isClaimed = (...keys: (string | undefined)[]) => {
    for (const k of keys) {
      if (!k) continue;
      const norm = normalizeProviderKey(k);
      if (norm && claimedKeys.has(norm)) return true;
    }
    return false;
  };

  // 3. Primary pass: process all active configured AI providers from settings. Every configured
  //    provider is its own row, whatever it is called: two keys of a family share a default name,
  //    and skipping the second one on a name collision left it with no row and no traffic at all.
  for (const cp of configuredProviders) {

    // A row of one of CPA's API-key families (codex, claude, xai, ...) is an API-key provider by
    // construction, even though several of those family ids also name OAuth channels. Only an
    // OpenAI-compatible provider can stand for a channel, and only through the name CPA carries for
    // it - the name its requests are labelled with - because the display name is an operator
    // preference this console stores and can change.
    const identity = cpaName(cp);
    const isOAuth = identity !== '' && isOAuthChannel(identity, undefined, pluginOAuthIds);
    const normIdentity = normalizeProviderKey(identity);

    // A channel row takes the channel's name unless the operator named it: a name that only
    // repeats CPA's own is the default, not an override.
    const isNamedByOperator = Boolean(cp.name) && cp.name !== identity;
    const name = isOAuth && !isNamedByOperator
      ? providerDisplayName(identity, pluginTitles)
      : (cp.name || cp.upstream_name || cp.id);

    const mark = resolveProviderMark({ ...cp, family: isOAuth ? normIdentity : cp.family, is_oauth: isOAuth }, { providerIcons: customIcons, pluginLogos, isProviderCatalogUnknown });

    let configuredCreds = 0;
    if (cp.key_entries && cp.key_entries.length > 0) {
      configuredCreds = cp.key_entries.length;
    } else if (cp.auth_indexes && cp.auth_indexes.length > 0) {
      configuredCreds = cp.auth_indexes.length;
    } else if (cp.key_configured || cp.api_key) {
      configuredCreds = 1;
    }
    const credentials = isOAuth ? resolveCredentials([identity], configuredCreds) : configuredCreds;
    const disabled = cp.disabled
      || areAllCredentialsDisabled(ownedCredentialKeys(cp, isOAuth), isOAuth ? authFileCredsMap : apiKeyCredsMap);

    const traffic = summarizeTraffic(
      takeOwnKeyTraffic(cp),
      // A row CPA names after a channel keeps the label match channel rows have always used (exact
      // first, then containment for a channel whose label is spelled differently). Anything else
      // takes only the exact label CPA derives from its own name.
      isOAuth ? resolveTraffic([identity]) : takeCompatibilityLabelTraffic(cp),
    );

    // A row claims the identities its own requests are labelled with. An OpenAI-compatible provider
    // is labelled with its own name (`openai-compatible-<name>`), so it claims that name and the
    // gateway's label row for it merges into this row instead of rendering a second time. A
    // `{family}-api-key` provider is labelled with its family's name, which belongs to the family's
    // OAuth channel - so it claims nothing. Never the display name: it is a console preference, and
    // claiming it would hide the row whose real name it borrows.
    markClaimed(identity);

    const oauthChannelId = isOAuth ? (OAUTH_CHANNEL_META_BY_NORM[normIdentity]?.canonicalId ?? identity) : cp.id;

    result.push({
      key: `configured:${cp.id}`,
      id: isOAuth ? oauthChannelId : cp.id,
      providerId: cp.id,
      name,
      kind: isOAuth ? 'oauth' : 'ai_provider',
      managementTarget: isOAuth ? 'auth_files' : 'api_connections',
      family: cp.family,
      ...mark,
      iconId: mark.iconId ?? '',
      credentials,
      total: traffic.total,
      success: traffic.success,
      failure: traffic.failure,
      successRate: traffic.successRate,
      buckets: traffic.buckets,
      disabled,
      models: cp.models,
      modelsCount: cp.models?.length,
      baseUrl: cp.base_url,
      protocol: cp.protocol,
    });
  }

  // 4. Secondary pass: process active auth-file channels that possess valid credentials
  for (const item of authFilesByType) {
    if (!item.type || item.count <= 0) continue;
    if (isClaimed(item.type)) continue;

    const normType = normalizeProviderKey(item.type);
    // A type whose every entry is a configured API key has no channel of its own:
    // those keys are the configured family rows above.
    const channelFiles = authFileCredsMap.get(normType);
    if (!channelFiles) continue;
    const isOAuth = isOAuthChannel(item.type, undefined, pluginOAuthIds);
    // A split tally (`api_keys !== undefined`) proves the remaining `channelFiles` are
    // real non-API-key auth files (e.g. a Vertex service account, a Gemini auth file, or
    // an auth-file provider not yet in OAUTH_CHANNEL_META). On a pre-split tally
    // (`api_keys === undefined`), only known OAuth channels are trusted to be auth files
    // because API-key families like `gemini` may be mixed into `count`.
    if (!isOAuth && item.api_keys === undefined) continue;

    const meta = isOAuth ? OAUTH_CHANNEL_META_BY_NORM[normType] : undefined;
    const name = providerDisplayName(item.type, pluginTitles);
    const mark = resolveProviderMark({ id: item.type, family: item.type, name: item.type, is_oauth: isOAuth, aliases: [normType] }, { providerIcons: customIcons, pluginLogos, isProviderCatalogUnknown });

    const traffic = isOAuth ? resolveTraffic([item.type]) : resolveExactTraffic(item.type);

    markClaimed(item.type, normType);

    result.push({
      key: isOAuth ? `oauth:${normType}` : `traffic:${item.type}`,
      id: item.type,
      name,
      kind: isOAuth ? 'oauth' : 'ai_provider',
      managementTarget: 'auth_files',
      family: item.type,
      ...mark,
      iconId: mark.iconId ?? '',
      credentials: channelFiles.count,
      total: traffic.total,
      success: traffic.success,
      failure: traffic.failure,
      successRate: traffic.successRate,
      buckets: traffic.buckets,
      disabled: areAllCredentialsDisabled([item.type]),
      protocol: isOAuth ? (meta?.protocol || 'OAuth') : undefined,
    });
  }

  // 5. Tertiary pass: fallback to overviewProviders when the credential tally could not be read,
  // when a pre-split tally (`api_keys === undefined`) left a non-OAuth type unresolved, or when
  // the configured provider catalog is unknown (`isProviderCatalogUnknown`).
  //
  // Once both the split tally and the provider catalog are known, every non-API-key auth file
  // already has its row from Pass 4 and every configured AI provider has its row from Pass 3;
  // remaining overview buckets belong only to API keys (including non-OAuth families like
  // `gemini`, `vertex`, and `interactions`, or stale keys from deleted providers) and must not
  // emit duplicate or phantom rows.
  const configuredFamilies = new Set(
    configuredProviders
      .filter((cp) => cp.family && cp.family !== OPENAI_COMPATIBILITY_FAMILY)
      .map((cp) => normalizeProviderKey(cp.family)),
  );
  for (const op of overviewProviders) {
    if (op.credentials <= 0) continue;
    if (isClaimed(op.id)) continue;

    const normId = normalizeProviderKey(op.id);
    const isOAuth = isOAuthChannel(op.id, undefined, pluginOAuthIds);
    if (hasCredentialTally) {
      if (isOAuth) continue;
      const canFallback = (isProviderCatalogUnknown || preSplitTypes.has(normId)) && !configuredFamilies.has(normId);
      if (!canFallback) continue;
    }
    const meta = isOAuth ? OAUTH_CHANNEL_META_BY_NORM[normId] : undefined;
    const channelFamily = meta?.canonicalId ?? normId;
    const name = providerDisplayName(op.id, pluginTitles);
    const mark = resolveProviderMark({ id: op.id, family: channelFamily, name: op.id, is_oauth: isOAuth }, { providerIcons: customIcons, pluginLogos, isProviderCatalogUnknown });

    const traffic = resolveTraffic([op.id]);

    markClaimed(op.id, normId);

    result.push({
      key: isOAuth ? `oauth:${normId}` : `traffic:${op.id}`,
      id: op.id,
      name,
      kind: isOAuth ? 'oauth' : 'ai_provider',
      managementTarget: isOAuth ? 'auth_files' : 'api_connections',
      family: channelFamily,
      ...mark,
      iconId: mark.iconId ?? '',
      credentials: op.credentials,
      total: traffic.total,
      success: traffic.success,
      failure: traffic.failure,
      successRate: traffic.successRate,
      buckets: traffic.buckets,
      disabled: areAllCredentialsDisabled([op.id], authFileCredsMap.has(normId) ? authFileCredsMap : apiKeyCredsMap),
      protocol: isOAuth ? (meta?.protocol || 'OAuth') : undefined,
    });
  }

  // 6. Two-level stable sort: enabled rows always precede disabled ones, then
  //    request volume descending inside each group. A disabled channel's requests
  //    are history rather than capacity in play, so its volume never lifts it
  //    above a channel that can still serve.
  result.sort((a, b) => {
    if (a.disabled !== b.disabled) {
      return a.disabled ? 1 : -1;
    }
    if (a.total !== b.total) {
      return b.total - a.total;
    }
    if (a.credentials !== b.credentials) {
      return b.credentials - a.credentials;
    }
    return a.name.localeCompare(b.name);
  });

  return result;
}

/** Resolve the console management route for an aggregated provider row. */
export function providerManagementPath(provider: Pick<AggregatedProvider, 'id' | 'providerId' | 'managementTarget'>): string {
  if (provider.managementTarget === 'auth_files') {
    return `/auth-files?provider=${encodeURIComponent(provider.id)}`;
  }
  const target = provider.providerId || provider.id;
  return `/api-connections?provider=${encodeURIComponent(target)}`;
}

/** Compute high-level summary statistics from aggregated providers. */
export function computeProviderSummary(providers: AggregatedProvider[]): ProviderSummaryStats {
  let totalCredentials = 0;
  let totalRequests = 0;
  let totalSuccess = 0;
  let totalFailure = 0;
  let oauthCount = 0;
  let aiProviderCount = 0;

  for (const p of providers) {
    totalCredentials += p.credentials;
    totalRequests += p.total;
    totalSuccess += p.success;
    totalFailure += p.failure;
    if (p.kind === 'oauth') {
      oauthCount++;
    } else {
      aiProviderCount++;
    }
  }

  const overallSuccessRate = totalRequests > 0 ? (totalSuccess / totalRequests) * 100 : null;

  return {
    totalProviders: providers.length,
    totalCredentials,
    totalRequests,
    totalSuccess,
    totalFailure,
    overallSuccessRate,
    oauthCount,
    aiProviderCount,
  };
}
