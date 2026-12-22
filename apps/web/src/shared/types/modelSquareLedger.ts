import type { ModelPrice, PricingProvider, PricingResponse } from './pricing';
import type { ModelSquareRoute } from './modelSquare';
import type { UsageFacetsResponse } from './usageEvents';
import { EVENT_PRESETS } from './usageEventQuery';

/**
 * The one place Model Square meets the price book and the request records.
 *
 * Requests are counted by the client-visible call name. Prices belong to the routed upstream
 * and channel. Keeping both identities here prevents a prefix or alias becoming a price key.
 *
 * The directory stays authoritative: both neighbours are optional inputs, and a read that failed
 * or has not arrived is `unknown`, never a price of nothing or a count of zero.
 */

/** The window the directory counts recent requests over; a key of the request list's presets. */
export const MODEL_REQUEST_PRESET = '24h';

/**
 * The request records return at most this many values per facet, busiest first. A full list
 * therefore says nothing about a model it leaves out, and its count stays unknown.
 */
const USAGE_FACET_VALUE_CAP = 200;

export type ModelPriceState =
  | { status: 'unknown' }
  | { status: 'unpriced' }
  | { status: 'priced'; price: ModelPrice };

export interface ModelLedgerEntry {
  price: ModelPriceState;
  pricingTargets: ModelPricingTarget[];
  /** Requests in the recent window; `undefined` when the count is not known. */
  recentRequests?: number;
}

export interface ModelLedger {
  entryFor: (identity: string) => ModelLedgerEntry;
}

export interface ModelPricingTarget {
  model: string;
  channel?: string;
  channelLabel?: string;
  price?: ModelPrice;
}

const UNKNOWN_ENTRY: ModelLedgerEntry = { price: { status: 'unknown' }, pricingTargets: [] };

/** The price book channel a route is priced in, when its provider lists the routed upstream model. */
function routeChannel(route: ModelSquareRoute, pricing: PricingResponse) {
  const provider = pricing.providers?.find(provider => provider.id === route.provider_id);
  return provider?.channel && route.upstream_model && provider.models.includes(route.upstream_model) ? provider : undefined;
}

export function modelPricingTargets(identity: string, pricing: PricingResponse, routes: readonly ModelSquareRoute[]): ModelPricingTarget[] {
  const targets = new Map<string, ModelPricingTarget>();
  const matching = routes.filter(route => route.call_point === identity);
  for (const route of matching) {
    const provider = routeChannel(route, pricing);
    if (!provider?.channel) continue;
    const model = route.upstream_model;
    const channel = provider.channel;
    const price = pricing.channel_models?.find(price => price.channel === channel && price.model === model)
      ?? pricing.models.find(price => price.model === model);
    targets.set(JSON.stringify([channel, model]), { model, channel, channelLabel: provider.name, price });
  }
  // A directory entry without route provenance can still edit an exact shared catalog identity.
  if (targets.size === 0 && matching.length === 0 && [...pricing.models, ...pricing.unpriced].some(row => row.model === identity)) {
    targets.set(identity, { model: identity, price: pricing.models.find(price => price.model === identity) });
  }
  return [...targets.values()];
}

/**
 * The pricing target one connection's route edits, among those its call name already has. Which
 * models a channel lists was settled when those were made; one key of a connection need not list
 * what another does, though both are priced in its channel.
 */
export function routePricingTarget(route: ModelSquareRoute, pricing: PricingResponse | undefined, targets: readonly ModelPricingTarget[]): ModelPricingTarget | undefined {
  const channel = pricing?.providers?.find(provider => provider.id === route.provider_id)?.channel;
  return channel ? targets.find(target => target.channel === channel && target.model === route.upstream_model) : undefined;
}

interface IndexedPricing {
  providers: Map<string, { provider: PricingProvider; models: ReadonlySet<string> }>;
  channelPrices: Map<string, Map<string, ModelPrice>>;
  priced: Map<string, ModelPrice>;
  knownModels: Set<string>;
}

function indexPricing(pricing: PricingResponse): IndexedPricing {
  const providers = new Map<string, { provider: PricingProvider; models: ReadonlySet<string> }>();
  for (const provider of pricing.providers ?? []) {
    if (!providers.has(provider.id)) {
      providers.set(provider.id, { provider, models: new Set(provider.models) });
    }
  }
  const channelPrices = new Map<string, Map<string, ModelPrice>>();
  for (const price of pricing.channel_models ?? []) {
    if (!price.channel) continue;
    let byModel = channelPrices.get(price.channel);
    if (!byModel) {
      byModel = new Map<string, ModelPrice>();
      channelPrices.set(price.channel, byModel);
    }
    if (!byModel.has(price.model)) byModel.set(price.model, price);
  }
  const priced = new Map<string, ModelPrice>();
  const knownModels = new Set<string>();
  for (const model of pricing.models) {
    if (!priced.has(model.model)) priced.set(model.model, model);
    knownModels.add(model.model);
  }
  for (const row of pricing.unpriced) knownModels.add(row.model);
  return { providers, channelPrices, priced, knownModels };
}

function indexedPricingTargets(
  identity: string,
  indexed: IndexedPricing,
  matching: readonly ModelSquareRoute[],
): ModelPricingTarget[] {
  const targets = new Map<string, ModelPricingTarget>();
  for (const route of matching) {
    if (!route.upstream_model) continue;
    const matched = indexed.providers.get(route.provider_id);
    if (!matched || !matched.provider.channel || !matched.models.has(route.upstream_model)) continue;
    const { provider } = matched;
    const model = route.upstream_model;
    const channel = provider.channel;
    const price = indexed.channelPrices.get(channel)?.get(model) ?? indexed.priced.get(model);
    targets.set(JSON.stringify([channel, model]), { model, channel, channelLabel: provider.name, price });
  }
  if (targets.size === 0 && matching.length === 0 && indexed.knownModels.has(identity)) {
    targets.set(identity, { model: identity, price: indexed.priced.get(identity) });
  }
  return [...targets.values()];
}

export function buildModelLedger(identities: readonly string[], pricing?: PricingResponse, facets?: UsageFacetsResponse, routes: readonly ModelSquareRoute[] = []): ModelLedger {
  const indexed = pricing ? indexPricing(pricing) : undefined;
  const routesByCallPoint = new Map<string, ModelSquareRoute[]>();
  if (indexed) {
    for (const route of routes) {
      const bucket = routesByCallPoint.get(route.call_point);
      if (bucket) bucket.push(route);
      else routesByCallPoint.set(route.call_point, [route]);
    }
  }
  const aliases = facets?.facets.model_aliases;
  const requests = new Map((aliases ?? []).map(facet => [facet.value, facet.requests]));
  const isRequestListComplete = aliases !== undefined && aliases.length < USAGE_FACET_VALUE_CAP;

  const entries = new Map<string, ModelLedgerEntry>();
  for (const identity of identities) {
    const pricingTargets = indexed ? indexedPricingTargets(identity, indexed, routesByCallPoint.get(identity) ?? []) : [];
    const price = pricingTargets.length === 1 ? pricingTargets[0].price : indexed?.priced.get(identity);
    const entry: ModelLedgerEntry = { price: { status: 'unknown' }, pricingTargets };
    if (indexed) {
      // A name the book does not list has no price row, which is exactly what unpriced means.
      entry.price = price ? { status: 'priced', price } : { status: 'unpriced' };
      if (pricingTargets.length > 1) entry.price = { status: 'unknown' };
    }
    entry.recentRequests = requests.get(identity) ?? (isRequestListComplete ? 0 : undefined);
    entries.set(identity, entry);
  }
  return { entryFor: identity => entries.get(identity) ?? UNKNOWN_ENTRY };
}

/** The request records narrowed to one call name over the window the directory counts. */
export function modelRequestsLink(identity: string): string {
  if (!Object.prototype.hasOwnProperty.call(EVENT_PRESETS, MODEL_REQUEST_PRESET)) throw new Error(`unknown request preset: ${MODEL_REQUEST_PRESET}`);
  const params = new URLSearchParams({ preset: MODEL_REQUEST_PRESET });
  params.set('model_alias', identity);
  return `/usage/events?${params.toString()}`;
}

/** The query the 24-hour request count is read with. */
export const MODEL_REQUEST_FACET_QUERY = new URLSearchParams({ preset: MODEL_REQUEST_PRESET }).toString();
