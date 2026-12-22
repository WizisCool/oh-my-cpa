import type { BrandMark, ProviderBrandSources } from '../../shared/types/brandMark';
import { resolveProviderMark } from '../../shared/types/brandMark';
import type { ModelSquareDirectory, ModelSquareEntry, ModelSquareProvider, ModelSquareRoute } from '../../shared/types/modelSquare';
import { routePricingTarget, type ModelPricingTarget } from '../../shared/types/modelSquareLedger';
import type { PricingResponse } from '../../shared/types/pricing';
import { providerDisplayName } from '../../shared/types/providerMetadata';

export interface ModelConnection {
  id: string;
  /** The directory's id of each of its keys, by which the price book knows them. */
  keys: readonly string[];
  name: string;
  /** What kind of connection it is, in the word its address gives: an OAuth sign-in or an endpoint's host. */
  origin: string;
  mark: BrandMark;
}
export type ModelConnections = ReadonlyMap<string, ModelConnection>;

type ConnectedProvider = ModelSquareProvider & { keys?: readonly string[] };

// A connection named after its own adapter ("codex") carries no name of its own, so the adapter's
// display label stands in for it.
export function describeConnection(provider: ConnectedProvider, branding: ProviderBrandSources): ModelConnection {
  const hasOwnName = provider.name !== '' && provider.name.toLowerCase() !== provider.family.toLowerCase();
  return {
    id: provider.id,
    keys: provider.keys ?? [provider.id],
    // Only an OAuth family is a plugin's provider; an API-key family is a dialect a plugin cannot rename.
    name: hasOwnName ? provider.name : providerDisplayName(provider.family, provider.is_oauth ? branding.pluginTitles : undefined),
    origin: provider.is_oauth ? 'OAuth' : provider.endpoint_host ?? '',
    mark: resolveProviderMark({ ...provider, base_url: provider.endpoint_host }, branding),
  };
}

/**
 * The directory with each connection once. The gateway lists a native connection once per key, and
 * its keys differ in nothing a reader is shown, so the first stands for them all. An OpenAI-compatible
 * entry already holds its keys and is priced by its configured name, which the console may show under
 * another, so two of them stay apart even where they read alike.
 */
export function mergeConnectionKeys(directory: ModelSquareDirectory): ModelSquareDirectory & { providers: ConnectedProvider[] } {
  const firstOf = new Map<string, string>();
  const standIn = new Map<string, string>();
  const keysOf = new Map<string, string[]>();
  for (const { id, family, name, endpoint_host, is_oauth, icon_id } of directory.providers) {
    const face = family === 'openai-compatibility' ? id : JSON.stringify([family, name, endpoint_host, is_oauth, icon_id]);
    if (!firstOf.has(face)) firstOf.set(face, id);
    const first = firstOf.get(face)!;
    standIn.set(id, first);
    keysOf.set(first, [...keysOf.get(first) ?? [], id]);
  }
  if (firstOf.size === directory.providers.length) return directory;
  const seen = new Set<string>();
  return {
    ...directory,
    providers: directory.providers.filter(provider => standIn.get(provider.id) === provider.id).map(provider => ({ ...provider, keys: keysOf.get(provider.id) })),
    routes: directory.routes.flatMap(route => {
      const provider_id = standIn.get(route.provider_id) ?? route.provider_id;
      const key = JSON.stringify([provider_id, route.upstream_model, route.call_point]);
      if (seen.has(key)) return [];
      seen.add(key);
      return [provider_id === route.provider_id ? route : { ...route, provider_id }];
    }),
  };
}

/** The price a connection's row edits: the one a key of it that lists the model is billed at. */
export function connectionPricingTarget(route: ModelSquareRoute, connection: ModelConnection, pricing: PricingResponse | undefined, targets: readonly ModelPricingTarget[]): ModelPricingTarget | undefined {
  for (const provider_id of connection.keys) {
    const target = routePricingTarget({ ...route, provider_id }, pricing, targets);
    if (target) return target;
  }
  return undefined;
}

/** A connection answering one call name, with the upstream models it answers it with. */
export interface ServingConnection {
  connection: ModelConnection;
  upstreams: readonly string[];
}

/** Who answers a call name, each once and always in the directory's order, so rows compare at a glance. */
export function servingConnections(entry: ModelSquareEntry, connections: ModelConnections): ServingConnection[] {
  const upstreams = new Map<string, string[]>();
  for (const { provider_id: id, upstream_model: model } of entry.routes) {
    const models = upstreams.get(id) ?? [];
    if (model && !models.includes(model)) models.push(model);
    upstreams.set(id, models);
  }
  return [...connections.values()].flatMap(connection => {
    const models = upstreams.get(connection.id);
    return models ? [{ connection, upstreams: models }] : [];
  });
}
