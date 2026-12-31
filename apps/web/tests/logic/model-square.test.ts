import assert from 'node:assert/strict';
import { test } from 'vitest';
import { buildModelSquareEntries, buildModelReferenceLinks, isModelCatalogRefreshResult, isSafeReferenceURL, referenceContextWindow, resolveModelManufacturer, type ModelSquareDirectory, type ModelReference } from '../../src/shared/types/modelSquare.ts';
import {
  buildModelListings, countMakers, filterModelListings, formatContextWindow, formatModelSort, formatPriceSpan, groupByMaker, highlightPattern, isInScope,
  modelGeneration, nextModelSort, parseModelSort, readModelPrice, searchPhrases, sortModelListings, splitCallName, type ModelFilters, type ModelSort,
} from '../../src/features/modelSquare/modelListing.ts';
import { compareListings, modelDisplayName } from '../../src/features/modelSquare/modelSpecs.ts';
import { describeConnection, mergeConnectionKeys, servingConnections } from '../../src/features/modelSquare/modelConnections.ts';
import { connectionCard, specCard } from '../../src/features/modelSquare/modelTips.ts';
import { bandAround, coversView, layoutSections, rowsInBand } from '../../src/features/modelSquare/modelWindow.ts';
import type { ModelLedgerEntry } from '../../src/shared/types/modelSquareLedger.ts';
import type { ModelPrice } from '../../src/shared/types/pricing.ts';
import { LOBE_ICON_CATALOG } from '../../src/shared/types/lobeIconCatalog.ts';
import { EMPTY_MODEL_ICONS, parseModelIcons, resolveModelIconOverride, withModelIcon } from '../../src/shared/types/modelIcons.ts';

const GPT: ModelReference = {
  id: 'openai/gpt-5', name: 'GPT-5', context_length: 400_000, max_completion_tokens: 128_000,
  input_modalities: ['text', 'image', 'file'], output_modalities: ['text'], supported_parameters: ['tools', 'reasoning', 'response_format'],
  reasoning: { mandatory: false, default_enabled: true, supported_efforts: ['minimal', 'low', 'medium', 'high'], default_effort: 'medium' },
};
const DIRECTORY: ModelSquareDirectory = {
  models: ['team/fast', 'gpt-5', 'runtime-only'].map(id => ({ id, call_point: id, vision: 'unknown' })),
  model_info: { 'gpt-5': GPT },
  providers: [], partial: [], routes: [
    { provider_id: 'relay', upstream_model: 'gpt-5', call_point: 'team/fast' },
    { provider_id: 'relay', upstream_model: 'claude-sonnet-4-5', call_point: 'team/fast' },
    { provider_id: 'oauth:codex', upstream_model: 'gpt-5', call_point: 'gpt-5' },
    { provider_id: 'hidden', upstream_model: 'ghost', call_point: 'not-advertised' },
  ],
};

test('available call points remain authoritative and fanout retains distinct model profiles', () => {
  const entries = buildModelSquareEntries(DIRECTORY);
  assert.equal(entries.length, 3);
  assert.equal(entries.find(entry => entry.identity === 'team/fast')?.manufacturer.id, 'multiple');
  assert.equal(entries.find(entry => entry.identity === 'team/fast')?.profiles.length, 2);
  assert.equal(entries.find(entry => entry.identity === 'gpt-5')?.profiles[0].metadata?.context_length, 400_000);
  assert.equal(entries.find(entry => entry.identity === 'runtime-only')?.profiles[0].metadata, undefined);
  assert.equal(entries.find(entry => entry.identity === 'runtime-only')?.manufacturer.id, 'unknown');
});
const advertise = (...ids: string[]): ModelSquareDirectory => ({ models: ids.map(id => ({ id, call_point: id, vision: 'unknown' })), model_info: {}, providers: [], partial: [], routes: [] });
const search = (directory: ModelSquareDirectory, query: string, rest: Partial<ModelFilters> = {}) => filterModelListings(buildModelListings(directory), { phrases: searchPhrases(query), capabilities: [], connection: '', ...rest }).map(listing => listing.identity);

test('search reads names, makers, upstreams and connections without expanding availability', () => {
  const directory = { ...DIRECTORY, providers: [{ id: 'relay', family: 'openai-compatibility', name: 'North Relay', is_oauth: false }] };
  assert.deepEqual(search(directory, 'TEAM'), ['team/fast']);
  assert.deepEqual(search(directory, 'GPT-5'), ['gpt-5', 'team/fast']);
  assert.deepEqual(search(directory, 'OpenAI'), ['gpt-5', 'team/fast']);
  assert.deepEqual(search(directory, 'north relay'), ['team/fast']);
  assert.deepEqual(search(directory, 'not-advertised'), []);
  assert.deepEqual(search(directory, ''), ['gpt-5', 'team/fast', 'runtime-only']);
});
test('search levels the ways one name is written, and a number has to open one', () => {
  const directory = advertise('claude-opus-5-6', 'anthropic/claude-opus-5.6', 'claude-opus-4-6', 'gpt-5.6-sol', 'gemma-15b');
  for (const query of ['opus 5.6', 'Opus-5-6', 'claude opus 5.6', '5.6 opus']) assert.deepEqual(search(directory, query), ['claude-opus-5-6', 'anthropic/claude-opus-5.6'], query);
  assert.deepEqual(search(directory, 'gpt5'), ['gpt-5.6-sol']);
  assert.ok(!search(directory, '5').includes('gemma-15b'));
  // What matched is what is marked, whichever separator stands in the name.
  assert.deepEqual('claude-opus-5-6'.split(highlightPattern('opus 5.6')!), ['claude-', 'opus', '-', '5-6', '']);
  assert.equal(highlightPattern('  '), undefined);
});
test('capabilities and a connection narrow the list, and an alias only has what all its models share', () => {
  const described = { ...DIRECTORY, model_info: { ...DIRECTORY.model_info, 'claude-sonnet-4-5': { ...GPT, id: 'anthropic/claude-sonnet-4.5', supported_parameters: ['tools'], input_modalities: ['text'], reasoning: undefined } } };
  assert.deepEqual(search(described, '', { capabilities: ['tools'] }), ['gpt-5', 'team/fast']);
  assert.deepEqual(search(described, '', { capabilities: ['tools', 'image'] }), ['gpt-5']);
  assert.deepEqual(search(described, '', { capabilities: ['long'] }), []);
  assert.deepEqual(search(described, '', { connection: 'relay' }), ['team/fast']);
  // The filter and the details read the same parameters as a word on reasoning.
  const hinted = { ...DIRECTORY, model_info: { 'gpt-5': { ...GPT, reasoning: undefined, supported_parameters: ['include_reasoning'] } } };
  assert.deepEqual(search(hinted, '', { capabilities: ['reasoning'] }), ['gpt-5']);
});
test('a window is stated only when every model behind the name has one', () => {
  const windows = Object.fromEntries(buildModelListings(DIRECTORY).map(listing => [listing.identity, listing.contextWindow]));
  assert.deepEqual(windows, { 'gpt-5': 400_000, 'team/fast': undefined, 'runtime-only': undefined });
});
test('the context window reads the catalog context length of the call point or its narrowest route', () => {
  assert.equal(referenceContextWindow(DIRECTORY, 'gpt-5'), 400_000);
  assert.equal(referenceContextWindow(DIRECTORY, 'team/fast'), 400_000);
  assert.equal(referenceContextWindow({ ...DIRECTORY, model_info: {} }, 'gpt-5'), undefined);
});
test('manufacturer artwork uses canonical maker identity, not relay branding', () => {
  assert.equal(resolveModelManufacturer('team/fast', GPT).id, 'openai');
  assert.equal(resolveModelManufacturer('experimental').id, 'unknown');
  assert.equal(resolveModelManufacturer('custom', { ...GPT, id: 'custom' }).id, 'unknown');
  assert.equal(resolveModelManufacturer('research/model', { ...GPT, id: 'research/model' }).id, 'research');
  assert.equal(resolveModelManufacturer('mygptish').id, 'unknown');
  assert.equal(resolveModelManufacturer('deepseek-r1-distill-qwen-32b').id, 'deepseek');
  assert.equal(resolveModelManufacturer('gpt-5-codex', { ...GPT, id: 'openai/gpt-5-codex' }).modelIconId, 'Codex');
  assert.equal(resolveModelManufacturer('google/gemma-3').modelIconId, 'Gemma');
});
test('external references open the matched OpenRouter page, search otherwise, and never treat labels as URLs', () => {
  const links = buildModelReferenceLinks('team/fast', GPT);
  assert.deepEqual(links.map(link => link.label), ['OpenRouter', 'pi.dev']);
  assert.equal(links[0].url, 'https://openrouter.ai/openai/gpt-5');
  assert.equal(new URL(links[1].url).searchParams.get('name'), 'gpt-5');
  const unknown = buildModelReferenceLinks('strange/model & variant?x=1');
  assert.equal(new URL(unknown[0].url).searchParams.get('q'), 'model & variant?x=1');
  assert.equal(new URL(unknown[1].url).searchParams.get('name'), 'model & variant?x=1');
  for (const link of unknown) assert.equal(isSafeReferenceURL(link.url), true);
  for (const value of ['javascript:alert(1)', 'http://example.test', 'https://secret@example.test', '/relative', 'not a url']) assert.equal(isSafeReferenceURL(value), false);
});
test('duplicate routes do not duplicate profiles or model labels', () => {
  const entries = buildModelSquareEntries({ ...DIRECTORY, routes: [...DIRECTORY.routes, DIRECTORY.routes[0]] });
  assert.equal(entries.length, 3);
  assert.equal(entries.find(entry => entry.identity === 'team/fast')?.routes.length, 2);
});
test('connections naming one source model differently yield one profile, and unmatched names stay apart', () => {
  const shared: ModelReference = { id: 'meta/muse', name: 'Muse', input_modalities: [], output_modalities: [], supported_parameters: [] };
  const [entry] = buildModelSquareEntries({
    models: [{ id: 'muse', call_point: 'muse', vision: 'unknown' }], providers: [], partial: [],
    routes: [
      { provider_id: 'relay-a', upstream_model: 'a/muse', call_point: 'muse' },
      { provider_id: 'relay-b', upstream_model: 'b/muse', call_point: 'muse' },
      { provider_id: 'relay-c', upstream_model: 'c/unknown-one', call_point: 'muse' },
      { provider_id: 'relay-d', upstream_model: 'd/unknown-two', call_point: 'muse' },
    ],
    model_info: { 'a/muse': shared, 'b/muse': shared },
  });
  assert.deepEqual(entry.profiles.map(profile => profile.identity), ['a/muse', 'c/unknown-one', 'd/unknown-two']);
  assert.equal(entry.routes.length, 4);
});
test('a described profile leads even when an undescribed alias routes first', () => {
  const [entry] = buildModelSquareEntries({
    models: [{ id: 'deepseek-v4.1-flash', call_point: 'deepseek-v4.1-flash', vision: 'unknown' }], providers: [], partial: [],
    routes: [
      { provider_id: 'deepseek', upstream_model: 'deepseek-flash', call_point: 'deepseek-v4.1-flash' },
      { provider_id: 'opencode', upstream_model: 'deepseek-v4.1-flash', call_point: 'deepseek-v4.1-flash' },
    ],
    model_info: { 'deepseek-v4.1-flash': { ...GPT, id: 'deepseek/deepseek-v4.1-flash', name: 'DeepSeek V4.1 Flash' } },
  });
  assert.deepEqual(entry.profiles.map(profile => [profile.identity, profile.metadata?.name]), [['deepseek-v4.1-flash', 'DeepSeek V4.1 Flash'], ['deepseek-flash', undefined]]);
});
test('recognized manufacturer and family marks exist in the offline catalog', () => {
  for (const model of ['gpt-5', 'claude-sonnet', 'gemini-pro', 'grok-4', 'qwen3', 'deepseek-r1', 'kimi-k2', 'glm-4', 'minimax-m2', 'mistral-large', 'llama-3', 'command-r', 'seed-1', 'mimo-v2', 'mercury-2', 'index-1.9b', 'phi-4', 'nova-pro', 'ernie-4', 'hunyuan-large', 'sonar-pro', 'nemotron-70b', 'step-2']) {
    const maker = resolveModelManufacturer(model);
    for (const iconId of [maker.iconId, maker.modelIconId]) assert.ok(LOBE_ICON_CATALOG.some(item => item.id === iconId), `${model}: ${iconId}`);
  }
});
test('a generation is read from the version a name states, not from its size, date or count', () => {
  for (const [name, generation] of [['gpt-6.3-astra', 6.3], ['claude-opus-5-6', 5.6], ['claude-3-5-sonnet-20241022', 3.5], ['claude-sonnet-4-20250514', 4], ['qwen4-35b-a3b', 4], ['qwen3.8-2.4t-a95b', 3.8], ['lfm-3-1.7b', 3], ['grok-4.20', 4.2], ['o3', 3], ['gpt-oss-120b-medium', -1], ['mistral-large-2512', -1], ['mixtral-8x22b', -1], ['runtime-only', -1]] as const) assert.equal(modelGeneration(name), generation, name);
});
test('a list runs newest first and keeps one model\'s names together, its own name leading', () => {
  const directory = advertise('openai/gpt-5.9', 'gpt-5.9', 'gpt-6', 'claude-opus-4-5', 'anthropic/claude-opus-5.6', 'claude-opus-5-6');
  const listings = buildModelListings(directory);
  assert.deepEqual(listings.map(listing => listing.identity), ['gpt-6', 'gpt-5.9', 'openai/gpt-5.9', 'claude-opus-5-6', 'anthropic/claude-opus-5.6', 'claude-opus-4-5']);
  assert.equal(listings[3].nameKey, listings[4].nameKey);
  assert.deepEqual(splitCallName('team-a/openai/gpt-5:free'), { prefix: 'team-a/openai/', name: 'gpt-5', variant: ':free' });
});
test('a row names an upstream only where the call name does not already say it', () => {
  const listings = buildModelListings({ ...advertise('daily', 'claude-opus-5-6', 'ark/glm-5.4', 'fast'), routes: [
    { provider_id: 'r', upstream_model: 'gpt-6', call_point: 'daily' },
    { provider_id: 'r', upstream_model: 'anthropic/claude-opus-5.6', call_point: 'claude-opus-5-6' },
    { provider_id: 'r', upstream_model: 'glm-5.4', call_point: 'ark/glm-5.4' },
    { provider_id: 'r', upstream_model: 'gpt-6', call_point: 'fast' }, { provider_id: 's', upstream_model: 'openai/gpt-6', call_point: 'fast' }, { provider_id: 's', upstream_model: 'claude-haiku-5-5', call_point: 'fast' },
  ] });
  const upstreams = Object.fromEntries(listings.map(listing => [listing.identity, listing.upstreams]));
  assert.deepEqual(upstreams, { daily: ['gpt-6'], 'claude-opus-5-6': [], 'ark/glm-5.4': [], fast: ['gpt-6', 'claude-haiku-5-5'] });
});
test('makers with most models lead, and everyone without a section of their own shares the last', () => {
  const directory = { ...DIRECTORY, models: ['runtime-only', 'team/fast', 'gpt-5', 'claude-opus-5', 'claude-haiku-5', 'zeta/model'].map(id => ({ id, call_point: id, vision: 'unknown' as const })), model_info: { ...DIRECTORY.model_info, 'zeta/model': { ...GPT, id: 'zeta/model' } } };
  const listings = buildModelListings(directory);
  const makers = countMakers(listings);
  assert.deepEqual(makers.map(({ id, count }) => [id, count]), [['anthropic', 2], ['openai', 1], ['other', 3]]);
  // A filter leaves the order alone and drops the sections it emptied.
  const left = listings.filter(listing => !listing.identity.startsWith('claude'));
  assert.deepEqual(groupByMaker(left, makers).map(group => group.id), ['openai', 'other']);
  // A maker without a section is still an address of its own.
  const inScope = (id: string) => listings.filter(listing => isInScope(listing, { kind: 'maker', id }, () => UNREAD)).map(listing => listing.identity);
  assert.deepEqual(inScope('zeta'), ['zeta/model']);
  assert.equal(inScope('other').length, 3);
  assert.deepEqual(inScope('absent'), []);
});

const UNREAD: ModelLedgerEntry = { price: { status: 'unknown' }, pricingTargets: [] };
const charge = (input: number, output = input * 5) => ({ prompt_price_per_1m: input, completion_price_per_1m: output }) as ModelPrice;
const priced = (input: number, requests?: number): ModelLedgerEntry => ({ price: { status: 'priced', price: charge(input) }, pricingTargets: [{ model: 'm', price: charge(input) }], recentRequests: requests });
const apart = (...prices: (ModelPrice | undefined)[]): ModelLedgerEntry => ({ price: { status: 'unknown' }, pricingTargets: prices.map((price, index) => ({ model: 'm', channel: `c${index}`, price })) });

test('connections that agree on a price read as one, ones that differ as a span, and a gap is said', () => {
  const agreed = readModelPrice(apart(charge(5), charge(5)));
  assert.equal(agreed.status === 'priced' && formatPriceSpan(agreed.input), '$5.00');
  const differing = readModelPrice(apart(charge(5), charge(1.25)));
  assert.equal(differing.status === 'priced' && formatPriceSpan(differing.input), '$1.25–5.00');
  assert.equal(readModelPrice(apart(charge(5), undefined)).status, 'partial');
  assert.equal(readModelPrice(apart(undefined, undefined)).status, 'unpriced');
  assert.equal(readModelPrice(UNREAD).status, 'unknown');
});
test('a column sorts its own way first, then the other, then lets go; no reading is ever first', () => {
  const steps: (ModelSort | undefined)[] = [undefined];
  for (let press = 0; press < 3; press += 1) steps.push(nextModelSort(steps.at(-1), 'input'));
  assert.deepEqual(steps.map(sort => sort && formatModelSort(sort)), [undefined, 'input', '-input', undefined]);
  assert.deepEqual(parseModelSort('-requests'), { key: 'requests', isDescending: true });
  for (const raw of [null, '', 'constructor', '-nope']) assert.equal(parseModelSort(raw), undefined);

  const ledger: Record<string, ModelLedgerEntry> = { a: priced(3, 0), b: priced(1, 40), c: UNREAD, d: priced(3, 7) };
  const sorted = (key: string) => sortModelListings(buildModelListings(advertise('a', 'b', 'c', 'd')), parseModelSort(key)!, identity => ledger[identity]).map(listing => listing.identity).join('');
  assert.deepEqual([sorted('input'), sorted('-input'), sorted('-requests'), sorted('requests')], ['badc', 'adbc', 'bdac', 'adbc']);
});
test('a context window prints as the round figure it is known by', () => {
  assert.deepEqual([1_050_000, 1_000_000, 1_048_576, 200_000, 262_144, 128_000, 131_072, 8192].map(formatContextWindow), ['1.05M', '1M', '1M', '200K', '256K', '128K', '128K', '8,192']);
});
test('a comparison marks what differs and the better figure, and never crowns a tie or a gap', () => {
  const directory = { ...advertise('gpt-5', 'gpt-6', 'mystery'), model_info: { 'gpt-5': GPT, 'gpt-6': { ...GPT, id: 'openai/gpt-6', context_length: 1_000_000, input_modalities: ['file', 'image', 'text'] } } };
  const listings = buildModelListings(directory);
  const pair = listings.filter(listing => listing.identity !== 'mystery');
  const rows = Object.fromEntries(compareListings(pair, identity => priced(identity === 'gpt-6' ? 8 : 2)).map(row => [row.key, row]));
  assert.deepEqual(rows.context.cells.map(cell => cell.isBest), [true, false]);
  assert.deepEqual(rows.input_price.cells.map(cell => cell.isBest), [false, true]);
  assert.equal(rows.output_limit.isSame, true);
  assert.ok(rows.output_limit.cells.every(cell => !cell.isBest));
  // The catalog's own order of the same modalities is not a difference.
  assert.equal(rows.inputs.isSame, true);
  // A price that depends on the connection is best only where none of the others can undercut it.
  const spread = (mine: ModelLedgerEntry, theirs: ModelLedgerEntry) => compareListings(pair, identity => (identity === 'gpt-6' ? mine : theirs)).find(row => row.key === 'input_price')!;
  assert.deepEqual([spread(apart(charge(1), charge(10)), apart(charge(1), charge(20)))].map(row => [row.isSame, ...row.cells.map(cell => cell.isBest)]), [[false, false, false]]);
  assert.deepEqual(spread(priced(1), apart(charge(1), charge(20))).cells.map(cell => cell.isBest), [true, false]);
  const withGap = Object.fromEntries(compareListings(listings, () => UNREAD).map(row => [row.key, row]));
  assert.equal(withGap.tools.cells.at(-1)?.value, undefined);
  assert.ok(withGap.context.cells.every(cell => !cell.isBest));
  assert.equal(modelDisplayName({ ...GPT, name: 'Anthropic: Claude Opus 5.6' }), 'Claude Opus 5.6');
});
test('the keys of one connection read as one, and a row names its connections in the directory\'s order', () => {
  const key = (id: string, endpoint_host = 'api.example') => ({ id, family: 'claude', name: 'claude', endpoint_host, is_oauth: false });
  const route = (provider_id: string, upstream_model = 'opus') => ({ provider_id, upstream_model, call_point: 'opus' });
  const directory: ModelSquareDirectory = {
    ...advertise('opus'),
    providers: [key('claude-0'), key('claude-1'), key('claude-2', 'relay.example'), { id: 'oauth:claude', family: 'claude', name: 'claude', is_oauth: true }],
    routes: [route('oauth:claude'), route('claude-2'), route('claude-1'), route('claude-0'), route('claude-1', 'opus-fast')],
  };
  const { served: merged, standIn } = mergeConnectionKeys(directory);
  assert.deepEqual(merged.providers.map(provider => provider.id), ['claude-0', 'claude-2', 'oauth:claude']);
  assert.deepEqual(merged.routes, [route('oauth:claude'), route('claude-2'), route('claude-0'), route('claude-0', 'opus-fast')]);
  assert.equal(mergeConnectionKeys(merged).served, merged);
  assert.equal(standIn.get('claude-1'), 'claude-0');
  const [listing] = buildModelListings(merged);
  const served = servingConnections(listing.entry, new Map(merged.providers.map(provider => [provider.id, describeConnection(provider, {})])));
  assert.deepEqual(served.map(({ connection, upstreams }) => [connection.id, upstreams]), [['claude-0', ['opus', 'opus-fast']], ['claude-2', ['opus']], ['oauth:claude', ['opus']]]);
  const values = (isRenamed: boolean) => connectionCard(served, isRenamed).rows?.map(row => row.value);
  assert.deepEqual(values(false), ['api.example', 'relay.example', 'OAuth']);
  assert.deepEqual(values(true), ['opus, opus-fast', 'opus', 'opus']);
});
test('a name tells its exact limits and efforts, lightest first, and an alias only what its models share', () => {
  const LIGHT: ModelReference = { ...GPT, id: 'openai/gpt-5-light', name: 'GPT-5 Light', context_length: 200_000, max_completion_tokens: 32_000, reasoning: { mandatory: true, default_enabled: true, supported_efforts: ['high', 'medium', 'low'], default_effort: 'low' } };
  const PLAIN: ModelReference = { ...GPT, id: 'openai/plain', name: 'Plain', max_completion_tokens: undefined, reasoning: undefined, supported_parameters: ['tools'] };
  const FIXED: ModelReference = { ...LIGHT, id: 'openai/fixed', reasoning: { ...LIGHT.reasoning!, supported_efforts: [] } };
  const listings = buildModelListings({ ...advertise('gpt-5-light', 'plain', 'fixed', 'both', 'mystery'), model_info: { 'gpt-5': GPT, 'gpt-5-light': LIGHT, plain: PLAIN, fixed: FIXED }, routes: [
    { provider_id: 'r', upstream_model: 'gpt-5', call_point: 'both' }, { provider_id: 'r', upstream_model: 'gpt-5-light', call_point: 'both' },
  ] });
  const readings = (identity: string) => specCard(listings.find(listing => listing.identity === identity)!, key => key)?.rows?.map(row => [row.label, row.value]);
  assert.deepEqual(readings('gpt-5-light'), [['models.context_window', '200,000'], ['models.output_limit', '32,000'], ['models.reasoning_efforts', 'Low, Medium, High'], ['models.default_effort', 'Low']]);
  assert.deepEqual(readings('both'), [['models.context_window', '200,000'], ['models.output_limit', '32,000'], ['models.reasoning_efforts', 'Low, Medium, High']]);
  assert.deepEqual(readings('plain'), [['models.context_window', '400,000'], ['models.output_limit', 'models.unknown'], ['models.reasoning', 'models.unsupported']]);
  // A default is stated even where the catalog lists no efforts to choose from.
  assert.deepEqual(readings('fixed')?.slice(2), [['models.reasoning', 'models.reasoning_mandatory'], ['models.default_effort', 'Low']]);
  assert.equal(readings('mystery'), undefined);
});
test('only the rows near the viewport are drawn, and every pixel of the list has its row', () => {
  const metrics = { row: 40, heading: 40, gap: 24 };
  const boxes = layoutSections([85, 1, 400], metrics);
  assert.deepEqual(boxes.map(box => box.top), [0, 3464, 3568]);
  const height = boxes[2].top + boxes[2].height;
  for (const viewTop of [-180, 0, 3300, 3500, 9000, height - 800]) {
    const band = bandAround(viewTop, 800);
    assert.ok(coversView(band, viewTop, 800, height), String(viewTop));
    const drawn = boxes.map(box => rowsInBand(box, band, metrics));
    assert.ok(drawn.reduce((sum, { start, end }) => sum + end - start, 0) <= 56);
    boxes.forEach((box, index) => {
      const first = Math.max(0, Math.floor((viewTop - box.top - 40) / 40));
      const last = Math.min(box.count, Math.ceil((viewTop + 800 - box.top - 40) / 40));
      if (last > first) assert.ok(drawn[index].start <= first && drawn[index].end >= last, `${viewTop}:${index}`);
    });
  }
  assert.equal(coversView(bandAround(0, 800), 4000, 800, height), false);
});
test('families the source does not describe still resolve to their maker', () => {
  for (const [model, maker] of [['mercury-2.5', 'inception'], ['index-mt-9b', 'bilibili'], ['phi-4', 'microsoft'], ['nova-pro', 'amazon'], ['ernie-4.5', 'baidu'], ['sonar-pro', 'perplexity'], ['gpt-oss-120b-medium', 'openai'], ['codex-auto-review', 'openai']]) assert.equal(resolveModelManufacturer(model).id, maker, model);
  for (const model of ['indexer', 'novation', 'stepwise', 'phil', 'openrouter/free']) assert.equal(resolveModelManufacturer(model).id, 'unknown', model);
  assert.equal(resolveModelManufacturer('cline-pass/glm-5.3-flash', { ...GPT, id: 'zhipuai/glm-5.3-flash' }).id, 'zai');
  // The catalog's author outranks the id's prefix, and its spelling folds into the console's maker.
  assert.equal(resolveModelManufacturer('relay/grok-5', { ...GPT, author: 'x-ai', id: 'relay/grok-5' }).id, 'xai');
  assert.equal(resolveModelManufacturer('mystery', { ...GPT, author: 'Qwen', id: 'mystery' }).id, 'alibaba');
});

test('a model icon override is read under the call name, then the upstream it routes to', () => {
  const icons = parseModelIcons({ 'team/fast': 'custom:0123456789abcdef0123456789abcdef', 'gpt-5': 'Codex' });
  assert.equal(resolveModelIconOverride(icons, 'team/fast', 'gpt-5'), 'custom:0123456789abcdef0123456789abcdef');
  assert.equal(resolveModelIconOverride(icons, 'alias', 'gpt-5'), 'Codex');
  assert.equal(resolveModelIconOverride(icons, 'constructor'), undefined);
  assert.equal(resolveModelIconOverride(parseModelIcons(['Codex']), 'gpt-5'), undefined);
  assert.equal(parseModelIcons(null), EMPTY_MODEL_ICONS);
});

test('setting a model icon to empty removes the override and leaves the others', () => {
  const icons = { 'gpt-5': 'Codex', 'team/fast': 'Gemini' };
  assert.deepEqual(withModelIcon(icons, 'gpt-5', ''), { 'team/fast': 'Gemini' });
  assert.deepEqual(withModelIcon(icons, 'new', 'Claude'), { ...icons, new: 'Claude' });
  assert.deepEqual(icons, { 'gpt-5': 'Codex', 'team/fast': 'Gemini' });
});

test('Copilot-prefixed models resolve to their true maker including MAI-Code, falling back to GitHub Copilot only when unidentified', () => {
  const expected: Array<[string, string]> = [
    ['copilot/claude-sonnet-5', 'anthropic'],
    ['copilot/gpt-5.4', 'openai'],
    ['copilot/gemini-2.5-pro', 'google'],
    ['copilot/grok-code-fast-1', 'xai'],
    ['copilot/kimi-k2.5', 'moonshotai'],
    ['copilot/mai-code-1', 'microsoft'],
    ['mai-code-2', 'microsoft'],
  ];
  for (const [model, makerId] of expected) {
    assert.equal(resolveModelManufacturer(model).id, makerId, model);
  }
  const fallback = resolveModelManufacturer('copilot/future-internal-model');
  assert.deepEqual(fallback, {
    id: 'copilot',
    name: 'GitHub Copilot',
    iconId: 'GithubCopilot',
    modelIconId: 'GithubCopilot',
  });
  assert.ok(LOBE_ICON_CATALOG.some((item) => item.id === fallback.iconId));
});

test('isModelCatalogRefreshResult accepts legacy responses and validates v8.1.42 plugin refresh entries', () => {
  const base = {
    ok: true,
    catalogs: [
      { catalog: 'catalog', status: 'refreshed', changed_providers: ['claude'] },
      { catalog: 'codex-catalog', status: 'refreshed', changed_providers: ['codex'] },
      { catalog: 'devin-catalog', status: 'skipped', changed_providers: [] },
    ],
    changed_providers: ['claude', 'codex'],
  };
  assert.equal(isModelCatalogRefreshResult(base), true);
  assert.equal(isModelCatalogRefreshResult({
    ...base,
    plugins: [{ plugin_id: 'workbuddy', refreshed_auths: 2, registered_models: 12 }],
  }), true);
  assert.equal(isModelCatalogRefreshResult({
    ...base,
    ok: false,
    code: 'catalog_refresh_failed',
    plugin_error_code: 'plugin_model_refresh_failed',
    plugins: [],
  }), true);
  assert.equal(isModelCatalogRefreshResult({
    ...base,
    plugins: [{ plugin_id: '', refreshed_auths: 1, registered_models: 1 }],
  }), false);
  assert.equal(isModelCatalogRefreshResult({
    ...base,
    plugins: [{ plugin_id: 'workbuddy', refreshed_auths: -1, registered_models: 1 }],
  }), false);
  assert.equal(isModelCatalogRefreshResult({
    ...base,
    plugins: [{ plugin_id: 'workbuddy', refreshed_auths: 1.5, registered_models: 1 }],
  }), false);
  assert.equal(isModelCatalogRefreshResult({
    ...base,
    plugin_error_code: 'unexpected_code',
  }), false);
});
