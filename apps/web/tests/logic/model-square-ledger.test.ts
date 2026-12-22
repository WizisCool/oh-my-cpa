import assert from 'node:assert/strict';
import { test } from 'vitest';
import { mergeConnectionKeys } from '../../src/features/modelSquare/modelConnections.ts';
import { buildModelLedger, modelPricingTargets, modelRequestsLink, routePricingTarget, MODEL_REQUEST_FACET_QUERY } from '../../src/shared/types/modelSquareLedger.ts';
import { readEventQuery } from '../../src/shared/types/usageEventQuery.ts';
import { USAGE_MULTI_FILTER_KEYS, type UsageFacetsResponse } from '../../src/shared/types/usageEvents.ts';
import type { PricingResponse } from '../../src/shared/types/pricing.ts';

const USAGE = { requests: 12, priced_requests: 12, cost_usd: 0.5 };
const PRICE = { model: 'gpt-5', prompt_price_per_1m: 1.25, completion_price_per_1m: 10, cache_read_price_per_1m: 0, cache_write_price_per_1m: 0, price_multiplier: 1, tiers: null, source: 'openrouter', upstream_id: 'openai/gpt-5', match_kind: 'exact', synced_at_ms: 0, updated_at_ms: 0, usage_30d: USAGE } as const;
const PRICING = { source: 'openrouter', models: [PRICE], unpriced: [{ model: 'team/fast', usage_30d: { requests: 3, priced_requests: 0, cost_usd: null }, suggestions: [] }], channels: [], upstream_count: 0, sync: { known: false, running: false, state: {} } } as unknown as PricingResponse;
const facets = (aliases: { value: string; requests: number }[]): UsageFacetsResponse => ({ window: { from: 0, to: 1, bucket_ms: 1 }, facets: { model_aliases: aliases } } as unknown as UsageFacetsResponse);
const IDENTITIES = ['gpt-5', 'team/fast', 'runtime-only'];

test('a price and a request count are joined by the advertised call name', () => {
  const ledger = buildModelLedger(IDENTITIES, PRICING, facets([{ value: 'gpt-5', requests: 40 }, { value: 'upstream/gpt-5', requests: 9 }]));
  const priced = ledger.entryFor('gpt-5');
  assert.equal(priced.price.status, 'priced');
  assert.equal(priced.price.status === 'priced' && priced.price.price.completion_price_per_1m, 10);
  assert.equal(priced.recentRequests, 40);
  assert.equal(ledger.entryFor('team/fast').price.status, 'unpriced');
  assert.equal(ledger.entryFor('team/fast').recentRequests, 0);
});
test('a name the book does not list is unpriced, and only advertised names are answered', () => {
  const ledger = buildModelLedger(IDENTITIES, PRICING, facets([]));
  assert.equal(ledger.entryFor('runtime-only').price.status, 'unpriced');
  assert.equal(ledger.entryFor('not-advertised').price.status, 'unknown');
});
test('an unread neighbour is unknown, never a missing price or a zero', () => {
  const ledger = buildModelLedger(IDENTITIES, undefined, undefined);
  for (const identity of IDENTITIES) {
    assert.equal(ledger.entryFor(identity).price.status, 'unknown');
    assert.equal(ledger.entryFor(identity).recentRequests, undefined);
  }
  assert.equal(buildModelLedger(IDENTITIES, PRICING, undefined).entryFor('gpt-5').recentRequests, undefined);
  assert.equal(buildModelLedger(IDENTITIES, undefined, facets([])).entryFor('gpt-5').recentRequests, 0);
});
test('a capped request list leaves an absent model unknown instead of zero', () => {
  const full = facets(Array.from({ length: 200 }, (_, index) => ({ value: `busy-${index}`, requests: 500 - index })));
  assert.equal(buildModelLedger(['gpt-5', 'busy-3'], PRICING, full).entryFor('gpt-5').recentRequests, undefined);
  assert.equal(buildModelLedger(['gpt-5', 'busy-3'], PRICING, full).entryFor('busy-3').recentRequests, 497);
});
test('the request link is one the request list itself accepts', () => {
  const link = modelRequestsLink('team/fast & co');
  const params = new URL(link, 'http://console.test').searchParams;
  assert.equal(new URL(link, 'http://console.test').pathname, '/usage/events');
  assert.equal(params.get('model_alias'), 'team/fast & co');
  assert.ok((USAGE_MULTI_FILTER_KEYS as readonly string[]).includes('model_alias'));
  assert.equal(readEventQuery(params).preset, '24h');
  assert.equal(readEventQuery(new URLSearchParams(MODEL_REQUEST_FACET_QUERY)).preset, '24h');
});
test('each connection of a name priced apart finds its own channel target and price', () => {
  const routes = [
    { provider_id: 'deepseek', upstream_model: 'deepseek-flash', call_point: 'deepseek-v4.1-flash' },
    { provider_id: 'opencode', upstream_model: 'deepseek-v4.1-flash', call_point: 'deepseek-v4.1-flash' },
    { provider_id: 'opencode', upstream_model: 'unlisted', call_point: 'deepseek-v4.1-flash' },
  ];
  const provider = (id: string, channel: string, models: string[]) => ({ id, family: 'openai-compatibility', name: id, channel, priority: 0, is_oauth: false, models });
  const pricing = {
    ...PRICING,
    providers: [provider('deepseek', 'ds', ['deepseek-flash']), provider('opencode', 'oc', ['deepseek-v4.1-flash'])],
    channel_models: [{ ...PRICE, model: 'deepseek-v4.1-flash', channel: 'oc', prompt_price_per_1m: 0.3 }],
  } as unknown as PricingResponse;
  const { pricingTargets } = buildModelLedger(['deepseek-v4.1-flash'], pricing, undefined, routes).entryFor('deepseek-v4.1-flash');
  assert.equal(pricingTargets.length, 2);
  const alias = routePricingTarget(routes[0], pricing, pricingTargets);
  assert.deepEqual([alias?.channel, alias?.model, alias?.price], ['ds', 'deepseek-flash', undefined]);
  const direct = routePricingTarget(routes[1], pricing, pricingTargets);
  assert.deepEqual([direct?.channel, direct?.model, direct?.price?.prompt_price_per_1m], ['oc', 'deepseek-v4.1-flash', 0.3]);
  // A route its provider does not list, or an unread price book, has no target of its own.
  assert.equal(routePricingTarget(routes[2], pricing, pricingTargets), undefined);
  assert.equal(routePricingTarget(routes[1], undefined, pricingTargets), undefined);
  // Indexed buildModelLedger matches direct modelPricingTargets semantics, including first-match priority.
  const duplicatePricing = {
    ...pricing,
    models: [
      { ...PRICE, model: 'deepseek-flash', prompt_price_per_1m: 0.11 },
      { ...PRICE, model: 'deepseek-flash', prompt_price_per_1m: 0.99 },
    ],
    channel_models: [
      { ...PRICE, model: 'deepseek-v4.1-flash', channel: 'oc', prompt_price_per_1m: 0.3 },
      { ...PRICE, model: 'deepseek-v4.1-flash', channel: 'oc', prompt_price_per_1m: 0.9 },
    ],
    providers: [
      provider('deepseek', 'ds', ['deepseek-flash']),
      provider('deepseek', 'ds-dup', ['deepseek-flash']),
      provider('opencode', 'oc', ['deepseek-v4.1-flash']),
    ],
  } as unknown as PricingResponse;
  const ledgerEntry = buildModelLedger(['deepseek-v4.1-flash', 'team/fast'], duplicatePricing, undefined, routes);
  assert.deepEqual(
    ledgerEntry.entryFor('deepseek-v4.1-flash').pricingTargets,
    modelPricingTargets('deepseek-v4.1-flash', duplicatePricing, routes),
  );
  assert.deepEqual(
    ledgerEntry.entryFor('team/fast').pricingTargets,
    modelPricingTargets('team/fast', duplicatePricing, routes),
  );
});
test('a name left without a connection keeps its price and offers no target to edit', () => {
  // The directory answers such a name with a route to nobody, as when its only connection is switched off.
  const { price, pricingTargets } = buildModelLedger(['gpt-5'], PRICING, undefined, [{ provider_id: '', upstream_model: '', call_point: 'gpt-5' }]).entryFor('gpt-5');
  assert.equal(price.status, 'priced');
  assert.deepEqual(pricingTargets, []);
});
test('a model only a later key of a connection lists keeps its channel price', () => {
  const key = (id: string) => ({ id, family: 'claude', name: 'claude', endpoint_host: 'api.example', is_oauth: false });
  const route = (provider_id: string, upstream_model: string) => ({ provider_id, upstream_model, call_point: 'gpt-5' });
  const directory = { models: [], model_info: {}, partial: [], providers: [key('claude-0'), key('claude-1')], routes: [route('claude-0', 'first'), route('claude-1', 'second')] };
  const pricing = {
    ...PRICING,
    providers: [{ id: 'claude-0', channel: 'claude', models: ['first'] }, { id: 'claude-1', channel: 'claude', models: ['second'] }],
    channel_models: [{ ...PRICE, model: 'first', channel: 'claude' }, { ...PRICE, model: 'second', channel: 'claude', prompt_price_per_1m: 7 }],
  } as unknown as PricingResponse;
  const { pricingTargets } = buildModelLedger(['gpt-5'], pricing, undefined, directory.routes).entryFor('gpt-5');
  assert.deepEqual(pricingTargets.map(target => [target.model, target.price?.prompt_price_per_1m]), [['first', 1.25], ['second', 7]]);
  // The one row the two keys share still finds both.
  assert.deepEqual(mergeConnectionKeys(directory, pricing.providers).routes.map(merged => routePricingTarget(merged, pricing, pricingTargets)?.model), ['first', 'second']);
});
test('entries that read alike are one connection once the price book bills them alike', () => {
  const ids = ['openai-compat-0', 'openai-compat-1'];
  const routes = ids.map(provider_id => ({ provider_id, upstream_model: 'gpt-5', call_point: 'gpt-5' }));
  const directory = { models: [], model_info: {}, partial: [], providers: ids.map(id => ({ id, family: 'openai-compatibility', name: 'Relay', endpoint_host: 'relay.example', is_oauth: false })), routes };
  // A channel is spelled from the configured name; the directory sends the name the console shows.
  const channelsShown = (...channels: string[]) => {
    const pricing = { ...PRICING, providers: ids.map((id, index) => ({ id, name: 'Relay', channel: channels[index], models: ['gpt-5'] })) } as unknown as PricingResponse;
    const { pricingTargets } = buildModelLedger(['gpt-5'], pricing, undefined, routes).entryFor('gpt-5');
    return mergeConnectionKeys(directory, pricing.providers).routes.map(route => routePricingTarget(route, pricing, pricingTargets)?.channel);
  };
  assert.deepEqual(channelsShown('openai-compatible-relay', 'openai-compatible-relay'), ['openai-compatible-relay']);
  assert.deepEqual(channelsShown('openai-compatible-north', 'openai-compatible-south'), ['openai-compatible-north', 'openai-compatible-south']);
  // Unread, the price book settles nothing, and an address that names either still finds it.
  assert.equal(mergeConnectionKeys(directory), directory);
});
