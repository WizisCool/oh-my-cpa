import type { BrandMark, ProviderBrandSources } from '../../shared/types/brandMark';
import { resolveProviderMark } from '../../shared/types/brandMark';
import type { ModelSquareDirectory, ModelSquareEntry, ModelSquareProvider } from '../../shared/types/modelSquare';
import type { PricingProvider } from '../../shared/types/pricing';
import { providerDisplayName } from '../../shared/types/providerMetadata';

export interface ModelConnection {
  id: string;
  name: string;
  /** What kind of connection it is, in the word its address gives: an OAuth sign-in or an endpoint's host. */
  origin: string;
  mark: BrandMark;
}
export type ModelConnections = ReadonlyMap<string, ModelConnection>;

// A connection named after its own adapter ("codex") carries no name of its own, so the adapter's
// display label stands in for it.
export function describeConnection(provider: ModelSquareProvider, branding: ProviderBrandSources): ModelConnection {
  const hasOwnName = provider.name !== '' && provider.name.toLowerCase() !== provider.family.toLowerCase();
  return {
    id: provider.id,
    // Only an OAuth family is a plugin's provider; an API-key family is a dialect a plugin cannot rename.
    name: hasOwnName ? provider.name : providerDisplayName(provider.family, provider.is_oauth ? branding.pluginTitles : undefined),
    origin: provider.is_oauth ? 'OAuth' : provider.endpoint_host ?? '',
    mark: resolveProviderMark({ ...provider, base_url: provider.endpoint_host }, branding),
  };
}

/**
 * The directory with each connection once. The gateway lists one per key, and keys of a connection
 * differ in nothing a reader is shown, so the first stands for them all. A price is one of the things
 * shown: an OpenAI-compatible entry is priced by its configured name, so two the console was told to
 * call alike are one only once the price book bills them alike. Other families have one channel each.
 * `standIn` finds that first by the id of any, so an address naming one that has been folded holds.
 */
export function mergeConnectionKeys(directory: ModelSquareDirectory, priced: readonly PricingProvider[] = []): { served: ModelSquareDirectory; standIn: ReadonlyMap<string, string> } {
  const channelOf = new Map(priced.map(provider => [provider.id, provider.channel]));
  const firstOf = new Map<string, string>();
  const standIn = new Map<string, string>();
  for (const { id, family, name, endpoint_host, is_oauth, icon_id } of directory.providers) {
    const face = JSON.stringify([family, name, endpoint_host, is_oauth, icon_id, family === 'openai-compatibility' ? channelOf.get(id) ?? id : undefined]);
    if (!firstOf.has(face)) firstOf.set(face, id);
    standIn.set(id, firstOf.get(face)!);
  }
  if (firstOf.size === directory.providers.length) return { served: directory, standIn };
  const seen = new Set<string>();
  const served = {
    ...directory,
    providers: directory.providers.filter(provider => standIn.get(provider.id) === provider.id),
    routes: directory.routes.flatMap(route => {
      const provider_id = standIn.get(route.provider_id) ?? route.provider_id;
      const key = JSON.stringify([provider_id, route.upstream_model, route.call_point]);
      if (seen.has(key)) return [];
      seen.add(key);
      return [provider_id === route.provider_id ? route : { ...route, provider_id }];
    }),
  };
  return { served, standIn };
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
