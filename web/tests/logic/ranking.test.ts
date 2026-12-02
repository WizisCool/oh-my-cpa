import assert from 'node:assert/strict';
import { test } from 'vitest';
import {
  BOARD_METRIC_KIND,
  computePreviewModelShares,
  computeRankingMetricRatio,
  describeRankingRollover,
  describeRankingWindow,
  filterRankingEntries,
  formatCompactServerId,
  formatRankingCount,
  formatRankingDuration,
  formatRankingExactCount,
  formatRankingExactMetric,
  formatRankingMetric,
  formatRankingPercent,
  formatRankingUTCDay,
  isRankingBoard,
  isRankingPeriod,
  nextRankingUTCDayStartMS,
  rankingDayTone,
  rankingParticipationTone,
  rankingUTCDayStaleTime,
  type RankingLeaderboardEntry,
} from '../../src/types/ranking.ts';
import { resolveRankingClient } from '../../src/pages/ranking/rankingClients.tsx';
import { CATALOGS } from '../../src/i18n/resources.ts';

test('formatRankingCount scales decimal int64 strings with BigInt precision above MAX_SAFE_INTEGER', () => {
  assert.equal(formatRankingCount('0', 'en-compact', 'en'), '0');
  assert.equal(formatRankingCount('999', 'en-compact', 'en'), '999');
  assert.equal(formatRankingCount('1500', 'en-compact', 'en'), '1.50 K');
  assert.equal(formatRankingCount('248000000', 'en-compact', 'en'), '248.00 M');
  assert.equal(formatRankingCount('1250000000000', 'en-compact', 'en'), '1.25 T');
  // 2^60 = 1152921504606846976 (above Number.MAX_SAFE_INTEGER)
  assert.equal(formatRankingExactCount('1152921504606846976'), '1,152,921,504,606,846,976');
  assert.equal(formatRankingCount('1152921504606846976', 'full', 'en'), '1,152,921,504,606,846,976');
  assert.equal(formatRankingCount('1152921504606846976', 'en-compact', 'en'), '1152921.50 T');
  assert.equal(formatRankingCount('248000000', 'zh', 'zh'), '2.48 亿');
  assert.equal(formatRankingCount('25000', 'zh', 'zh'), '2.50 万');
  assert.equal(formatRankingCount('25000', 'zh', 'en'), '25.00 K');
  assert.equal(formatRankingCount(null), '—');
});

test('describeRankingWindow names the covered UTC days from the service\'s half-open bounds', () => {
  // `end` is exclusive: a day is one date, a closed period ends the day before `end`.
  assert.deepEqual(describeRankingWindow('today', '2026-11-30', '2026-12-01', '2026'),
    { key: 'ranking.table.utc_day', params: { day: '11-30' } });
  assert.deepEqual(describeRankingWindow('week', '2026-11-23', '2026-11-30', '2026'),
    { key: 'ranking.table.utc_window', params: { start: '11-23', end: '11-29' } });
  // A period outside the reference year keeps its years; the running year is named as a year.
  assert.deepEqual(describeRankingWindow('month', '2026-12-01', '2027-01-01', '2027'),
    { key: 'ranking.table.utc_window', params: { start: '2026-12-01', end: '2026-12-31' } });
  assert.deepEqual(describeRankingWindow('year', '2026-01-01', '2027-01-01', '2026'),
    { key: 'ranking.table.utc_year', params: { year: '2026' } });
  // `all` starts at the 0001-01-01 sentinel and names no window.
  assert.equal(describeRankingWindow('all', '0001-01-01', null, '2026'), null);
  // A bound shaped like a date that no calendar has names no window instead of throwing.
  assert.equal(describeRankingWindow('week', '2026-11-23', '2026-13-40', '2026'), null);
});

test('describeRankingRollover counts down to the next UTC cut of each rolling period', () => {
  // Tuesday 2026-12-01 14:06:30 UTC.
  const now = Date.UTC(2026, 11, 1, 14, 6, 30);
  assert.deepEqual(describeRankingRollover('today', now), {
    atMS: Date.UTC(2026, 11, 2),
    phraseKey: 'ranking.rollover.closes',
    countdown: { key: 'ranking.rollover.hours', params: { h: 9, m: 54 } },
  });
  assert.equal(describeRankingRollover('yesterday', now)?.phraseKey, 'ranking.rollover.next');
  // Weeks turn on Monday, months on the first, both at 00:00 UTC.
  assert.deepEqual(describeRankingRollover('week', now)?.countdown, { key: 'ranking.rollover.days', params: { d: 5, h: 9 } });
  assert.equal(describeRankingRollover('week', Date.UTC(2026, 10, 30))?.atMS, Date.UTC(2026, 11, 7));
  assert.equal(describeRankingRollover('month', now)?.atMS, Date.UTC(2027, 0, 1));
  // The last seconds still read as a minute.
  assert.deepEqual(describeRankingRollover('today', Date.UTC(2026, 11, 1, 23, 59, 50))?.countdown,
    { key: 'ranking.rollover.minutes', params: { m: 1 } });
  assert.equal(describeRankingRollover('year', now), null);
  assert.equal(describeRankingRollover('all', now), null);
});

test('formatRankingUTCDay and rankingUTCDayStaleTime bound freshness at 00:00 UTC', () => {
  assert.equal(formatRankingUTCDay(Date.UTC(2026, 11, 1, 23, 59, 55)), '2026-12-01');
  assert.equal(formatRankingUTCDay(Date.UTC(2026, 11, 2, 0, 0, 0)), '2026-12-02');
  assert.equal(formatRankingUTCDay(0), '');
  assert.equal(formatRankingUTCDay(Number.NaN), '');

  assert.equal(nextRankingUTCDayStartMS(Date.UTC(2026, 11, 1, 23, 59, 55)), Date.UTC(2026, 11, 2, 0, 0, 0));
  assert.equal(nextRankingUTCDayStartMS(Date.UTC(2026, 11, 2, 0, 0, 0)), Date.UTC(2026, 11, 3, 0, 0, 0));

  const staleTime = rankingUTCDayStaleTime(15_000);
  // Before first fetch or midday, keep the full freshness window.
  assert.equal(staleTime({ state: { dataUpdatedAt: 0 } }), 15_000);
  assert.equal(staleTime({ state: { dataUpdatedAt: Date.UTC(2026, 11, 1, 14, 0, 0) } }), 15_000);
  // Five seconds before UTC midnight, freshness ends right at 00:00:00.000 UTC.
  assert.equal(staleTime({ state: { dataUpdatedAt: Date.UTC(2026, 11, 1, 23, 59, 55) } }), 5_000);
  assert.equal(staleTime({ state: { dataUpdatedAt: Date.UTC(2026, 11, 2, 0, 0, 0) } }), 15_000);
});

test('formatRankingDuration mirrors upstream adaptive millisecond formatting', () => {
  assert.equal(formatRankingDuration(null), '—');
  assert.equal(formatRankingDuration('0'), '0 ms');
  assert.equal(formatRankingDuration('0.45'), '<1 ms');
  assert.equal(formatRankingDuration('0.004'), '<1 ms');
  assert.equal(formatRankingDuration('0.00'), '0 ms');
  assert.equal(formatRankingDuration('312.40'), '312 ms');
  assert.equal(formatRankingDuration('1540.00'), '1.54 s');
  assert.equal(formatRankingDuration('12450.00'), '12.5 s');
  assert.equal(formatRankingDuration('65000.00'), '1 m 05 s');
  assert.equal(formatRankingDuration('3720000'), '1 h 02 m');
  assert.equal(formatRankingDuration('90000000'), '1 d 1 h');
});

test('metric formatters, board/period guards, and status tones cover all cases', () => {
  assert.equal(isRankingBoard('overall'), true);
  assert.equal(isRankingBoard('ttft'), true);
  assert.equal(isRankingBoard('invalid'), false);
  assert.equal(isRankingPeriod('today'), true);
  assert.equal(isRankingPeriod('all'), true);
  assert.equal(isRankingPeriod('decade'), false);

  assert.equal(BOARD_METRIC_KIND.overall, 'points');
  assert.equal(BOARD_METRIC_KIND.usage, 'count');
  assert.equal(BOARD_METRIC_KIND.cache, 'percent');
  assert.equal(BOARD_METRIC_KIND.success, 'points');
  assert.equal(BOARD_METRIC_KIND.ttft, 'duration');

  assert.equal(formatRankingPercent('99.45'), '99.45%');
  assert.equal(formatRankingPercent(null), '—');
  assert.equal(formatRankingMetric('94.62', 'points', { pointsUnit: 'pts' }), '94.62 pts');
  assert.equal(formatRankingExactMetric('312.40', 'duration'), '312.40 ms');

  assert.equal(rankingParticipationTone('active', true), 'success');
  assert.equal(rankingParticipationTone('active', false), 'neutral');
  assert.equal(rankingParticipationTone('pending_oauth', false), 'accent');
  assert.equal(rankingParticipationTone('server_id_mismatch', false), 'warn');
  assert.equal(rankingParticipationTone('disabled', false), 'danger');
  assert.equal(rankingParticipationTone('auth_invalid', false), 'danger');

  assert.equal(rankingDayTone('synced'), 'success');
  assert.equal(rankingDayTone('conflict'), 'warn');
  assert.equal(rankingDayTone('regression_hold'), 'warn');
  assert.equal(rankingDayTone('error'), 'danger');
  assert.equal(rankingDayTone('expired'), 'neutral');
});

test('filterRankingEntries matches display name, client id, or #rank', () => {
  const entries: RankingLeaderboardEntry[] = [
    { rank: 1, client_id: 'cli_a', display_name: 'Alice', avatar_id: '01', metric: '95.00' },
    { rank: 2, client_id: 'cli_b', display_name: 'BobGateway', avatar_id: '02', metric: '90.00' },
  ];
  assert.equal(filterRankingEntries(entries, '').length, 2);
  assert.deepEqual(filterRankingEntries(entries, 'bob').map((e) => e.client_id), ['cli_b']);
  assert.deepEqual(filterRankingEntries(entries, '#1').map((e) => e.client_id), ['cli_a']);
  assert.deepEqual(filterRankingEntries(entries, 'cli_b').map((e) => e.client_id), ['cli_b']);
});

test('computeRankingMetricRatio and computePreviewModelShares stay truthful across boards and BigInt volumes', () => {
  assert.equal(computeRankingMetricRatio('51.94', 'overall', '51.94'), 0.5194);
  assert.equal(computeRankingMetricRatio('80.00', 'cache', '90.00'), 0.8);
  assert.equal(computeRankingMetricRatio('95.50', 'success', '99.00'), 0.955);
  assert.equal(computeRankingMetricRatio('1152921504606846976', 'usage', '2305843009213693952'), 0.5);
  assert.equal(computeRankingMetricRatio('200.00', 'ttft', '200.00'), 1);
  assert.equal(computeRankingMetricRatio('400.00', 'ttft', '200.00'), 0.5);
  assert.equal(computeRankingMetricRatio('0', 'ttft', '0'), 1);

  const shares = computePreviewModelShares([
    {
      model: 'm-a', total_tokens: '750', input_tokens: '500', output_tokens: '250',
      cache_read_tokens: '0', cache_write_tokens: '0', reasoning_tokens: '0',
      request_count: '10', success_count: '10', ttft_avg_ms: 200, ttft_samples: '10',
      latency_avg_ms: 900, latency_samples: '10',
    },
    {
      model: 'm-b', total_tokens: '250', input_tokens: '200', output_tokens: '50',
      cache_read_tokens: '0', cache_write_tokens: '0', reasoning_tokens: '0',
      request_count: '5', success_count: '5', ttft_avg_ms: 300, ttft_samples: '5',
      latency_avg_ms: 1100, latency_samples: '5',
    },
  ]);
  assert.equal(shares[0]?.barRatio, 1);
  assert.equal(shares[0]?.sharePercent, '75.0%');
  assert.equal(shares[1]?.sharePercent, '25.0%');
  assert.equal(formatCompactServerId('6fdde7d5-d126-4717-8a56-74a7d03bbf5d'), '6fdde7d5\u2026d03bbf5d');
});

test('ranking i18n keys exist across every registered locale without middle-dot joins', async () => {
  const locales = Object.keys(CATALOGS) as Array<keyof typeof CATALOGS>;
  const zhCat = typeof CATALOGS.zh === 'function' ? await CATALOGS.zh() : CATALOGS.zh;
  const zhKeys = Object.keys(zhCat).filter((k) => k.startsWith('ranking.') || k === 'nav.ranking');
  assert.ok(zhKeys.length >= 60);
  for (const locale of locales) {
    const entry = CATALOGS[locale];
    const cat = (typeof entry === 'function' ? await entry() : entry) as Record<string, string>;
    for (const key of zhKeys) {
      assert.equal(typeof cat[key], 'string', `missing ${key} in ${locale}`);
      assert.ok(cat[key]!.trim().length > 0, `empty ${key} in ${locale}`);
      assert.equal(cat[key]!.includes('·'), false, `middle-dot forbidden in ${locale}:${key}`);
    }
  }
});

test('resolveRankingClient resolves known client slugs including ECPA aliases and ignores unknown or inherited keys', () => {
  assert.equal(resolveRankingClient('oh-my-cpa')?.name, 'Oh-My-CPA');
  assert.equal(resolveRankingClient('keeper')?.name, 'Keeper');
  const ecpa = resolveRankingClient('easy-cliproxyapi');
  assert.equal(ecpa?.name, 'EasyCLIProxyAPI');
  assert.equal(resolveRankingClient('ecpa'), ecpa);
  assert.equal(resolveRankingClient('homelab-panel'), undefined);
  assert.equal(resolveRankingClient('toString'), undefined);
});
