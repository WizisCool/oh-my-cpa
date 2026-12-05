import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { buildPriceBook, compareModelNames, filterPriceBook, modelScopes, multiplierDelta, priceBookCounts } from '../../src/shared/types/pricingBook.ts';
import { pricingProviderIdentity, pricingModelIdentity } from '../../src/features/pricing/components/pricingIdentity.ts';
import type { PricedModel, PricingProvider, PricingResponse, UpstreamModel } from '../../src/shared/types/pricing.ts';
import {
  CHINA_HOLIDAY_RANGES,
  canonicalExcludeDates,
  groupContiguousWeekdays,
} from '../../src/shared/types/pricingHolidays.ts';
import {
  billedServiceTier,
  convertTierDraftUnit,
  formatHHMM,
  formatMultiplier,
  formatRatePer1M,
  formatTokenCount,
  clockShiftMinutes,
  endpointProvenance,
  formatUsd,
  formatUsdPreview,
  minuteOfDayIn,
  modeOf,
  matchesModelSearch,
  newTierDraft,
  parseTokenCount,
  previewCostUsd,
  priceSchedule,
  rateDelta,
  searchUpstreamModels,
  selectTier,
  serviceLanes,
  shiftClockText,
  tierDraftsFrom,
  tiersFromDrafts,
  upstreamAuthor,
} from '../../src/shared/types/pricingDisplay.ts';
import type { PriceTier } from '../../src/shared/types/pricing.ts';
import { test } from 'vitest';

test('pricing display', () => {
  /**
   * The price book's pure helpers.
   *
   * The editor previews a price with the same tier rule the server locks requests with, so a
   * preview that picked a different tier would show the operator one cost and bill another. The
   * tier cases below are the server's own (internal/pricing/quote_test.go), restated here.
   */
  let cases = 0;
  const check = (label: string, fn: () => void) => {
    fn();
    cases += 1;
    void label;
  };

  const at = (hour: number, minute: number) => Date.UTC(2026, 8, 28, hour, minute);

  check('rates keep their exact decimals and never round to a cent', () => {
    assert.equal(formatRatePer1M(3), '$3.00');
    assert.equal(formatRatePer1M(0.075), '$0.075');
    assert.equal(formatRatePer1M(0.0416666666666667), '$0.041667');
    assert.equal(formatRatePer1M(null), '—');
  });

  check('money reads at two decimals, and a fraction of a cent keeps its extra digits', () => {
    assert.equal(formatUsd(0), '$0.00');
    assert.equal(formatUsd(1234.5), '$1,234.50');
    assert.equal(formatUsd(3.456), '$3.46');
    assert.equal(formatUsd(0.0512), '$0.05');
    assert.equal(formatUsd(0.0071), '$0.0071');
    assert.equal(formatUsd(0.000123), '$0.0001');
    assert.equal(formatUsd(0.0000123), '$0.000012');
    assert.equal(formatUsd(undefined), '—');
  });

  check('the price preview keeps sub-cent detail above a cent, because $0.075 and $0.076 are different prices', () => {
    assert.equal(formatUsdPreview(3.456), '$3.46');
    assert.equal(formatUsdPreview(0.075), '$0.075');
    assert.equal(formatUsdPreview(0.000123), '$0.000123');
    assert.equal(formatUsdPreview(undefined), '—');
    assert.equal(formatMultiplier(0.3), '×0.3');
    assert.equal(formatMultiplier(1), '×1');
    assert.equal(formatHHMM(0), '00:00');
    assert.equal(formatHHMM(1630), '16:30');
  });

  check('a long-context threshold applies at the threshold, not one token before', () => {
    const tiers: PriceTier[] = [{ min_prompt_tokens: 200_000, prompt_price_per_1m: 6 }, { min_prompt_tokens: 500_000, prompt_price_per_1m: 9 }];
    assert.equal(selectTier(tiers, 199_999, 0), -1);
    assert.equal(selectTier(tiers, 200_000, 0), 0);
    assert.equal(selectTier(tiers, 600_000, 0), 1, 'the highest eligible threshold wins');
  });

  check('a window wraps past midnight and is half-open', () => {
    const tiers: PriceTier[] = [{ utc_start: 1600, utc_end: 0, prompt_price_per_1m: 0.5 }];
    assert.equal(selectTier(tiers, 1, at(15, 59)), -1);
    assert.equal(selectTier(tiers, 1, at(16, 0)), 0);
    assert.equal(selectTier(tiers, 1, at(23, 59)), 0);
    assert.equal(selectTier(tiers, 1, at(0, 0)), -1);
    assert.equal(selectTier([{ utc_start: 900, utc_end: 900 }], 1, at(9, 0)), -1, 'an empty window never applies');
  });

  check('a window is read on the tier\'s own clock, as the server reads it', () => {
    const utc = (month: number, day: number, hour: number, minute: number) => Date.UTC(2026, month - 1, day, hour, minute);
    // Off-peak 00:30-08:30 in Beijing is 16:30-00:30 UTC; the same digits read as UTC discount the wrong hours.
    const offPeak: PriceTier[] = [{ utc_start: 30, utc_end: 830, time_zone: 'Asia/Shanghai', prompt_price_per_1m: 1 }];
    assert.equal(selectTier(offPeak, 1, utc(10, 6, 17, 0)), 0, '01:00 in Beijing');
    assert.equal(selectTier(offPeak, 1, utc(10, 6, 16, 30)), 0, 'the start is inclusive');
    assert.equal(selectTier(offPeak, 1, utc(10, 7, 0, 30)), -1, 'the end is exclusive');
    assert.equal(selectTier(offPeak, 1, utc(10, 6, 12, 0)), -1, '20:00 in Beijing');
    assert.equal(selectTier(offPeak, 1, utc(10, 6, 1, 0)), -1, '01:00 UTC is 09:00 in Beijing');
    assert.equal(selectTier([{ utc_start: 30, utc_end: 830 }], 1, utc(10, 6, 1, 0)), 0, 'a tier without a zone stays UTC');
    // A named zone follows the vendor's wall clock across daylight saving.
    const office: PriceTier[] = [{ utc_start: 900, utc_end: 1700, time_zone: 'America/New_York' }];
    assert.equal(selectTier(office, 1, utc(1, 15, 14, 30)), 0, '09:30 EST');
    assert.equal(selectTier(office, 1, utc(7, 15, 13, 30)), 0, '09:30 EDT');
    assert.equal(selectTier(office, 1, utc(7, 15, 12, 30)), -1, '08:30 EDT');
    assert.equal(selectTier([{ utc_start: 0, utc_end: 2359, time_zone: 'Mars/Phobos' }], 1, utc(1, 1, 12, 0)), -1, 'an unreadable zone never applies');
    assert.equal(minuteOfDayIn(utc(10, 6, 16, 30), 'Asia/Shanghai'), 30);
    assert.equal(clockShiftMinutes('Asia/Shanghai', 'UTC', utc(10, 6, 12, 0)), 960, 'UTC reads eight hours behind Beijing');
    assert.equal(clockShiftMinutes('Asia/Shanghai', 'Asia/Shanghai', 0), 0);
  });

  check('a tier keeps its billing zone through the editor, and a UTC window keeps its stored spelling', () => {
    const zoned: PriceTier[] = [{ utc_start: 30, utc_end: 830, time_zone: 'Asia/Shanghai', prompt_price_per_1m: 1 }];
    const drafts = tierDraftsFrom(zoned);
    assert.deepEqual([drafts[0].windowStart, drafts[0].windowEnd, drafts[0].timeZone], ['00:30', '08:30', 'Asia/Shanghai']);
    assert.deepEqual(tiersFromDrafts(drafts), { tiers: zoned }, 'the hours are saved as typed, never converted');
    assert.equal(tierDraftsFrom([{ utc_start: 1600, utc_end: 0 }])[0].timeZone, 'UTC');
    assert.deepEqual(
      tiersFromDrafts([newTierDraft({ kind: 'window', windowStart: '16:00', windowEnd: '00:00', timeZone: 'UTC' })]),
      { tiers: [{ utc_start: 1600, utc_end: 0 }] },
      'UTC is written without a zone, so an untouched tier mints no price version',
    );
    const sameHours = (timeZone: string) => newTierDraft({ kind: 'window', windowStart: '00:30', windowEnd: '08:30', timeZone, rateUnit: 'price', prompt: '1' });
    assert.ok('tiers' in tiersFromDrafts([sameHours('Asia/Shanghai'), sameHours('Asia/Tokyo')]), 'the same hours on two clocks are two conditions');
    assert.deepEqual(tiersFromDrafts([sameHours('Asia/Shanghai'), sameHours('Asia/Shanghai')]), { error: 'duplicate', index: 1 });
  });

  check('among tiers that apply, a windowed one beats an unwindowed one at the same threshold', () => {
    const tiers: PriceTier[] = [{ min_prompt_tokens: 100 }, { utc_start: 0, utc_end: 2359 }, { min_prompt_tokens: 100, utc_start: 0, utc_end: 2359 }];
    assert.equal(selectTier(tiers, 500, at(12, 0)), 2);
    assert.equal(selectTier(tiers, 50, at(12, 0)), 1);
  });

  check('the preview prices uncached input, cache buckets and both multipliers like the server', () => {
    const price = { prompt_price_per_1m: 3, completion_price_per_1m: 15, cache_read_price_per_1m: 0.3, cache_write_price_per_1m: 3.75, price_multiplier: 1.2, tiers: [] };
    const { usd, tierIndex } = previewCostUsd(price, { input: 2_000_000, output: 1_000_000, cache_read: 1_000_000, cache_write: 0 }, { channelMultiplier: 0.5 });
    assert.equal(tierIndex, -1);
    assert.ok(Math.abs(usd - (1 * 3 + 1 * 15 + 1 * 0.3) * 1.2 * 0.5) < 1e-9, `preview ${usd}`);
    const tiered = previewCostUsd({ ...price, price_multiplier: 1, tiers: [{ min_prompt_tokens: 200_000, prompt_price_per_1m: 6 }] }, { input: 210_000, output: 0, cache_read: 150_000, cache_write: 0 });
    assert.equal(tiered.tierIndex, 0, 'cached tokens count toward the threshold');
    assert.ok(Math.abs(tiered.usd - (60_000 * 6 + 150_000 * 0.3) / 1e6) < 1e-12, 'the tier inherits the base cache rate it does not set');
  });

  const BASE = { prompt_price_per_1m: 3, completion_price_per_1m: 15, cache_read_price_per_1m: 0.3, cache_write_price_per_1m: 3.75 };

  check('tier drafts round-trip and refuse what the server would refuse', () => {
    const tiers: PriceTier[] = [{ min_prompt_tokens: 200_000, prompt_price_per_1m: 6 }, { utc_start: 1600, utc_end: 0, completion_price_per_1m: 0.33 }];
    const back = tiersFromDrafts(tierDraftsFrom(tiers));
    assert.ok('tiers' in back);
    assert.deepEqual(back.tiers, tiers);
    assert.deepEqual(tiersFromDrafts([newTierDraft({ rateUnit: 'price', prompt: '1' })]), { error: 'condition', index: 0 });
    assert.deepEqual(tiersFromDrafts([newTierDraft({ kind: 'window', windowStart: '16:00' })]), { error: 'window', index: 0 });
    assert.deepEqual(tiersFromDrafts([newTierDraft({ kind: 'window', windowStart: '09:00', windowEnd: '09:00' })]), { error: 'window', index: 0 });
    assert.deepEqual(tiersFromDrafts([newTierDraft({ minPromptTokens: '1000', rateUnit: 'price', prompt: '-1' })]), { error: 'rate', index: 0 });
    assert.deepEqual(tiersFromDrafts([newTierDraft({ minPromptTokens: '1.5' })]), { error: 'condition', index: 0 });
    assert.deepEqual(tiersFromDrafts([newTierDraft({ minPromptTokens: '200K', prompt: '2' })]), { error: 'base', index: 0 }, 'a multiple needs a base');
    assert.deepEqual(
      tiersFromDrafts([newTierDraft({ minPromptTokens: '200K' }), newTierDraft({ minPromptTokens: '200000' })], BASE),
      { error: 'duplicate', index: 1 },
      'a second tier with the same conditions could never apply',
    );
  });

  check('a long-context tier limited to a window keeps both conditions, and an unticked window is dropped', () => {
    const windowed = tiersFromDrafts([newTierDraft({ minPromptTokens: '128K', isScheduled: true, windowStart: '16:30', windowEnd: '00:30' })], BASE);
    assert.deepEqual(windowed, { tiers: [{ min_prompt_tokens: 128_000, utc_start: 1630, utc_end: 30 }] });
    const unticked = tiersFromDrafts([newTierDraft({ minPromptTokens: '128K', isScheduled: false, windowStart: '16:30', windowEnd: '00:30' })], BASE);
    assert.deepEqual(unticked, { tiers: [{ min_prompt_tokens: 128_000 }] });
    const reopened = tierDraftsFrom([{ min_prompt_tokens: 128_000, utc_start: 1630, utc_end: 30 }], BASE)[0];
    assert.equal(reopened.kind, 'context');
    assert.equal(reopened.isScheduled, true);
  });

  check('multiples are priced from the base and written as rates the server stores', () => {
    const result = tiersFromDrafts([newTierDraft({ minPromptTokens: '200K', prompt: '2', completion: '1.5', cacheRead: '' })], BASE);
    assert.deepEqual(result, { tiers: [{ min_prompt_tokens: 200_000, prompt_price_per_1m: 6, completion_price_per_1m: 22.5 }] }, 'a blank multiple inherits');
    const noisy = tiersFromDrafts([newTierDraft({ kind: 'window', windowStart: '00:00', windowEnd: '08:00', prompt: '3' })], { ...BASE, prompt_price_per_1m: 0.1 });
    assert.ok('tiers' in noisy && noisy.tiers[0].prompt_price_per_1m === 0.3, 'float noise from multiplying is trimmed');
  });

  check('stored tiers reopen as multiples only when every rate is a readable multiple', () => {
    const published = tierDraftsFrom([{ min_prompt_tokens: 200_000, prompt_price_per_1m: 6, completion_price_per_1m: 22.5 }], BASE)[0];
    assert.equal(published.rateUnit, 'multiple');
    assert.deepEqual([published.minPromptTokens, published.prompt, published.completion, published.cacheRead], ['200K', '2', '1.5', '']);
    const odd = tierDraftsFrom([{ min_prompt_tokens: 200_000, prompt_price_per_1m: 4 }], BASE)[0];
    assert.equal(odd.rateUnit, 'price', '4 / 3 is not a multiple anyone published');
    assert.equal(odd.prompt, '4');
    assert.equal(tierDraftsFrom([{ utc_start: 0, utc_end: 800, prompt_price_per_1m: 1 }], { ...BASE, prompt_price_per_1m: 0 })[0].rateUnit, 'price', 'a zero base has no multiple');
    const back = tiersFromDrafts([published], BASE);
    assert.deepEqual(back, { tiers: [{ min_prompt_tokens: 200_000, prompt_price_per_1m: 6, completion_price_per_1m: 22.5 }] }, 'reopening and saving changes nothing');
  });

  check('switching how rates are entered keeps the price they describe', () => {
    const asMultiple = newTierDraft({ minPromptTokens: '200K', prompt: '2', completion: '' });
    const asPrice = convertTierDraftUnit(asMultiple, BASE, 'price');
    assert.deepEqual([asPrice.rateUnit, asPrice.prompt, asPrice.completion], ['price', '6', '']);
    assert.deepEqual(tiersFromDrafts([asPrice], BASE), tiersFromDrafts([asMultiple], BASE));
    assert.equal(convertTierDraftUnit(asPrice, BASE, 'multiple').prompt, '2');
  });

  check('long-context tiers are written before time-of-day tiers without changing which applies', () => {
    const drafts = [
      newTierDraft({ kind: 'window', windowStart: '16:00', windowEnd: '00:00', rateUnit: 'price', prompt: '1' }),
      newTierDraft({ minPromptTokens: '200K', rateUnit: 'price', prompt: '6' }),
    ];
    const result = tiersFromDrafts(drafts, BASE);
    assert.ok('tiers' in result);
    assert.equal(result.tiers[0].min_prompt_tokens, 200_000);
    assert.equal(result.tiers[1].utc_start, 1600);
    assert.equal(selectTier(result.tiers, 300_000, at(17, 0)), 0, 'the threshold still outranks the window');
  });

  check('token counts are read and written the way providers publish them', () => {
    assert.equal(parseTokenCount('200K'), 200_000);
    assert.equal(parseTokenCount('1m'), 1_000_000);
    assert.equal(parseTokenCount('1.5M'), 1_500_000);
    assert.equal(parseTokenCount('272,000'), 272_000);
    assert.equal(parseTokenCount(''), undefined);
    assert.ok(Number.isNaN(parseTokenCount('0')));
    assert.ok(Number.isNaN(parseTokenCount('1.5')));
    assert.ok(Number.isNaN(parseTokenCount('abc')));
    assert.equal(formatTokenCount(272_000), '272K');
    assert.equal(formatTokenCount(1_000_000), '1M');
    assert.equal(formatTokenCount(131_072), '131072', 'a count that is not round stays exact');
  });

  check('a window shifts around the clock face between UTC and the console zone', () => {
    assert.equal(shiftClockText('16:00', 480), '00:00');
    assert.equal(shiftClockText('22:00', -240), '18:00');
    assert.equal(shiftClockText('02:00', -240), '22:00');
    assert.equal(shiftClockText('16:30', 345), '22:15');
    assert.equal(shiftClockText('', 480), '');
  });

  check('the price ladder reads from the base up, with inherited rates marked', () => {
    const rows = priceSchedule(BASE, [
      { utc_start: 1600, utc_end: 0, prompt_price_per_1m: 1.5 },
      { min_prompt_tokens: 500_000, prompt_price_per_1m: 9 },
      { min_prompt_tokens: 200_000, prompt_price_per_1m: 6, completion_price_per_1m: 22.5 },
    ]);
    assert.deepEqual(rows.map((row) => row.tierIndex), [-1, 2, 1, 0]);
    assert.equal(rows[0].upTo, 200_000, 'the base applies below the lowest threshold');
    assert.equal(rows[1].rates.cache_read_price_per_1m, 0.3);
    assert.deepEqual([...rows[1].inherited], ['cacheRead', 'cacheWrite']);
    assert.equal(priceSchedule(BASE, [{ utc_start: 0, utc_end: 800 }])[0].upTo, null, 'a window alone sets no upper bound');
  });

  check('a context tier limited to a window follows the always-on ladder', () => {
    const rows = priceSchedule(BASE, [
      { min_prompt_tokens: 500_000, prompt_price_per_1m: 9 },
      { utc_start: 1600, utc_end: 0, prompt_price_per_1m: 1.5 },
      { min_prompt_tokens: 128_000, utc_start: 0, utc_end: 800, prompt_price_per_1m: 4 },
      { min_prompt_tokens: 200_000, prompt_price_per_1m: 6 },
    ]);
    assert.deepEqual(rows.map((row) => row.tierIndex), [-1, 3, 0, 2, 1]);
    assert.equal(rows[0].upTo, 200_000, 'the windowed tier does not cut the base short');
  });

  check('the mode falls back from the source when a row carries none', () => {
    assert.equal(modeOf({ source: 'manual', match_kind: '' }), 'custom');
    assert.equal(modeOf({ source: 'openrouter', match_kind: 'linked' }), 'linked');
    assert.equal(modeOf({ source: 'modelsdev', match_kind: '' }), 'auto');
    assert.equal(modeOf({ source: 'openrouter', match_kind: 'exact', mode: 'linked' }), 'linked');
  });

  check('the picker ranks a model whose own name starts with the query first and aliases last', () => {
    const model = (id: string, name = ''): UpstreamModel => ({
      id, name, canonical_slug: id, author: upstreamAuthor(id), context_length: 0,
      prompt_price_per_1m: 1, completion_price_per_1m: 1, cache_read_price_per_1m: 1, cache_write_price_per_1m: 1, tiers: [],
    });
    const models = [model('~anthropic/claude-opus-latest'), model('anthropic/claude-opus-5.5'), model('openai/gpt-6-sol', 'OpenAI: GPT-6 Sol'), model('anthropic/old-claude-opus')];
    assert.deepEqual(searchUpstreamModels(models, 'claude-opus').map((item) => item.id), ['anthropic/claude-opus-5.5', '~anthropic/claude-opus-latest', 'anthropic/old-claude-opus']);
    assert.deepEqual(searchUpstreamModels(models, 'gpt sol').map((item) => item.id), ['openai/gpt-6-sol'], 'every word must match');
    assert.equal(upstreamAuthor('~anthropic/claude-opus-latest'), 'anthropic');
  });

  check('a rate change is stated relative to the reference, and a zero reference compares to nothing', () => {
    assert.equal(rateDelta(2, 3), 0.5);
    assert.equal(rateDelta(0, 3), null);
  });


  check('model search accepts separator variations and canonical names', () => {
    assert.equal(matchesModelSearch('GLM 5 3 Flash', 'z-ai/glm-5.3-flash'), true);
    assert.equal(matchesModelSearch('gpt 5 mini', 'openai/gpt-5.4-mini'), true);
    assert.equal(matchesModelSearch('gpt 5 mini', 'anthropic/claude-sonnet-4.5'), false);
    const models = [{ id: 'anthropic/claude-sonnet-4.5', name: 'Sonnet', canonical_slug: 'anthropic/claude-4-5-sonnet-20250929' }] as UpstreamModel[];
    assert.equal(searchUpstreamModels(models, '20250929')[0]?.id, models[0].id);
    assert.equal(searchUpstreamModels(models, 'claude 4 5 sonnet')[0]?.id, models[0].id);
  });

  check('the price book lists each model once, however many channels serve it', () => {
    const provider = (id: string, priority: number, channel: string, models: string[]): PricingProvider => ({ id, priority, models, name: id, family: 'codex', channel, is_oauth: false });
    const price = (model: string, extra: Partial<PricedModel> = {}): PricedModel => ({
      model, prompt_price_per_1m: 1, completion_price_per_1m: 2, cache_read_price_per_1m: 0.1, cache_write_price_per_1m: 1,
      price_multiplier: 1, tiers: null, source: 'openrouter', upstream_id: `x/${model}`, match_kind: 'exact', mode: 'auto',
      synced_at_ms: 0, updated_at_ms: 0, usage_30d: { requests: 0, priced_requests: 0 }, ...extra,
    });
    const upstream = { id: 'x/orphan' } as UpstreamModel;
    const response = {
      models: [price('gpt-10', { usage_30d: { requests: 5, priced_requests: 3 } }), price('gpt-2', { mode: 'custom', source: 'manual', candidate: { model: upstream, kind: 'automatic' } })],
      unpriced: [{ model: 'orphan', usage_30d: { requests: 3, priced_requests: 0 }, suggestions: [upstream] }, { model: 'lost', usage_30d: { requests: 0, priced_requests: 0 }, suggestions: [] }],
      providers: [provider('beta', 1, 'relay', ['gpt-2']), provider('alpha', 10, 'codex', ['gpt-10', 'gpt-2', 'gpt-2']), provider('gamma', 5, 'codex', ['gpt-2'])],
      channel_models: [{ ...price('gpt-2'), channel: 'relay' }, { ...price('gpt-10'), channel: 'retired' }],
      channels: [], upstream_count: 0, source: 'openrouter', sync: { known: true, running: false, state: { source: '', last_error: '', last_matched: 0, last_unmatched: 0, updated_at_ms: 0 } },
    } satisfies PricingResponse;
    const book = buildPriceBook(response);
    assert.deepEqual(book.map((row) => row.model), ['gpt-2', 'gpt-10', 'lost', 'orphan']);
    assert.deepEqual(book[0].channels, ['codex', 'relay'], 'channels follow provider priority and appear once');
    assert.equal(book[0].attention?.kind, 'candidate');
    assert.equal(book[3].attention?.kind, 'suggestion');
    assert.equal(book[2].attention, null);
    assert.deepEqual(priceBookCounts(book), { all: 4, unbilled: 2, auto: 1, linked: 0, custom: 1, unpriced: 2 });
    assert.deepEqual(filterPriceBook(book, { filter: 'unpriced', channel: '', search: '' }).map((row) => row.model), ['lost', 'orphan']);
    assert.deepEqual(filterPriceBook(book, { filter: 'unbilled', channel: '', search: '' }).map((row) => row.model), ['gpt-10', 'orphan'], 'a priced model with unpriced requests is listed for pricing after the fact');
    assert.deepEqual(filterPriceBook(book, { filter: 'all', channel: 'relay', search: '' }).map((row) => row.model), ['gpt-2']);
    assert.deepEqual(filterPriceBook(book, { filter: 'all', channel: 'retired', search: '' }).map((row) => row.model), ['gpt-10'], 'an own price keeps a model under its channel');
    assert.deepEqual(filterPriceBook(book, { filter: 'auto', channel: '', search: 'x gpt 10' }).map((row) => row.model), ['gpt-10']);
    assert.deepEqual(modelScopes(response, 'gpt-2'), [{ channel: '', hasOwnPrice: false }, { channel: 'codex', hasOwnPrice: false }, { channel: 'relay', hasOwnPrice: true }]);
    assert.deepEqual(modelScopes(response, 'gpt-10').map((scope) => scope.channel), ['', 'codex', 'retired']);
    assert.equal(compareModelNames('model-9', 'model-10') < 0, true);
  });

  check('a channel multiplier reads as a change from list price', () => {
    assert.equal(multiplierDelta(0.3), -70);
    assert.equal(multiplierDelta(1.2), 20);
    assert.equal(multiplierDelta(1), null);
    assert.equal(multiplierDelta(1.001), null);
  });

  check('pricing identity reuses provider overrides and keeps model names text-only', () => {
    const provider: PricingProvider = { id: 'relay-0', family: 'openai-compatibility', name: 'Production', endpoint_host: 'api.deepseek.com', channel: 'relay', priority: 1, is_oauth: false, models: [] };
    assert.equal(pricingProviderIdentity(provider).iconId, 'DeepSeek');
    assert.equal(pricingProviderIdentity({ ...provider, icon_id: 'Gemini' }).iconId, 'Gemini');
    assert.equal(pricingProviderIdentity({ ...provider, family: 'codex', name: 'codex', is_oauth: true }).label, 'Codex');
    assert.equal(
      pricingProviderIdentity({ ...provider, family: 'opencode-go', name: 'opencode-go', is_oauth: true }, { pluginTitles: new Map([['opencode-go', 'OpenCode Go']]) }).label,
      'OpenCode Go',
    );
    assert.equal(pricingProviderIdentity({ ...provider, family: 'unknown-plugin', name: 'unknown-plugin', is_oauth: true }).iconId, '');
    assert.deepEqual(pricingModelIdentity('GPT-5'), { label: 'GPT-5' });
  });

  // The issue's synthetic rate card (internal/pricing/service_tier_test.go): priority doubles every rate.
  const PRIORITY_BASE = { prompt_price_per_1m: 2, completion_price_per_1m: 10, cache_read_price_per_1m: 0.2, cache_write_price_per_1m: 2.5 };
  const PRIORITY_TIERS: PriceTier[] = [
    { service_tiers: ['priority'], prompt_price_per_1m: 4, completion_price_per_1m: 20, cache_read_price_per_1m: 0.4, cache_write_price_per_1m: 5 },
  ];

  check('a priority request pays the priority lane and every other tier the standard price', () => {
    const price = { ...PRIORITY_BASE, price_multiplier: 1, tiers: PRIORITY_TIERS };
    const tokens = { input: 1_000, output: 100, cache_read: 0, cache_write: 0 };
    assert.ok(Math.abs(previewCostUsd(price, tokens, { serviceTier: 'priority' }).usd - 0.006) < 1e-12);
    assert.ok(Math.abs(previewCostUsd(price, tokens, { serviceTier: ' Priority ' }).usd - 0.006) < 1e-12);
    for (const tier of ['', 'default', 'flex']) assert.ok(Math.abs(previewCostUsd(price, tokens, { serviceTier: tier }).usd - 0.003) < 1e-12, tier);
  });

  check('the billed service tier is the response tier, else the requested one, never auto', () => {
    assert.equal(billedServiceTier('priority', 'auto'), 'priority');
    assert.equal(billedServiceTier('default', 'priority'), 'default');
    assert.equal(billedServiceTier('', 'Priority'), 'priority');
    assert.equal(billedServiceTier('auto', 'priority'), 'priority');
    assert.equal(billedServiceTier(undefined, 'auto'), '');
  });

  check('a service-tier tier outranks a threshold, and a combined tier outranks both', () => {
    const tiers: PriceTier[] = [
      { min_prompt_tokens: 200_000, prompt_price_per_1m: 4 },
      { service_tiers: ['fast', 'priority'], prompt_price_per_1m: 5 },
      { service_tiers: ['priority'], min_prompt_tokens: 200_000, prompt_price_per_1m: 9 },
    ];
    assert.equal(selectTier(tiers, 10, 0, 'default'), -1);
    assert.equal(selectTier(tiers, 300_000, 0, 'default'), 0);
    assert.equal(selectTier(tiers, 10, 0, 'priority'), 1);
    assert.equal(selectTier(tiers, 10, 0, 'fast'), 1);
    assert.equal(selectTier(tiers, 300_000, 0, 'priority'), 2);
    assert.equal(selectTier(tiers, 300_000, 0, 'fast'), 1, 'one tier, never a stack');
  });

  check('a lane opens as multiples of the standard price and saves the same tiers back', () => {
    const drafts = tierDraftsFrom(PRIORITY_TIERS, PRIORITY_BASE);
    assert.equal(drafts.length, 1);
    assert.equal(drafts[0].kind, 'service');
    assert.deepEqual(drafts[0].serviceTiers, ['priority']);
    assert.equal(drafts[0].rateUnit, 'multiple');
    assert.equal(drafts[0].prompt, '2');
    assert.deepEqual(tiersFromDrafts(drafts, PRIORITY_BASE), { tiers: PRIORITY_TIERS });
  });

  check('a lane step reads and writes its rates against the lane, never the standard price', () => {
    const lane = 'lane-test';
    const drafts = [
      newTierDraft({ kind: 'service', lane, serviceTiers: ['priority'], prompt: '2', completion: '2' }),
      newTierDraft({ kind: 'context', lane, serviceTiers: ['priority'], minPromptTokens: '200K', prompt: '2' }),
    ];
    const result = tiersFromDrafts(drafts, PRIORITY_BASE);
    assert.ok('tiers' in result);
    assert.deepEqual(result.tiers, [
      { service_tiers: ['priority'], prompt_price_per_1m: 4, completion_price_per_1m: 20 },
      // Input doubles against the lane's 4; a blank completion keeps the lane's 20, written out because
      // the server fills a missing rate from the standard price.
      { service_tiers: ['priority'], min_prompt_tokens: 200_000, prompt_price_per_1m: 8, completion_price_per_1m: 20 },
    ]);
    const reopened = tierDraftsFrom(result.tiers, PRIORITY_BASE);
    assert.equal(serviceLanes(reopened).length, 1);
    assert.deepEqual(tiersFromDrafts(reopened, PRIORITY_BASE), result, 'the lane round-trips');
    const step = reopened.find((draft) => draft.kind === 'context')!;
    assert.equal(step.prompt, '2');
    assert.equal(step.completion, '', 'a rate equal to the lane opens blank');
  });

  check('a lane without rates of its own saves only its steps, and a step leaving a rate out bills the standard price', () => {
    const stored: PriceTier[] = [{ service_tiers: ['priority'], min_prompt_tokens: 200_000, prompt_price_per_1m: 6 }];
    const drafts = tierDraftsFrom(stored, PRIORITY_BASE);
    assert.equal(drafts.filter((draft) => draft.kind === 'service').length, 1, 'the editor always has a place for the lane');
    assert.deepEqual(tiersFromDrafts(drafts, PRIORITY_BASE), { tiers: stored });
  });

  check('a lane needs valid names that no other lane claims', () => {
    const service = (lane: string, names: string[]) => newTierDraft({ kind: 'service', lane, serviceTiers: names, rateUnit: 'price', prompt: '1' });
    assert.deepEqual(tiersFromDrafts([service('a', [])], PRIORITY_BASE), { error: 'service', index: 0 });
    assert.deepEqual(tiersFromDrafts([service('a', ['auto'])], PRIORITY_BASE), { error: 'service', index: 0 });
    assert.deepEqual(tiersFromDrafts([service('a', ['pri ority'])], PRIORITY_BASE), { error: 'service', index: 0 });
    assert.deepEqual(tiersFromDrafts([service('a', Array.from({ length: 9 }, (_, n) => `tier-${n}`))], PRIORITY_BASE), { error: 'service', index: 0 }, 'at most eight names, as the server allows');
    assert.deepEqual(tiersFromDrafts([service('a', ['priority']), service('b', ['fast', 'Priority'])], PRIORITY_BASE), { error: 'service', index: 1 });
    const ok = tiersFromDrafts([service('a', ['Priority', 'fast'])], PRIORITY_BASE);
    assert.deepEqual(ok, { tiers: [{ service_tiers: ['fast', 'priority'], prompt_price_per_1m: 1 }] });
  });

  check('lanes follow the standard ladder in the price schedule', () => {
    const rows = priceSchedule(PRIORITY_BASE, [
      { service_tiers: ['priority'], min_prompt_tokens: 200_000, prompt_price_per_1m: 8 },
      { min_prompt_tokens: 200_000, prompt_price_per_1m: 4 },
      ...PRIORITY_TIERS,
    ]);
    assert.deepEqual(rows.map((row) => row.tierIndex), [-1, 1, 2, 0]);
    assert.equal(rows[0].upTo, 200_000, 'a lane step sets no bound on the standard rates');
  });

  check('weekday and China public holiday schedules match DeepSeek peak/off-peak rules', () => {
    // Asia/Shanghai is UTC+8 without DST.
    const bj = (year: number, month: number, day: number, hour: number, minute = 0) =>
      Date.UTC(year, month - 1, day, hour - 8, minute);
    const deepseek = {
      prompt_price_per_1m: 0.15,
      completion_price_per_1m: 0.6,
      cache_read_price_per_1m: 0.003,
      cache_write_price_per_1m: 0.15,
      price_multiplier: 1,
      tiers: [
        {
          utc_start: 900,
          utc_end: 1200,
          time_zone: 'Asia/Shanghai',
          weekdays: [1, 2, 3, 4, 5],
          holiday_calendar: 'cn',
          prompt_price_per_1m: 0.3,
          completion_price_per_1m: 1.2,
          cache_read_price_per_1m: 0.006,
          cache_write_price_per_1m: 0.3,
        },
        {
          utc_start: 1400,
          utc_end: 1800,
          time_zone: 'Asia/Shanghai',
          weekdays: [1, 2, 3, 4, 5],
          holiday_calendar: 'cn',
          prompt_price_per_1m: 0.3,
          completion_price_per_1m: 1.2,
          cache_read_price_per_1m: 0.006,
          cache_write_price_per_1m: 0.3,
        },
      ] satisfies PriceTier[],
    };
    const tokens = { input: 1_000_000, output: 0, cache_read: 0, cache_write: 0 };
    const expectRate = (label: string, timestampMs: number, expectedUsd: number, expectedTier: number) => {
      const result = previewCostUsd(deepseek, tokens, { timestampMs });
      assert.equal(result.tierIndex, expectedTier, `${label}: tierIndex`);
      assert.ok(Math.abs(result.usd - expectedUsd) < 1e-12, `${label}: usd=${result.usd}, want ${expectedUsd}`);
    };

    expectRate('ordinary Monday 10:00', bj(2026, 4, 13, 10), 0.3, 0);
    expectRate('ordinary Monday 13:00', bj(2026, 4, 13, 13), 0.15, -1);
    expectRate('ordinary Monday 15:00', bj(2026, 4, 13, 15), 0.3, 1);
    expectRate('ordinary Saturday 10:00', bj(2026, 4, 18, 10), 0.15, -1);
    expectRate('Saturday makeup workday 2026-02-14 10:00', bj(2026, 2, 14, 10), 0.15, -1);
    expectRate('Saturday makeup workday 2026-05-09 15:00', bj(2026, 5, 9, 15), 0.15, -1);
    expectRate('Sunday makeup workday 2026-09-20 10:00', bj(2026, 9, 20, 10), 0.15, -1);
    expectRate('Qingming Monday 2026-04-06 10:00', bj(2026, 4, 6, 10), 0.15, -1);
    expectRate('National Day Monday 2026-10-05 15:00', bj(2026, 10, 5, 15), 0.15, -1);
    expectRate('Dragon Boat Wednesday 2027-06-09 10:00', bj(2027, 6, 9, 10), 0.15, -1);
    expectRate('working Tuesday after Qingming 2026-04-07 10:00', bj(2026, 4, 7, 10), 0.3, 0);
    expectRate('2030-01-04 Friday outside bundled cn years remains weekday peak', bj(2030, 1, 4, 10), 0.3, 0);

    // Custom exclude dates and fail-closed guards.
    const customEx: PriceTier[] = [{
      utc_start: 2200,
      utc_end: 200,
      time_zone: 'Asia/Shanghai',
      weekdays: [1, 2, 3, 4, 5],
      exclude_dates: ['2026-11-11', '2026-11-16..2026-11-18'],
    }];
    assert.equal(selectTier(customEx, 1, bj(2026, 11, 6, 23)), 0);
    assert.equal(selectTier(customEx, 1, bj(2026, 11, 7, 0, 30)), -1, 'Saturday 00:30 excluded');
    assert.equal(selectTier(customEx, 1, bj(2026, 11, 11, 0, 30)), -1, 'excluded date 00:30');
    assert.equal(selectTier(customEx, 1, bj(2026, 11, 17, 23)), -1, 'excluded range');
    assert.equal(selectTier(customEx, 1, bj(2026, 11, 19, 1)), 0, 'day after range resumes');
    assert.equal(selectTier([{ utc_start: 0, utc_end: 2359, weekdays: [] }], 1, bj(2026, 4, 13, 10)), -1);
    assert.equal(selectTier([{ utc_start: 0, utc_end: 2359, holiday_calendar: 'unknown' }], 1, bj(2026, 4, 13, 10)), -1);
    assert.equal(selectTier([{ utc_start: 0, utc_end: 2359, holiday_calendar: 'constructor' }], 1, bj(2026, 4, 13, 10)), -1);
    assert.equal(selectTier([{ utc_start: 0, utc_end: 2359, holiday_calendar: 'toString' }], 1, bj(2026, 4, 13, 10)), -1);
    assert.equal(selectTier([{ utc_start: 0, utc_end: 2359, exclude_dates: ['2026-02-30'] }], 1, bj(2026, 4, 13, 10)), -1);
  });

  check('previews and round-trips weekday-only rates without synthesizing a time window', () => {
    const weekend: PriceTier = { weekdays: [6, 7], prompt_price_per_1m: 0.15, completion_price_per_1m: 0.6 };
    const base = { ...BASE, prompt_price_per_1m: 0.3, completion_price_per_1m: 1.2 };
    const price = { ...base, price_multiplier: 1, tiers: [weekend] };
    const tokens = { input: 1_000_000, output: 1_000_000, cache_read: 0, cache_write: 0 };
    const saturday = Date.UTC(2026, 10, 21);
    const monday = Date.UTC(2026, 10, 23);
    for (const [timestampMs, tierIndex, usd] of [[saturday - 1, -1, 1.5], [saturday, 0, 0.75], [monday - 1, 0, 0.75], [monday, -1, 1.5]]) {
      const quote = previewCostUsd(price, tokens, { timestampMs });
      assert.equal(quote.tierIndex, tierIndex);
      assert.equal(quote.usd, usd);
    }
    const threshold = { min_prompt_tokens: 200_000 };
    const scheduledStep = { ...threshold, ...weekend };
    assert.equal(selectTier([threshold, scheduledStep], 200_000, saturday), 1);
    assert.equal(selectTier([threshold, scheduledStep], 199_999, saturday), -1);
    assert.equal(selectTier([threshold, scheduledStep], 200_000, monday), 0);
    assert.equal(selectTier([weekend, { utc_start: 0, utc_end: 100 }], 1, saturday), 1);
    assert.equal(priceSchedule(base, [scheduledStep])[0].upTo, null);

    const laneWeekend = { ...weekend, service_tiers: ['priority'] };
    const daily = { ...weekend, weekdays: [1, 2, 3, 4, 5, 6, 7] };
    for (const tier of [weekend, scheduledStep, laneWeekend, daily]) {
      assert.deepEqual(tiersFromDrafts(tierDraftsFrom([tier], base), base), { tiers: [tier] });
    }
  });

  check('weekday and exclude-date tier drafts round-trip, canonicalize, and validate', () => {
    const deepseekTier: PriceTier = {
      utc_start: 900,
      utc_end: 1200,
      time_zone: 'Asia/Shanghai',
      weekdays: [1, 2, 3, 4, 5],
      holiday_calendar: 'cn',
      exclude_dates: ['2026-10-01..2026-10-07', '2026-12-25'],
      prompt_price_per_1m: 6,
    };
    const drafts = tierDraftsFrom([deepseekTier], BASE);
    assert.deepEqual(drafts[0].weekdays, [1, 2, 3, 4, 5]);
    assert.equal(drafts[0].holidayCalendar, 'cn');
    assert.deepEqual(drafts[0].excludeDates, ['2026-10-01..2026-10-07', '2026-12-25']);
    assert.deepEqual(tiersFromDrafts(drafts, BASE), { tiers: [deepseekTier] });

    // All 7 weekdays save without `weekdays` so existing/default tiers remain byte-identical.
    const allDays = newTierDraft({ kind: 'window', windowStart: '09:00', windowEnd: '12:00', timeZone: 'UTC', weekdays: [7, 1, 2, 3, 4, 5, 6] });
    assert.deepEqual(tiersFromDrafts([allDays], BASE), { tiers: [{ utc_start: 900, utc_end: 1200 }] });

    // Overlapping and adjacent exclude dates merge canonically.
    assert.deepEqual(
      canonicalExcludeDates(['2026-10-02..2026-10-07', '2026-10-01', '2026-01-31', '2026-02-01', '2026-05-01..2026-05-01']),
      ['2026-01-31..2026-02-01', '2026-05-01', '2026-10-01..2026-10-07'],
    );
    assert.equal(canonicalExcludeDates(['2026-02-30']), null);
    assert.equal(canonicalExcludeDates(['2026-10-07..2026-10-01']), null);

    // Validation errors for empty weekdays and bad exclude dates.
    assert.deepEqual(
      tiersFromDrafts([newTierDraft({ kind: 'window', windowStart: '09:00', windowEnd: '12:00', weekdays: [] })], BASE),
      { error: 'weekdays', index: 0 },
    );
    assert.deepEqual(
      tiersFromDrafts([newTierDraft({ kind: 'window', windowStart: '09:00', windowEnd: '12:00', excludeDates: ['2026-02-30'] })], BASE),
      { error: 'exclude_dates', index: 0 },
    );

    // Same hours on different weekdays are distinct conditions, while identical weekday/holiday schedules are duplicates.
    const weekdayDraft = newTierDraft({ kind: 'window', windowStart: '09:00', windowEnd: '12:00', timeZone: 'Asia/Shanghai', weekdays: [1, 2, 3, 4, 5], holidayCalendar: 'cn', prompt: '2' });
    const weekendDraft = newTierDraft({ kind: 'window', windowStart: '09:00', windowEnd: '12:00', timeZone: 'Asia/Shanghai', weekdays: [6, 7], prompt: '0.5' });
    assert.ok('tiers' in tiersFromDrafts([weekdayDraft, weekendDraft], BASE));
    assert.deepEqual(tiersFromDrafts([weekdayDraft, { ...weekdayDraft, key: 'dup' }], BASE), { error: 'duplicate', index: 1 });

    // Contiguous weekday grouping for concise condition display.
    assert.deepEqual(groupContiguousWeekdays([1, 2, 3, 4, 5]), [[1, 5]]);
    assert.deepEqual(groupContiguousWeekdays([6, 7]), [[6, 7]]);
    assert.deepEqual(groupContiguousWeekdays([1, 2, 3, 6, 7]), [[1, 3], [6, 7]]);
    assert.deepEqual(groupContiguousWeekdays([1, 3, 5]), [[1, 1], [3, 3], [5, 5]]);
  });
});

test('built-in China holiday table matches internal/pricing/holidays.go exactly', () => {
  const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../..');
  const goSource = fs.readFileSync(path.join(repoRoot, 'internal/pricing/holidays.go'), 'utf8');
  const blockMatch = /var\s+chinaHolidayRanges\s*=\s*\[\]string\{([\s\S]*?)\n\}/.exec(goSource);
  assert.ok(blockMatch, 'chinaHolidayRanges table found in internal/pricing/holidays.go');
  const goRanges = [...blockMatch[1].matchAll(/"([^"]+)"/g)].map((match) => match[1]);
  assert.ok(goRanges.length > 0, 'chinaHolidayRanges is non-empty');
  assert.deepEqual([...CHINA_HOLIDAY_RANGES], goRanges);
});

test('clauses of one description join with the reading language\'s comma', async () => {
  const { joinPhrases } = await import('../../src/shared/utils/format.ts');
  const zh = ((_key: string, vars?: Record<string, unknown>) => `${vars?.first}，${vars?.rest}`) as Parameters<typeof joinPhrases>[0];
  assert.equal(joinPhrases(zh, ['长上下文 ≥ 200K', '', null, '09:00–18:00 UTC', 'Flex 服务等级']), '长上下文 ≥ 200K，09:00–18:00 UTC，Flex 服务等级');
  assert.equal(joinPhrases(zh, ['标准价']), '标准价');
  assert.equal(joinPhrases(zh, []), '');
});

test('a list-price rate says so, and an endpoint rate names its host', () => {
  // The server marks a maker's published list price with the "list" tag; every surface
  // reads the same sentence for it instead of inventing its own wording.
  const t = ((key: string, vars?: Record<string, unknown>) =>
    key === 'pricing.endpoint.list' ? `List price (${vars?.provider})` : `Endpoint: ${vars?.provider}`) as Parameters<typeof endpointProvenance>[0];
  assert.equal(endpointProvenance(t, 'deepseek', 'list'), 'List price (deepseek)');
  assert.equal(endpointProvenance(t, 'OpenAI', 'openai'), 'Endpoint: OpenAI');
  assert.equal(endpointProvenance(t, 'OpenAI', ''), 'Endpoint: OpenAI');
  assert.equal(endpointProvenance(t, ' LIST ', 'List'), 'List price (LIST)');
  assert.equal(endpointProvenance(t, '', 'list'), '');
  assert.equal(endpointProvenance(t, undefined, undefined), '');
});
